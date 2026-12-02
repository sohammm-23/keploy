package http

import (
	"context"
	"strings"
	"testing"
	"time"

	"go.keploy.io/server/v3/pkg/agent/proxy/integrations"
	"go.keploy.io/server/v3/pkg/models"
	"go.keploy.io/server/v3/pkg/provenswitch"
	"go.keploy.io/server/v3/pkg/variables"
)

type indexedVarDb struct {
	*ownGenDb
	table variables.Table
}

func (d *indexedVarDb) Variables() *variables.Table { return &d.table }

// Exact non-variable HTTP recordings must win over a new-bind-only wildcard
// recording across all three strict matching paths (whole-pool variableStage,
// keyedStrictRead, and strictIndexed): a bind-on-read GET /apps/<id> must
// never steal an exact GET /apps/seeded-app (or constant seeded UUID) read.
func TestHTTPExactReadWinsOverNewBindWildcard(t *testing.T) {
	const (
		recAppID   = "fff805f2-e2c5-4c0e-a656-6ac238c8b5c9"
		liveAppID  = "7a91c304-8b2d-4f19-9e01-2c4b8a7d6e5f"
		wrongAppID = "11112222-3333-4444-8555-666677778888"
		seededStr  = "seeded-app-id"
		seededUUID = "9e9d3bbb-4711-47d4-b6ac-ee2563308712"
	)

	buildMocks := func(seededID string, bindFirst bool) []*models.Mock {
		seededSeq, bindSeq := 1, 2
		if bindFirst {
			bindSeq, seededSeq = 1, 2
		}
		seeded := at(varMock("mock-seeded", "GET", "http://store/apps/"+seededID, "", 200, `{"id":"`+seededID+`","src":"seeded"}`, nil), seededSeq)
		bind := at(varMock("mock-bind", "GET", "http://store/apps/"+recAppID, "", 404, `{"found":false}`,
			models.MockVariables{"appId": bindV(recAppID, "url.path[1]")}), bindSeq)
		use := at(varMock("mock-use", "POST", "http://store/apps/"+recAppID+"/audits", `{"ok":true}`, 201, `{"id":"`+recAppID+`"}`,
			models.MockVariables{"appId": useV(recAppID, []string{"url.path[1]"}, "body.id")}), 3)
		for _, m := range []*models.Mock{seeded, bind, use} {
			m.Spec.HTTPReq.Header["Host"] = "store"
		}
		if bindFirst {
			return []*models.Mock{bind, seeded, use}
		}
		return []*models.Mock{seeded, bind, use}
	}

	type runner struct {
		name  string
		setup func(t *testing.T, mocks []*models.Mock) (match func(r *req) (bool, *models.Mock, *matchDiag), table *variables.Table)
	}
	runners := []runner{
		{
			name: "whole-pool",
			setup: func(t *testing.T, mocks []*models.Mock) (func(*req) (bool, *models.Mock, *matchDiag), *variables.Table) {
				h := newHTTP()
				db := &varDb{perTest: mocks}
				db.table.Start(nil)
				return func(r *req) (bool, *models.Mock, *matchDiag) {
					return matchVar(t, h, db, r)
				}, &db.table
			},
		},
		{
			name: "keyed",
			setup: func(t *testing.T, mocks []*models.Mock) (func(*req) (bool, *models.Mock, *matchDiag), *variables.Table) {
				h := newHTTP()
				db := &keyedVarDb{keyedLearnDb: newKeyedLearnDb(mocks, nil)}
				db.table.Start(nil)
				return func(r *req) (bool, *models.Mock, *matchDiag) {
					ok, stub, diag, err := h.match(context.Background(), r, db, nil, nil, nil, true, false, false, true, true)
					if err != nil {
						t.Fatalf("keyed match: %v", err)
					}
					return ok, stub, diag
				}, &db.table
			},
		},
		{
			name: "indexed",
			setup: func(t *testing.T, mocks []*models.Mock) (func(*req) (bool, *models.Mock, *matchDiag), *variables.Table) {
				h := newHTTP()
				// Warm the index with two exact calls before the test scenario so
				// strictIndexed takes its indexed fast path.
				warm0 := at(varMock("warm-0", "GET", "http://store/warm/0", "", 200, `{}`, nil), 0)
				warm1 := at(varMock("warm-1", "GET", "http://store/warm/1", "", 200, `{}`, nil), 0)
				warm0.Spec.HTTPReq.Header["Host"] = "store"
				warm1.Spec.HTTPReq.Header["Host"] = "store"
				all := append([]*models.Mock{warm0, warm1}, mocks...)
				db := &indexedVarDb{ownGenDb: newOwnGenDb(all, nil)}
				db.table.Start(nil)
				strictMatchOf(t, h, liveReq("GET", "http://store/warm/0", ""), db, db, nil)
				strictMatchOf(t, h, liveReq("GET", "http://store/warm/1", ""), db, db, nil)
				return func(r *req) (bool, *models.Mock, *matchDiag) {
					ok, stub, diag, err := h.matchOf(context.Background(), r, db, db, nil, nil, nil, true, false, false, true, true)
					if err != nil {
						t.Fatalf("indexed match: %v", err)
					}
					return ok, stub, diag
				}, &db.table
			},
		},
	}

	for _, run := range runners {
		for _, tc := range []struct {
			name      string
			seededID  string
			bindFirst bool
		}{
			{"seeded string exact read before bind-on-read", seededStr, false},
			{"constant seeded UUID exact read before bind-on-read", seededUUID, false},
			{"bind-on-read recorded earlier than seeded exact read", seededStr, true},
		} {
			t.Run(run.name+"/"+tc.name, func(t *testing.T) {
				t.Setenv(provenswitch.Env, "1")
				verifyOff(t)
				match, table := run.setup(t, buildMocks(tc.seededID, tc.bindFirst))

				ok, got, diag := match(liveReq("GET", "http://store/apps/"+tc.seededID, ""))
				if !ok || got == nil || got.Name != "mock-seeded" {
					t.Fatalf("seeded GET: ok=%v got=%v diag=%+v; want mock-seeded (bind-on-read stole exact mock!)", ok, got, diag)
				}
				if b, bound := table.Lookup("appId"); bound {
					t.Fatalf("appId was bound to %+v by seeded exact GET; want unbound", b)
				}

				ok, got, diag = match(liveReq("GET", "http://store/apps/"+liveAppID, ""))
				if !ok || got == nil || got.Name != "mock-bind" {
					t.Fatalf("fresh UUID GET: ok=%v got=%v diag=%+v; want mock-bind", ok, got, diag)
				}
				if b, bound := table.Lookup("appId"); !bound || b.Value != liveAppID {
					t.Fatalf("appId = %+v (%v); want %s", b, bound, liveAppID)
				}

				ok, got, diag = match(liveReq("POST", "http://store/apps/"+liveAppID+"/audits", `{"ok":true}`))
				if !ok || got == nil || got.Name != "mock-use" || !strings.Contains(got.Spec.HTTPResp.Body, liveAppID) {
					t.Fatalf("downstream POST: ok=%v got=%v diag=%+v; want mock-use rewritten with %s", ok, got, diag, liveAppID)
				}
			})
		}

		t.Run(run.name+"/fail-closed mismatched UUID on downstream POST misses", func(t *testing.T) {
			t.Setenv(provenswitch.Env, "1")
			verifyOff(t)
			match, _ := run.setup(t, buildMocks(seededStr, false))
			if ok, got, _ := match(liveReq("GET", "http://store/apps/"+seededStr, "")); !ok || got.Name != "mock-seeded" {
				t.Fatalf("seeded GET got %v %v; want mock-seeded", ok, got)
			}
			if ok, got, _ := match(liveReq("GET", "http://store/apps/"+liveAppID, "")); !ok || got.Name != "mock-bind" {
				t.Fatalf("fresh GET got %v %v; want mock-bind", ok, got)
			}
			ok, got, diag := match(liveReq("POST", "http://store/apps/"+wrongAppID+"/audits", `{"ok":true}`))
			if ok || got != nil || diag == nil || diag.phase != models.MatchPhaseVariable {
				t.Fatalf("wrong UUID POST: ok=%v got=%v diag=%+v; want MatchPhaseVariable miss", ok, got, diag)
			}
		})

		t.Run(run.name+"/echo-only bind wildcard yields to exact mock", func(t *testing.T) {
			t.Setenv(provenswitch.Env, "1")
			verifyOff(t)
			echo := at(varMock("mock-echo", "GET", "http://store/jobs/t-rec", "", 200, `{"ticket":"t-rec","from":"echo"}`,
				models.MockVariables{"ticket": {Recorded: "t-rec", Bind: "url.path[1]", Echo: true, Answer: []string{"body.ticket"}}}), 1)
			exact := at(varMock("mock-exact", "GET", "http://store/jobs/t-fixed", "", 200, `{"ticket":"t-fixed","from":"exact"}`, nil), 2)
			echo.Spec.HTTPReq.Header["Host"] = "store"
			exact.Spec.HTTPReq.Header["Host"] = "store"
			match, _ := run.setup(t, []*models.Mock{echo, exact})

			ok, got, diag := match(liveReq("GET", "http://store/jobs/t-fixed", ""))
			if !ok || got == nil || got.Name != "mock-exact" {
				t.Fatalf("exact GET: ok=%v got=%v diag=%+v; want mock-exact", ok, got, diag)
			}
			ok, got, diag = match(liveReq("GET", "http://store/jobs/t-live", ""))
			if !ok || got == nil || got.Name != "mock-echo" || !strings.Contains(got.Spec.HTTPResp.Body, `"t-live"`) {
				t.Fatalf("echo GET: ok=%v got=%v diag=%+v; want mock-echo with t-live", ok, got, diag)
			}
		})

		t.Run(run.name+"/already-bound Use mock beats earlier new-bind-only mock", func(t *testing.T) {
			t.Setenv(provenswitch.Env, "1")
			verifyOff(t)
			const boundRec = "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee"
			newBind := at(varMock("mock-new-bind", "GET", "http://store/apps/"+recAppID, "", 404, `{"src":"new-bind"}`,
				models.MockVariables{"otherId": bindV(recAppID, "url.path[1]")}), 1)
			boundUse := at(varMock("mock-bound-use", "GET", "http://store/apps/"+boundRec, "", 200, `{"id":"`+boundRec+`","src":"bound-use"}`,
				models.MockVariables{"appId": useV(boundRec, []string{"url.path[1]"}, "body.id")}), 2)
			newBind.Spec.HTTPReq.Header["Host"] = "store"
			boundUse.Spec.HTTPReq.Header["Host"] = "store"
			match, table := run.setup(t, []*models.Mock{newBind, boundUse})
			if _, _, _, ok := table.BindAll(table.Gen(), []variables.Binding{{
				Name: "appId", Value: liveAppID, Recorded: boundRec, Mock: "mock-0", Place: "url.path[1]",
			}}); !ok {
				t.Fatal("failed to seed appId")
			}

			ok, got, diag := match(liveReq("GET", "http://store/apps/"+liveAppID, ""))
			if !ok || got == nil || got.Name != "mock-bound-use" || !strings.Contains(got.Spec.HTTPResp.Body, liveAppID) {
				t.Fatalf("bound Use GET: ok=%v got=%v diag=%+v; want mock-bound-use", ok, got, diag)
			}
			if _, bound := table.Lookup("otherId"); bound {
				t.Fatalf("new-bind-only mock stole call from already-bound Use mock")
			}
		})

		t.Run(run.name+"/answer-only variable mock is not deferred behind plain exact mock", func(t *testing.T) {
			t.Setenv(provenswitch.Env, "1")
			verifyOff(t)
			const recName, liveName = "app-rec-name", "app-live-name"
			varAns := at(varMock("mock-var-answer", "GET", "http://store/apps", "", 200, `{"name":"`+recName+`","src":"var"}`,
				models.MockVariables{"appName": {Recorded: recName, Answer: []string{"body.name"}}}), 1)
			plain := at(varMock("mock-plain", "GET", "http://store/apps", "", 200, `{"name":"static","src":"plain"}`, nil), 2)
			varAns.Spec.HTTPReq.Header["Host"] = "store"
			plain.Spec.HTTPReq.Header["Host"] = "store"
			match, table := run.setup(t, []*models.Mock{varAns, plain})
			if _, _, _, ok := table.BindAll(table.Gen(), []variables.Binding{{
				Name: "appName", Value: liveName, Recorded: recName, Mock: "mock-0", Place: "body.name",
			}}); !ok {
				t.Fatal("failed to seed appName")
			}

			ok, got, diag := match(liveReq("GET", "http://store/apps", ""))
			if !ok || got == nil || got.Name != "mock-var-answer" || !strings.Contains(got.Spec.HTTPResp.Body, liveName) {
				t.Fatalf("answer-only GET: ok=%v got=%v diag=%+v; want mock-var-answer with %s", ok, got, diag, liveName)
			}
		})
	}

	// Exhausted exact recording under sequence view must not be stolen by a
	// new-bind-only wildcard recording.
	t.Run("exhausted exact recording is not stolen by new-bind-only wildcard", func(t *testing.T) {
		t.Setenv(provenswitch.Env, "1")
		verifyOff(t)
		h := newHTTP()
		seeded := at(varMock("mock-seeded", "GET", "http://store/apps/"+seededStr, "", 200, `{"src":"seeded"}`, nil), 1)
		bind := at(varMock("mock-bind", "GET", "http://store/apps/"+recAppID, "", 404, `{"src":"bind"}`,
			models.MockVariables{"appId": bindV(recAppID, "url.path[1]")}), 2)
		seeded.Spec.HTTPReq.Header["Host"] = "store"
		bind.Spec.HTTPReq.Header["Host"] = "store"

		vdb := &varDb{perTest: []*models.Mock{seeded, bind}}
		vdb.table.Start(nil)
		db := &ownedExactVarDb{
			exactVarDb: &exactVarDb{
				genVarDb: &genVarDb{varDb: vdb, gen: 1},
				view:     integrations.SequenceView{Cursor: &mockMemDb{}, Test: "test-1", Start: recordedAt.Add(10 * time.Second)},
				staged:   []*models.Mock{seeded, bind},
				bg:       &mockMemDb{},
			},
			owned: map[string]bool{"mock-seeded": true, "mock-bind": true},
		}

		ok, got, diag, err := h.match(context.Background(), liveReq("GET", "http://store/apps/"+seededStr, ""), db, nil, nil, nil, true, false, false, true, true)
		if err != nil || !ok || got == nil || got.Name != "mock-seeded" {
			t.Fatalf("first seeded GET: ok=%v got=%v diag=%+v err=%v; want mock-seeded", ok, got, diag, err)
		}
		// Second seeded GET hits the exhausted exact sequence; mock-bind must NOT steal it.
		ok, got, diag, err = h.match(context.Background(), liveReq("GET", "http://store/apps/"+seededStr, ""), db, nil, nil, nil, true, false, false, true, true)
		if err != nil {
			t.Fatalf("second seeded GET err: %v", err)
		}
		if ok || got != nil {
			t.Fatalf("second seeded GET was answered by %v; want miss (must not steal exhausted exact mock)", got)
		}
		if diag == nil || diag.phase != models.MatchPhaseExhausted {
			t.Fatalf("second seeded GET diag = %+v; want MatchPhaseExhausted", diag)
		}
		if _, bound := db.table.Lookup("appId"); bound {
			t.Fatalf("mock-bind bound appId on exhausted exact call")
		}
	})

	// Unrelated variable already in table must NOT fool newBindOnly() into
	// treating a pure new-bind mock as having checked a bound variable.
	t.Run("unrelated bound variable in table does not defeat exact-before-bind", func(t *testing.T) {
		t.Setenv(provenswitch.Env, "1")
		verifyOff(t)
		bind := at(varMock("mock-bind", "GET", "http://store/apps/"+recAppID, "", 404, `{"src":"bind"}`,
			models.MockVariables{"appId": bindV(recAppID, "url.path[1]")}), 1)
		seeded := at(varMock("mock-seeded", "GET", "http://store/apps/"+seededStr, "", 200, `{"src":"seeded"}`, nil), 2)
		bind.Spec.HTTPReq.Header["Host"] = "store"
		seeded.Spec.HTTPReq.Header["Host"] = "store"
		db := &varDb{perTest: []*models.Mock{bind, seeded}}
		db.table.Start(nil)
		if _, _, _, ok := db.table.BindAll(db.table.Gen(), []variables.Binding{{
			Name: "unrelated", Value: "u-live", Recorded: "u-rec", Mock: "mock-0", Place: "body.u",
		}}); !ok {
			t.Fatal("failed to seed unrelated variable")
		}
		ok, got, diag := matchVar(t, newHTTP(), db, liveReq("GET", "http://store/apps/"+seededStr, ""))
		if !ok || got == nil || got.Name != "mock-seeded" {
			t.Fatalf("seeded GET with unrelated bound var: ok=%v got=%v diag=%+v; want mock-seeded", ok, got, diag)
		}
	})

	// Part B2: Format="uuid4" on HTTP bind enforces RFC 4122 v4 UUID shape and
	// freshness (rejecting non-v4 strings, recorded UUID reuse, and cross-call reuse).
	t.Run("HTTP Format uuid4 rejects non-v4 and reused values while accepting fresh v4", func(t *testing.T) {
		t.Setenv(provenswitch.Env, "1")
		verifyOff(t)
		const liveAppID2 = "11223344-5566-4777-8888-99aabbccddee"
		mv := models.MockVariable{Recorded: recAppID, Bind: "url.path[1]", Format: models.VariableFormatUUID4}
		bind1 := at(varMock("mock-bind-1", "GET", "http://store/apps/"+recAppID, "", 404, `{"src":"bind-1"}`,
			models.MockVariables{"appId": mv}), 1)
		bind2 := at(varMock("mock-bind-2", "GET", "http://store/apps/"+recAppID, "", 404, `{"src":"bind-2"}`,
			models.MockVariables{"appId2": mv}), 2)
		bind1.Spec.HTTPReq.Header["Host"] = "store"
		bind2.Spec.HTTPReq.Header["Host"] = "store"
		db := &varDb{perTest: []*models.Mock{bind1, bind2}}
		db.table.Start(nil)

		// Non-v4 string is refused.
		ok, got, diag := matchVar(t, newHTTP(), db, liveReq("GET", "http://store/apps/not-a-uuid", ""))
		if ok || got != nil || diag == nil || diag.variable == nil || !strings.Contains(diag.variable.diff(), "minted value of another shape") {
			t.Fatalf("non-v4 GET: ok=%v got=%v diag=%+v; want minted value of another shape refusal", ok, got, diag)
		}
		// Recorded UUID reuse is refused.
		ok, got, diag = matchVar(t, newHTTP(), db, liveReq("GET", "http://store/apps/"+recAppID, ""))
		if ok || got != nil || diag == nil || diag.variable == nil || !strings.Contains(diag.variable.diff(), "minted value reused") {
			t.Fatalf("recorded UUID reuse GET: ok=%v got=%v diag=%+v; want minted value reused refusal", ok, got, diag)
		}
		// Fresh v4 UUID succeeds and binds appId.
		ok, got, diag = matchVar(t, newHTTP(), db, liveReq("GET", "http://store/apps/"+liveAppID, ""))
		if !ok || got == nil || got.Name != "mock-bind-1" {
			t.Fatalf("fresh v4 GET: ok=%v got=%v diag=%+v; want mock-bind-1", ok, got, diag)
		}
		// Reusing liveAppID on bind2 is refused.
		ok, got, diag = matchVar(t, newHTTP(), db, liveReq("GET", "http://store/apps/"+liveAppID, ""))
		if ok || got != nil || diag == nil || diag.variable == nil || !strings.Contains(diag.variable.diff(), "minted value reused") {
			t.Fatalf("reused live UUID GET: ok=%v got=%v diag=%+v; want minted value reused refusal", ok, got, diag)
		}
		// Second distinct fresh v4 UUID succeeds on bind2.
		ok, got, diag = matchVar(t, newHTTP(), db, liveReq("GET", "http://store/apps/"+liveAppID2, ""))
		if !ok || got == nil || got.Name != "mock-bind-2" {
			t.Fatalf("second fresh v4 GET: ok=%v got=%v diag=%+v; want mock-bind-2", ok, got, diag)
		}
	})
}

type ownedExactVarDb struct {
	*exactVarDb
	owned map[string]bool
}

func (d *ownedExactVarDb) OwnedByOpenTest(m *models.Mock) bool {
	return m != nil && d.owned[m.Name]
}

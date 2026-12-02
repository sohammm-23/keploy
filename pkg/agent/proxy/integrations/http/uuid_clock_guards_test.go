package http

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"go.keploy.io/server/v3/pkg/models"
	"go.keploy.io/server/v3/pkg/provenswitch"
)

const (
	rvRecA   = "fff805f2-e2c5-4c0e-a656-6ac238c8b5c9"
	rvRecB   = "0b1c2d3e-4f5a-4b6c-8d7e-9f0a1b2c3d4e"
	rvSeeded = "9e9d3bbb-4711-47d4-b6ac-ee2563308712"
	rvLiveX  = "7a91c304-8b2d-4f19-9e01-2c4b8a7d6e5f"
	rvLiveY  = "11223344-5566-4777-8888-99aabbccddee"
)

func rvStore(m *models.Mock) *models.Mock {
	m.Spec.HTTPReq.Header["Host"] = "store"
	return m
}

// Reusing an existing entity id served earlier in replay answers for a fresh
// uuid4 variable must be refused.
func TestReviewFP_HTTPUUID4BindOfAnIdTheReplayServedIsRefused(t *testing.T) {
	t.Setenv(provenswitch.Env, "1")
	verifyOff(t)
	list := rvStore(at(varMock("mock-list", "GET", "http://store/apps", "", 200, `{"apps":[{"id":"`+rvSeeded+`","name":"seeded"}]}`, nil), 1))
	create := rvStore(at(varMock("mock-create", "POST", "http://store/apps", `{"id":"`+rvRecA+`","name":"new"}`, 201, `{"ok":true}`,
		models.MockVariables{"appId": {Recorded: rvRecA, Bind: "body.id", Format: models.VariableFormatUUID4}}), 2))
	db := &varDb{perTest: []*models.Mock{list, create}}
	db.table.Start(nil)
	h := newHTTP()
	if ok, got, diag := matchVar(t, h, db, liveReq("GET", "http://store/apps", "")); !ok || got == nil || got.Name != "mock-list" {
		t.Fatalf("list: ok=%v got=%v diag=%+v; want mock-list", ok, got, diag)
	}
	ok, got, diag := matchVar(t, h, db, liveReq("POST", "http://store/apps", `{"id":"`+rvSeeded+`","name":"new"}`))
	if ok {
		t.Errorf("FALSE PASS: the create was answered by %s binding appId (a fresh uuid4) to %s, the existing app's id the replay served in mock-list's answer", got.Name, rvSeeded)
	}
	wantProblem(t, ok, diag, "mock-list")
}

// Two ids one call mints collapsed onto one live id must be refused; two
// distinct fresh ids pass.
func TestReviewFP_HTTPTwoUUID4OfOneCallCollapsedIsRefused(t *testing.T) {
	t.Setenv(provenswitch.Env, "1")
	verifyOff(t)
	m := rvStore(at(varMock("mock-create", "POST", "http://store/apps", `{"id":"`+rvRecA+`","auditId":"`+rvRecB+`"}`, 201, `{"ok":true}`,
		models.MockVariables{
			"appId":   {Recorded: rvRecA, Bind: "body.id", Format: models.VariableFormatUUID4},
			"auditId": {Recorded: rvRecB, Bind: "body.auditId", Format: models.VariableFormatUUID4},
		}), 1))
	db := &varDb{perTest: []*models.Mock{m}}
	db.table.Start(nil)
	if ok, got, _ := matchVar(t, newHTTP(), db, liveReq("POST", "http://store/apps", `{"id":"`+rvLiveX+`","auditId":"`+rvLiveX+`"}`)); ok {
		t.Errorf("FALSE PASS: one live id %s bound to two minted ids of one call (%s)", rvLiveX, got.Name)
	}
	db2 := &varDb{perTest: []*models.Mock{rvStore(at(varMock("mock-create", "POST", "http://store/apps", `{"id":"`+rvRecA+`","auditId":"`+rvRecB+`"}`, 201, `{"ok":true}`,
		models.MockVariables{
			"appId":   {Recorded: rvRecA, Bind: "body.id", Format: models.VariableFormatUUID4},
			"auditId": {Recorded: rvRecB, Bind: "body.auditId", Format: models.VariableFormatUUID4},
		}), 1))}}
	db2.table.Start(nil)
	if ok, _, diag := matchVar(t, newHTTP(), db2, liveReq("POST", "http://store/apps", `{"id":"`+rvLiveX+`","auditId":"`+rvLiveY+`"}`)); !ok {
		t.Fatalf("control: two distinct fresh ids were refused: %+v", diag)
	}
}

// Collapsing entity A (whole uuid4) onto entity B (bound by words) must be
// refused at HTTP replay.
func TestReviewFP_HTTPWholeUUID4AndAnotherEntitysWordVariablesCollapsedIsRefused(t *testing.T) {
	t.Setenv(provenswitch.Env, "1")
	verifyOff(t)
	words := func(s string) []string {
		return strings.Split(s, "-")
	}
	bVars := models.MockVariables{}
	for k, w := range words(rvRecB) {
		bVars["thingId"+strconv.Itoa(k)] = models.MockVariable{Recorded: w, Bind: "body.key#" + strconv.Itoa(k+1)}
	}
	thing := rvStore(at(varMock("mock-thing", "POST", "http://store/things", `{"key":"thing:`+rvRecB+`"}`, 201, `{"ok":true}`, bVars), 1))
	app := rvStore(at(varMock("mock-app", "POST", "http://store/apps", `{"id":"`+rvRecA+`"}`, 201, `{"ok":true}`,
		models.MockVariables{"appId": {Recorded: rvRecA, Bind: "body.id", Format: models.VariableFormatUUID4}}), 2))
	db := &varDb{perTest: []*models.Mock{thing, app}}
	db.table.Start(nil)
	h := newHTTP()
	if ok, got, diag := matchVar(t, h, db, liveReq("POST", "http://store/things", `{"key":"thing:`+rvLiveX+`"}`)); !ok || got == nil || got.Name != "mock-thing" {
		t.Fatalf("thing: ok=%v got=%v diag=%+v; want mock-thing", ok, got, diag)
	}
	if ok, got, _ := matchVar(t, h, db, liveReq("POST", "http://store/apps", `{"id":"`+rvLiveX+`"}`)); ok {
		t.Errorf("FALSE PASS: app (recorded %s) and thing (recorded %s) both bound to one live id %s, served by %s", rvRecA, rvRecB, rvLiveX, got.Name)
	}
}

// Under mock.times: strict (timeForm off), an expiry recorded an hour after the
// creation time written as the creation time must be refused (FD-3).
func TestReviewFP_HTTPStrictTimesExpiryWrittenAsCreationIsRefused(t *testing.T) {
	t.Setenv(provenswitch.Env, "1")
	verifyOff(t)
	t0 := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	const recC, recE, live = "1796200000", "1796203600", "1796205600"
	session := rvStore(at(varMock("mock-session", "POST", "http://store/sessions", `{"createdAt":`+recC+`,"expiresAt":`+recE+`}`, 201, `{"ok":true}`,
		models.MockVariables{
			"createdAt": {Recorded: recC, Bind: "body.createdAt", Clock: []models.ClockRead{{At: t0, Res: time.Second}}},
			"expiresAt": {Recorded: recE, Bind: "body.expiresAt", Clock: []models.ClockRead{{At: t0.Add(time.Hour), Res: time.Second}}},
		}), 1))
	db := &varDb{perTest: []*models.Mock{session}}
	db.table.Start(nil)
	if ok, got, _ := matchVar(t, newHTTP(), db, liveReq("POST", "http://store/sessions", `{"createdAt":`+live+`,"expiresAt":`+live+`}`)); ok {
		t.Errorf("FALSE PASS: expiresAt (recorded 1h after createdAt) written as createdAt was served by %s", got.Name)
	}
}

// Under the time default (timeForm: true), two plain reads of now recorded 5s
// apart across calls pass when fast replay compresses them into one second,
// while an offset expiry (+1h) stays refused even under timeForm: true and
// strict times (timeForm: false) refuses the 5s gap too.
func TestHTTPClockGap_TimeFormNowPassesAndExpiryStillRefused(t *testing.T) {
	t.Setenv(provenswitch.Env, "1")
	verifyOff(t)
	t0 := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	const rec1, rec2, recExp, live = "1796205600", "1796205605", "1796209200", "1796210000"

	mkCall := func(name, path, field, rec string, callAt, readAt time.Time) *models.Mock {
		m := rvStore(varMock(name, "POST", "http://store"+path, `{"`+field+`":`+rec+`}`, 201, `{"ok":true}`,
			models.MockVariables{
				field: {Recorded: rec, Bind: "body." + field, Clock: []models.ClockRead{{At: readAt, Res: time.Second}}},
			}))
		m.Spec.ReqTimestampMock = callAt
		m.Spec.ResTimestampMock = callAt.Add(time.Millisecond)
		return m
	}

	// 1. Two plain now reads 5s apart: PASS under timeForm=true, FAIL under strict.
	for _, timeForm := range []bool{true, false} {
		m1 := mkCall("mock-create", "/items", "createdAt", rec1, t0, t0)
		m2 := mkCall("mock-audit", "/audit", "auditedAt", rec2, t0.Add(5*time.Second), t0.Add(5*time.Second))
		db := timedVarDb{varDb: &varDb{perTest: []*models.Mock{m1, m2}}, timeForm: timeForm}
		db.table.Start(nil)
		h := newHTTP()
		if ok, _, _, err := h.match(t.Context(), liveReq("POST", "http://store/items", `{"createdAt":`+live+`}`), db, nil, nil, nil, true, false, false, true, true); err != nil || !ok {
			t.Fatalf("timeForm=%v first call: ok=%v err=%v", timeForm, ok, err)
		}
		ok, _, _, err := h.match(t.Context(), liveReq("POST", "http://store/audit", `{"auditedAt":`+live+`}`), db, nil, nil, nil, true, false, false, true, true)
		if err != nil {
			t.Fatalf("timeForm=%v second call err: %v", timeForm, err)
		}
		if ok != timeForm {
			t.Errorf("timeForm=%v: two plain now reads 5s apart got ok=%v, want %v", timeForm, ok, timeForm)
		}
	}

	// 2. Expiry +1h after callAt: REFUSED even under timeForm=true (FD-3).
	mCreate := mkCall("mock-create", "/sessions", "createdAt", rec1, t0, t0)
	mExpire := mkCall("mock-expire", "/sessions/exp", "expiresAt", recExp, t0.Add(2*time.Second), t0.Add(time.Hour))
	dbExp := timedVarDb{varDb: &varDb{perTest: []*models.Mock{mCreate, mExpire}}, timeForm: true}
	dbExp.table.Start(nil)
	h := newHTTP()
	if ok, _, _, err := h.match(t.Context(), liveReq("POST", "http://store/sessions", `{"createdAt":`+live+`}`), dbExp, nil, nil, nil, true, false, false, true, true); err != nil || !ok {
		t.Fatalf("expiry test first call: ok=%v err=%v", ok, err)
	}
	if ok, got, _, err := h.match(t.Context(), liveReq("POST", "http://store/sessions/exp", `{"expiresAt":`+live+`}`), dbExp, nil, nil, nil, true, false, false, true, true); err != nil || ok {
		t.Errorf("FD-3 FALSE PASS under timeForm=true: expiry +1h written as createdAt was served by %v (ok=%v err=%v)", got, ok, err)
	}
}

// Verify HTTP Format enforcement on both regular and echo variables (kills B2
// / H09 / H10 mutants without spinning on refusal).
func TestHTTPMintedFormat_BindAndEchoEnforceShapeAndFreshness(t *testing.T) {
	t.Setenv(provenswitch.Env, "1")
	verifyOff(t)
	for _, echo := range []bool{false, true} {
		name := "bind"
		if echo {
			name = "echo"
		}
		t.Run(name, func(t *testing.T) {
			m := rvStore(at(varMock("mock-create", "POST", "http://store/apps", `{"id":"`+rvRecA+`"}`, 201, `{"id":"`+rvRecA+`"}`,
				models.MockVariables{"appId": {Recorded: rvRecA, Bind: "body.id", Answer: []string{"body.id"}, Echo: echo, Format: models.VariableFormatUUID4}}), 1))
			db := &varDb{perTest: []*models.Mock{m}}
			db.table.Start(nil)
			h := newHTTP()

			// Bad shape rejected.
			ok, _, diag := matchVar(t, h, db, liveReq("POST", "http://store/apps", `{"id":"not-a-uuid"}`))
			wantProblem(t, ok, diag, "minted value of another shape")

			// Recorded value rejected.
			ok, _, diag = matchVar(t, h, db, liveReq("POST", "http://store/apps", `{"id":"`+rvRecA+`"}`))
			wantProblem(t, ok, diag, "minted value reused")

			// Fresh v4 UUID passes.
			ok, got, diag := matchVar(t, h, db, liveReq("POST", "http://store/apps", `{"id":"`+rvLiveX+`"}`))
			if !ok || got == nil || !strings.Contains(got.Spec.HTTPResp.Body, rvLiveX) {
				t.Fatalf("fresh v4 UUID failed: ok=%v got=%v diag=%+v", ok, got, diag)
			}
		})
	}
}

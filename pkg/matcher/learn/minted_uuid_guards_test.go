package learn

import (
	"strings"
	"testing"
	"time"

	"go.keploy.io/server/v3/pkg/models"
)

const (
	guardRec  = "fff805f2-e2c5-4c0e-a656-6ac238c8b5c9"
	guardLive = "7a91c304-8b2d-4f19-9e01-2c4b8a7d6e5f"
)

func guardNotMinted(t *testing.T, what string, ds []Decision) {
	t.Helper()
	for _, d := range ds {
		if d.Format != "" || d.Outcome == OutcomeFresh {
			t.Errorf("FALSE PASS (%s): learned as made anew here: %s (Format %q)", what, oDescribe(ds), d.Format)
			return
		}
	}
}

func TestReviewFP_ClientSuppliedV4UUIDIsBoundToTheRequestNotMinted(t *testing.T) {
	base := time.Date(2026, 11, 24, 6, 45, 0, 0, time.UTC)
	gap := 65 * time.Second
	for _, c := range []struct {
		what string
		req  func(id string, at time.Time) *models.HTTPReq
	}{
		{"query", func(id string, at time.Time) *models.HTTPReq {
			return &models.HTTPReq{Method: "GET", URL: "http://localhost:8083/apps/check?appId=" + id, Timestamp: at, Header: map[string]string{"Host": "localhost:8083"}}
		}},
		{"path", func(id string, at time.Time) *models.HTTPReq {
			return &models.HTTPReq{Method: "PUT", URL: "http://localhost:8083/apps/" + id, Timestamp: at, Header: map[string]string{"Host": "localhost:8083", "Content-Type": "application/json"}, Body: `{"name":"x"}`}
		}},
		{"json body", func(id string, at time.Time) *models.HTTPReq {
			return &models.HTTPReq{Method: "POST", URL: "http://localhost:8083/apps", Timestamp: at, Header: map[string]string{"Host": "localhost:8083", "Content-Type": "application/json"}, Body: `{"id":"` + id + `","name":"x"}`}
		}},
	} {
		t.Run(c.what, func(t *testing.T) {
			tr := NewTracker()
			tr.Begin()
			tr.SetCases([]ClientCase{{Name: "test-1", Req: c.req(guardRec, base.Add(5*time.Millisecond))}})
			if !tr.Incoming(c.req(guardLive, base.Add(gap+5*time.Millisecond)), "", base.Add(gap+5*time.Millisecond)) {
				t.Fatal("client request paired with none")
			}
			in := iCall("body.cmd.filter.appId", String, guardRec, guardLive, base.Add(60*time.Millisecond), base.Add(gap+60*time.Millisecond), nil, tr.Placed().Earlier, nil)
			in.Drifts = clockedDrifts()
			ds := Decide(in)
			guardNotMinted(t, "client-supplied id in the "+c.what, ds)
			if len(ds) != 1 || ds[0].Outcome != OutcomeValue || ds[0].From.Mock != "test case test-1" {
				t.Errorf("client-supplied id in the %s: %s; want one whole Value of test case test-1", c.what, oDescribe(ds))
			}
		})
	}
}

func TestReviewFP_TestGivenV4UUIDIsBoundToTheGivenNotMinted(t *testing.T) {
	ds := Decide(oInput("body.cmd.filter.appId", guardRec, guardLive, []Earlier{TestGiven("test o::TestApp", "given:app", guardRec, guardLive)}, nil))
	guardNotMinted(t, "test given", ds)
}

func TestReviewFP_V4UUIDAnEarlierAnswerHeldIsBoundNotMinted(t *testing.T) {
	ds := Decide(oInput("body.cmd.filter.appId", guardRec, guardLive,
		oServed("mock-10", false, false, Response, oText("body.data.id", guardRec), guardLive, time.Second), nil))
	guardNotMinted(t, "an earlier answer's id", ds)
	if len(ds) != 1 || ds[0].Outcome != OutcomeValue || ds[0].From.Mock != "mock-10" {
		t.Errorf("an earlier answer's id: %s; want one whole Value of mock-10's answer", oDescribe(ds))
	}
}

func TestReviewFP_FReusedAnEarlierCallsIDWhereTheRecordingHadTwo(t *testing.T) {
	const recOther = "0b1c2d3e-4f5a-4b6c-8d7e-9f0a1b2c3d4e"
	ds := Decide(oInput("body.docs.msgs.0.auditOf", guardRec, guardLive,
		oServed("mock-10", false, false, Request, oText("body.docs.msgs.0._id", recOther), guardLive, time.Second), nil))
	guardNotMinted(t, "F reused an earlier call's id", ds)
}

func guardTwoFields(a, b, recA, livA, recB, livB string) Input {
	rec := Shape{Leaves: map[string]Leaf{
		a: {Path: a, Noise: a, Type: String, Value: recA},
		b: {Path: b, Noise: b, Type: String, Value: recB},
	}}
	live := Shape{Leaves: map[string]Leaf{
		a: {Path: a, Noise: a, Type: String, Value: livA},
		b: {Path: b, Noise: b, Type: String, Value: livB},
	}}
	return Input{
		Mock:    "mock-insert",
		Rec:     rec,
		Live:    live,
		Drift:   []string{a, b},
		PlaceOf: func(l Leaf, _ bool) (string, bool) { return l.Path, true },
		Caps:    Caps{BindAtWord: true, AnswerAtWord: true, FViewStated: true},
	}
}

// Every decision produced by oneMintedID / autoMintedUses / mintedUses must
// carry a non-empty legible Line and never leave an unchecked word beside a
// keploy.yml minted rule.
func TestAutoMintedDecisionsAreLegible(t *testing.T) {
	const other = "11111111-2222-4333-8444-555555555555"
	cases := []struct {
		name string
		in   Input
	}{
		{"bare first, apps/ copy", guardTwoFields("body._id", "body.ref", guardRec, guardLive, "apps/"+guardRec, "apps/"+guardLive)},
		{"apps/ first, bare copy", guardTwoFields("body._id", "body.ref", "apps/"+guardRec, "apps/"+guardLive, guardRec, guardLive)},
		{"x-prefixed first, bare copy", guardTwoFields("body._id", "body.ref", "x"+guardRec, "x"+guardLive, guardRec, guardLive)},
		{"apps/ first, bare copy of another F value", guardTwoFields("body._id", "body.ref", "apps/"+guardRec, "apps/"+guardLive, guardRec, other)},
		{"bare first, apps/ copy of another F value", guardTwoFields("body._id", "body.ref", guardRec, guardLive, "apps/"+guardRec, "apps/"+other)},
	}
	ruled := guardTwoFields("body._id", "body.ref", "apps/"+guardRec, "apps/"+guardLive, guardRec, guardLive)
	ruled.Source = mMintedAs("body._id", models.MintedForm{})
	cases = append(cases, struct {
		name string
		in   Input
	}{"minted rule on apps/ field, bare copy", ruled})
	ruledOther := guardTwoFields("body._id", "body.ref", "apps/"+guardRec, "apps/"+guardLive, guardRec, other)
	ruledOther.Source = mMintedAs("body._id", models.MintedForm{})
	cases = append(cases, struct {
		name string
		in   Input
	}{"minted rule on apps/ field, bare copy of another F value", ruledOther})
	for _, c := range cases {
		ds := Decide(c.in)
		for i, d := range ds {
			if strings.TrimSpace(d.Line) == "" {
				t.Errorf("ILLEGIBLE %s: decision %d has no line: outcome=%v at=%+v rec=%q live=%q from=%+v", c.name, i, d.Outcome, d.At, d.Recorded, d.Full, d.From)
			}
			if d.Outcome == OutcomeFresh && d.At.Word >= 0 && d.Minted == nil && d.Format == "" && strings.Contains(c.name, "minted rule") {
				t.Errorf("UNCHECKED %s: decision %d is a word made anew with neither a rule nor a format: %+v", c.name, i, d)
			}
		}
	}
}

// A keploy.yml minted rule on a v4 UUID decides the field via the rule
// (Minted != nil, Format == ""), not auto-learned uuid4.
func TestMintedRuleTakesPrecedenceOverAutoUUID4(t *testing.T) {
	in := oInput(mPath, mRec, mLiv, nil, nil)
	in.Source = mMinted(mPath)
	ds := Decide(in)
	mFresh(t, "every word made anew, real v4", ds, mRec, mLiv, mForm)
	for _, d := range ds {
		if d.Format != "" {
			t.Errorf("rule decision also carries auto format %q: %+v", d.Format, d)
		}
	}
}

// A place of unknown state holding a 4-hex middle group standalone must still
// fail closed (refused), while a group inside another UUID is chance.
func TestUnknownStatePlaceRealV4StandaloneRefused(t *testing.T) {
	const (
		p     = "body.docs.msgs.0._id"
		rec   = "ed35a78f-905c-48d1-bc3d-a07311678c73"
		live  = "3f0c9a12-7e6d-4b8a-9e21-5c6d7e8f9a0b"
		other = "b0fd3b58-3ff5-48d1-a1b2-c3d4e5f60718"
	)
	code := oText("body.cursor.firstBatch.0.code", "48d1")
	for _, tc := range []struct {
		what    string
		earlier []Earlier
	}{
		{"standalone group, no answer time", oServed("mock-231", true, false, Response, code, "48d1", 0)},
		{"standalone group, answered at call", oServed("mock-231", true, false, Response, code, "48d1", 2*time.Second)},
	} {
		ds := Decide(oInput(p, rec, live, tc.earlier, nil))
		refused := false
		for _, d := range ds {
			if d.Outcome == OutcomeRefused {
				refused = true
			}
		}
		if !refused {
			t.Errorf("FALSE GREEN: %s: %s; want refused (unknown)", tc.what, oDescribe(ds))
		}
	}
	id := oText("body.cursor.firstBatch.0._id", other)
	ds := Decide(oInput(p, rec, live, oServed("mock-231", true, false, Response, id, other, 0), nil))
	if len(ds) != 1 || ds[0].Outcome != OutcomeFresh || ds[0].Format != models.VariableFormatUUID4 {
		t.Errorf("group inside another id: %s; want whole uuid4 fresh", oDescribe(ds))
	}
}

// Section 6(b) & middle-group guards: a changed field holding R's group in R
// and F's group in F at one spot (even embedded, ~2^-32 by chance) must fall
// back to word-by-word so derivation is bound/caught; covers all three middle
// groups (words 1, 2, 3 — kills L10b, L10c) and test givens (kills L07).
func TestOneMintedID_MiddleGroupDerivationAndGivenGuards(t *testing.T) {
	const (
		rec  = "fff805f2-e2c5-4c0e-a656-6ac238c8b5c9"
		live = "7a91c304-8b2d-4f19-9e01-2c4b8a7d6e5f"
	)
	for _, tc := range []struct {
		name string
		r, l string
	}{
		{"word 1 embedded in one changed field", "prefix-e2c5-suffix", "prefix-8b2d-suffix"},
		{"word 2 embedded in one changed field", "prefix-4c0e-suffix", "prefix-4f19-suffix"},
		{"word 3 embedded in one changed field", "prefix-a656-suffix", "prefix-9e01-suffix"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			earlier := oServed("mock-prev", false, false, Response, oText("body.data.tag", tc.r), tc.l, time.Second)
			ds := Decide(oInput("body.id", rec, live, earlier, nil))
			for _, d := range ds {
				if d.Format == models.VariableFormatUUID4 && d.At.Word == -1 {
					t.Errorf("%s: learned whole uuid4 instead of falling back to words: %s", tc.name, oDescribe(ds))
				}
			}
		})
	}

	// Test given holding a middle group (kills L07).
	t.Run("test given holds middle group", func(t *testing.T) {
		ds := Decide(oInput("body.id", rec, live, []Earlier{TestGiven("test t1", "given:tag", "e2c5", "8b2d")}, nil))
		for _, d := range ds {
			if d.Format == models.VariableFormatUUID4 && d.At.Word == -1 {
				t.Errorf("test given middle group: learned whole uuid4 instead of falling back: %s", oDescribe(ds))
			}
		}
	})
}

// High-entropy cross-run guard (L04), served-views guard (L05), and outside
// guard (L06) prevent minting whole when a high-entropy word appears in any
// earlier run/view/outside place.
func TestOneMintedID_HighEntropyGuards(t *testing.T) {
	const (
		rec  = "fff805f2-e2c5-4c0e-a656-6ac238c8b5c9"
		live = "7a91c304-8b2d-4f19-9e01-2c4b8a7d6e5f"
	)

	// Cross-run: R's word 0 appears in F's earlier value (kills L04).
	t.Run("cross-run high-entropy word in live of earlier call", func(t *testing.T) {
		earlier := oServed("mock-prev", false, false, Response, oText("body.data.k", "other"), "key-"+rec[0:8], time.Second)
		ds := Decide(oInput("body.id", rec, live, earlier, nil))
		for _, d := range ds {
			if d.Format == models.VariableFormatUUID4 && d.At.Word == -1 {
				t.Errorf("cross-run word0: learned whole uuid4 instead of falling back: %s", oDescribe(ds))
			}
		}
	})

	// ServedChanged view holds F's word 4 (kills L05).
	t.Run("multi-view raw holds F high-entropy word", func(t *testing.T) {
		baseMock := oPgMock("mock-40", time.Second, "SELECT id", []models.PostgresV3Cells{{{Value: "unrelated"}}}, "SELECT 1")
		view1 := oPgMock("mock-40", time.Second, "SELECT id", []models.PostgresV3Cells{{{Value: "v1"}}}, "SELECT 1")
		view2 := oPgMock("mock-40", time.Second, "SELECT id", []models.PostgresV3Cells{{{Value: "ref-" + live[24:36]}}}, "SELECT 1")
		raw := RawOf(baseMock, true).ServedIn(1, 2).ServedChanged(RawOf(view1, true), RawOf(view2, true))
		ds := Decide(oInput("body.id", rec, live, nil, []Raw{raw}))
		for _, d := range ds {
			if d.Format == models.VariableFormatUUID4 && d.At.Word == -1 {
				t.Errorf("ServedChanged view word4: learned whole uuid4 instead of falling back: %s", oDescribe(ds))
			}
		}
	})

	// Outside place (another test's mock) holds R's word 0 (kills L06).
	t.Run("outside recording holds high-entropy word", func(t *testing.T) {
		otherMock := oPgMock("mock-other-test", time.Second, "SELECT id", []models.PostgresV3Cells{{{Value: "other-" + rec[0:8]}}}, "SELECT 1")
		raw := RawOf(otherMock, true).ServedAs(1).ServedAsRecorded().OfAnotherTest()
		ds := Decide(oInput("body.id", rec, live, nil, []Raw{raw}))
		for _, d := range ds {
			if d.Format == models.VariableFormatUUID4 && d.At.Word == -1 {
				t.Errorf("outside recording word0: learned whole uuid4 instead of falling back: %s", oDescribe(ds))
			}
		}
	})

	// Outside place holds standalone middle group in both runs (kills L09).
	t.Run("outside recording holds standalone middle group in both runs", func(t *testing.T) {
		otherRec := oPgMock("mock-outside-mid", time.Second, "SELECT code", []models.PostgresV3Cells{{{Value: rec[9:13]}}}, "SELECT 1")
		otherLive := oPgMock("mock-outside-mid", time.Second, "SELECT code", []models.PostgresV3Cells{{{Value: live[9:13]}}}, "SELECT 1")
		raw := RawOf(otherRec, true).ServedAs(1).ServedLive(RawOf(otherLive, true)).OfAnotherTest()
		ds := Decide(oInput("body.id", rec, live, nil, []Raw{raw}))
		for _, d := range ds {
			if d.Format == models.VariableFormatUUID4 && d.At.Word == -1 {
				t.Errorf("outside recording middle group: learned whole uuid4 instead of falling back: %s", oDescribe(ds))
			}
		}
	})
}

// MergeVariable preserves Format from the binding side (kills L15).
func TestMergeVariable_PreservesFormat(t *testing.T) {
	useOnly := models.MockVariable{
		Recorded: guardRec,
		Use:      []string{"body.ref"},
	}
	bindSide := models.MockVariable{
		Recorded: guardRec,
		Bind:     "body.id",
		Format:   models.VariableFormatUUID4,
	}
	merged := MergeVariable(useOnly, bindSide)
	if merged.Format != models.VariableFormatUUID4 || merged.Bind != "body.id" {
		t.Fatalf("MergeVariable dropped Format: %+v", merged)
	}
}

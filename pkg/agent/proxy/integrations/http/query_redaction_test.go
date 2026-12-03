package http

import (
	"context"
	"net/url"
	"strings"
	"sync"
	"testing"

	"go.keploy.io/server/v3/pkg/models"
)

func reverseValue(v string) string {
	r := []rune(v)
	for i, j := 0, len(r)-1; i < j; i, j = i+1, j-1 {
		r[i], r[j] = r[j], r[i]
	}
	return string(r)
}

func useTestQueryParamRedaction(t *testing.T, f QueryParamRedaction) {
	t.Helper()
	SetQueryParamRedaction(f)
	t.Cleanup(func() { SetQueryParamRedaction(nil) })
}

func TestQueryParamsMatch_RedactionHook(t *testing.T) {
	h := newHTTP()

	t.Run("pass1 matches single, JSON comma-space, repeated, and nested values", func(t *testing.T) {
		useTestQueryParamRedaction(t, func(name, live string) (string, bool) {
			switch name {
			case "otp", "pass", "redirect_uri":
				return "red:" + reverseValue(live), true
			case "variables":
				return strings.ReplaceAll(live, `"secret"`, `"red:terces"`), strings.Contains(live, `"secret"`)
			case "token", "next":
				if live == "a1" || live == "/a" {
					return "", false
				}
				return "red:" + reverseValue(live), true
			default:
				return "", false
			}
		})

		cases := []struct {
			name       string
			mockParams map[string]string
			reqQuery   url.Values
		}{
			{
				name:       "short otp value",
				mockParams: map[string]string{"otp": "red:319284"},
				reqQuery:   url.Values{"otp": {"482913"}},
			},
			{
				name:       "short password value",
				mockParams: map[string]string{"pass": "red:2retnuh"},
				reqQuery:   url.Values{"pass": {"hunter2"}},
			},
			{
				name:       "single JSON value containing comma-space",
				mockParams: map[string]string{"variables": `{"a": "x, y", "password": "red:terces"}`},
				reqQuery:   url.Values{"variables": {`{"a": "x, y", "password": "secret"}`}},
			},
			{
				name:       "repeated key reordered with one plain and one redacted member",
				mockParams: map[string]string{"token": "a1, red:terces"},
				reqQuery:   url.Values{"token": {"secret", "a1"}},
			},
			{
				name:       "repeated nested URL values reordered",
				mockParams: map[string]string{"next": "/a, red:12kot=nekot?teser/"},
				reqQuery:   url.Values{"next": {"/reset?token=tok21", "/a"}},
			},
			{
				name:       "semicolon and nested query value",
				mockParams: map[string]string{"redirect_uri": "red:" + reverseValue("https://app.example/cb?token=bc;mode=1")},
				reqQuery:   url.Values{"redirect_uri": {"https://app.example/cb?token=bc;mode=1"}},
			},
			{
				name:       "duplicate redacted slots",
				mockParams: map[string]string{"token": "red:terces, red:terces"},
				reqQuery:   url.Values{"token": {"secret", "secret"}},
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				if !h.QueryParamsMatch(tc.mockParams, tc.reqQuery, nil, false) {
					t.Fatalf("QueryParamsMatch(autoDynamic=false) = false, want true")
				}
				if !h.QueryParamsMatch(tc.mockParams, tc.reqQuery, nil, true) {
					t.Fatalf("QueryParamsMatch(autoDynamic=true) = false, want true")
				}
			})
		}
	})

	t.Run("exact bipartite matching handles augmenting path and prevents slot reuse", func(t *testing.T) {
		useTestQueryParamRedaction(t, func(name, live string) (string, bool) {
			if name != "k" {
				return "", false
			}
			switch live {
			case "x":
				return "y", true
			case "y":
				return "z", true
			case "s":
				return "red_s", true
			default:
				return "", false
			}
		})

		// live[0]="y" can match "y" (plain) or "z" (redacted); live[1]="x" can
		// only match "y" (redacted). Exact bipartite matching finds y->z, x->y.
		if !h.QueryParamsMatch(map[string]string{"k": "y, z"}, url.Values{"k": {"y", "x"}}, nil, false) {
			t.Fatalf("expected bipartite augmenting path match to succeed")
		}
		// Two identical live secrets must NOT reuse a single recorded redacted slot.
		if h.QueryParamsMatch(map[string]string{"k": "red_s, plain"}, url.Values{"k": {"s", "s"}}, nil, false) {
			t.Fatalf("expected duplicate live secret not to reuse one recorded slot")
		}
	})

	t.Run("repeated key combines url noise and redaction", func(t *testing.T) {
		useTestQueryParamRedaction(t, func(name, live string) (string, bool) {
			if name == "k" && live == "mysecret" {
				return "red:tercesym", true
			}
			return "", false
		})
		if !h.QueryParamsMatch(
			map[string]string{"k": "ts-2025, red:tercesym"},
			url.Values{"k": {"mysecret", "ts-2026"}},
			[]string{`ts-[0-9]+`},
			false,
		) {
			t.Fatalf("expected repeated key combining urlNoise and redaction to match")
		}
	})

	t.Run("fail-closed when nil, ok=false, or different live secret", func(t *testing.T) {
		// Unregistered (nil) hook fails closed.
		SetQueryParamRedaction(nil)
		if h.QueryParamsMatch(map[string]string{"otp": "red:319284"}, url.Values{"otp": {"482913"}}, nil, false) {
			t.Fatalf("nil hook must fail closed")
		}

		// Hook refuses low-entropy 4-digit PIN (ok=false) and rejects wrong secrets.
		useTestQueryParamRedaction(t, func(name, live string) (string, bool) {
			if name == "pin" {
				return "", false
			}
			if name == "otp" {
				return "red:" + reverseValue(live), true
			}
			return "", false
		})

		if h.QueryParamsMatch(map[string]string{"pin": "9012"}, url.Values{"pin": {"4821"}}, nil, false) {
			t.Fatalf("ok=false (4-digit PIN refusal) must fail closed in pass 1")
		}
		if h.QueryParamsMatch(map[string]string{"pin": "9012"}, url.Values{"pin": {"4821"}}, nil, true) {
			t.Fatalf("ok=false (4-digit PIN refusal) must fail closed in pass 2")
		}
		if h.QueryParamsMatch(map[string]string{"otp": "red:319284"}, url.Values{"otp": {"999999"}}, nil, false) {
			t.Fatalf("different live secret must fail closed")
		}

		// Removing the hook restores fail-closed behavior.
		SetQueryParamRedaction(nil)
		if h.QueryParamsMatch(map[string]string{"otp": "red:319284"}, url.Values{"otp": {"482913"}}, nil, false) {
			t.Fatalf("SetQueryParamRedaction(nil) must remove the hook")
		}
	})
}

func TestStrictQueryDiffs_RedactionHook(t *testing.T) {
	t.Run("queryDiffs and strictDiffWith return zero diffs when hook matches", func(t *testing.T) {
		useTestQueryParamRedaction(t, func(name, live string) (string, bool) {
			switch name {
			case "otp", "variables", "redirect_uri":
				return "red:" + reverseValue(live), true
			case "token":
				if live == "a1" {
					return "", false
				}
				return "red:" + reverseValue(live), true
			case "k":
				if live == "x" {
					return "y", true
				}
				if live == "y" {
					return "z", true
				}
			}
			return "", false
		})

		k := strictKnown{}
		cases := []struct {
			name string
			rec  url.Values
			live url.Values
		}{
			{
				name: "single redacted query param",
				rec:  url.Values{"otp": {"red:319284"}},
				live: url.Values{"otp": {"482913"}},
			},
			{
				name: "JSON value containing comma-space",
				rec:  url.Values{"variables": {`red:}"y ,x":"a"{`}},
				live: url.Values{"variables": {`{"a":"x, y"}`}},
			},
			{
				name: "repeated key out of order",
				rec:  url.Values{"token": {"a1", "red:terces"}},
				live: url.Values{"token": {"secret", "a1"}},
			},
			{
				name: "bipartite augmenting path",
				rec:  url.Values{"k": {"y", "z"}},
				live: url.Values{"k": {"y", "x"}},
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				if diffs := k.queryDiffs(tc.rec, tc.live); len(diffs) != 0 {
					t.Fatalf("queryDiffs = %+v, want 0 diffs", diffs)
				}
			})
		}

		// End-to-end strictDiffWith check.
		recMock := recorded("mock-otp", "/verify?otp=red%3A319284&token=a1&token=red%3Aterces", nil, "")
		liveReq := sent("/verify?otp=482913&token=secret&token=a1", nil, "")
		if diffs := strictDiffWith(context.Background(), liveReq, destination{host: "api.example"}, recMock, strictNoise{}, nil, nil); len(diffs) != 0 {
			t.Fatalf("strictDiffWith = %+v, want 0 diffs", diffs)
		}
	})

	t.Run("strictDiffWith returns DiffKindValueChanged when nil, ok=false, wrong secret, or slot reuse", func(t *testing.T) {
		recMock := recorded("mock-otp", "/verify?otp=red%3A319284", nil, "")
		liveReq := sent("/verify?otp=482913", nil, "")

		// Hook nil.
		SetQueryParamRedaction(nil)
		diffs := strictDiffWith(context.Background(), liveReq, destination{host: "api.example"}, recMock, strictNoise{}, nil, nil)
		if len(diffs) != 1 || diffs[0].diff.Path != "query.otp" || diffs[0].diff.Kind != models.DiffKindValueChanged {
			t.Fatalf("nil hook: strictDiffWith = %+v, want single DiffKindValueChanged on query.otp", diffs)
		}

		// Hook returns ok=false (4-digit PIN refusal) or mismatches wrong secret.
		useTestQueryParamRedaction(t, func(name, live string) (string, bool) {
			if name == "pin" {
				return "", false
			}
			if name == "otp" || name == "token" {
				return "red:" + reverseValue(live), true
			}
			return "", false
		})

		pinRec := recorded("mock-pin", "/verify?pin=9012", nil, "")
		pinLive := sent("/verify?pin=4821", nil, "")
		diffs = strictDiffWith(context.Background(), pinLive, destination{host: "api.example"}, pinRec, strictNoise{}, nil, nil)
		if len(diffs) != 1 || diffs[0].diff.Path != "query.pin" || diffs[0].diff.Kind != models.DiffKindValueChanged {
			t.Fatalf("ok=false: strictDiffWith = %+v, want single DiffKindValueChanged on query.pin", diffs)
		}

		wrongLive := sent("/verify?otp=999999", nil, "")
		diffs = strictDiffWith(context.Background(), wrongLive, destination{host: "api.example"}, recMock, strictNoise{}, nil, nil)
		if len(diffs) != 1 || diffs[0].diff.Path != "query.otp" || diffs[0].diff.Kind != models.DiffKindValueChanged {
			t.Fatalf("wrong secret: strictDiffWith = %+v, want single DiffKindValueChanged on query.otp", diffs)
		}

		// Duplicate live value must not reuse a single recorded redacted slot.
		k := strictKnown{}
		diffs = k.queryDiffs(url.Values{"token": {"red:terces", "a1"}}, url.Values{"token": {"secret", "secret"}})
		if len(diffs) != 1 || diffs[0].diff.Path != "query.token" || diffs[0].diff.Kind != models.DiffKindValueChanged {
			t.Fatalf("slot reuse: queryDiffs = %+v, want single DiffKindValueChanged on query.token", diffs)
		}
	})
}

func TestQueryParamRedaction_ConcurrentRace(t *testing.T) {
	t.Cleanup(func() { SetQueryParamRedaction(nil) })
	h := newHTTP()
	k := strictKnown{}
	var wg sync.WaitGroup

	for g := range 4 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := range 200 {
				if (i+id)%2 == 0 {
					SetQueryParamRedaction(func(name, live string) (string, bool) {
						if name == "otp" {
							return "red:" + reverseValue(live), true
						}
						return "", false
					})
				} else {
					SetQueryParamRedaction(nil)
				}
			}
		}(g)
	}

	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 200 {
				_ = h.QueryParamsMatch(
					map[string]string{"otp": "red:319284"},
					url.Values{"otp": {"482913"}},
					nil,
					false,
				)
				_ = k.queryDiffs(
					url.Values{"otp": {"red:319284"}},
					url.Values{"otp": {"482913"}},
				)
			}
		}()
	}

	wg.Wait()
}

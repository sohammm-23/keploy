package http

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"

	"go.keploy.io/server/v3/pkg/models"
)

func useTestURLPathRedaction(t *testing.T, f URLPathRedaction) {
	t.Helper()
	SetURLPathRedaction(f)
	t.Cleanup(func() { SetURLPathRedaction(nil) })
}

func useTestQueryParamContextRedaction(t *testing.T, f QueryParamContextRedaction) {
	t.Helper()
	SetQueryParamContextRedaction(f)
	t.Cleanup(func() { SetQueryParamContextRedaction(nil) })
}

func TestMatchURLPath_RedactionHook(t *testing.T) {
	h := newHTTP()

	const (
		liveSlackPath = "/services/T01234567/B89ABCDEF/liveSlackSecretToken0001"
		recSlackPath  = "/services/T01234567/B89ABCDEF/redSlackSecretToken0001"
		liveJSession  = "/shop;jsessionid=LIVE_SESSION_TOKEN_987654"
		recJSession   = "/shop;jsessionid=RED_SESSION_TOKEN_987654"
		liveShortPin  = "/verify/4821"
		recShortPin   = "/verify/9012"
	)

	t.Run("without hook redacted paths miss MatchURLPath and KEPLOY_PROVEN=1 match", func(t *testing.T) {
		SetURLPathRedaction(nil)
		const (
			liveAlphaJSess = "/shop;jsessionid=LIVESESSIONTOKEN"
			recAlphaJSess  = "/shop;jsessionid=REDSESSIONTOKEN"
		)
		for _, proven := range []string{"", "1"} {
			t.Setenv("KEPLOY_PROVEN", proven)
			if h.MatchURLPath("https://hooks.slack.com"+recSlackPath, liveSlackPath, nil, false) {
				t.Fatalf("proven=%q: nil hook must miss redacted Slack path in pass 1", proven)
			}
			if h.MatchURLPath("https://shop.example"+recJSession, liveJSession, nil, false) {
				t.Fatalf("proven=%q: nil hook must miss redacted ;jsessionid= path in pass 1", proven)
			}
			if h.MatchURLPath("https://shop.example"+recAlphaJSess, liveAlphaJSess, nil, true) {
				t.Fatalf("proven=%q: nil hook must miss non-dynamic-shaped ;jsessionid= path in pass 2", proven)
			}
		}
		// Under KEPLOY_PROVEN=1 (autoURLDynamic=false), end-to-end match misses even for token-shaped segments.
		t.Setenv("KEPLOY_PROVEN", "1")
		slackMock := onHost("slack", "https://hooks.slack.com"+recSlackPath, "hooks.slack.com")
		jsessMock := onHost("jsess", "https://shop.example"+recJSession, "shop.example")
		if got, _ := matchOnce(t, context.Background(), getTo(liveSlackPath, "hooks.slack.com"), slackMock); got != nil {
			t.Fatalf("proven=1 without hook must miss Slack path, got %v", got)
		}
		if got, _ := matchOnce(t, context.Background(), getTo(liveJSession, "shop.example"), jsessMock); got != nil {
			t.Fatalf("proven=1 without hook must miss ;jsessionid= path, got %v", got)
		}
	})

	t.Run("with hook matches exact redacted paths and rejects different secret or ok=false refusal", func(t *testing.T) {
		useTestURLPathRedaction(t, func(livePath string) (string, bool) {
			if strings.HasPrefix(livePath, "/services/T01234567/B89ABCDEF/") {
				seg := strings.TrimPrefix(livePath, "/services/T01234567/B89ABCDEF/")
				if seg == "liveSlackSecretToken0001" {
					return recSlackPath, true
				}
				return "/services/T01234567/B89ABCDEF/red:" + reverseValue(seg), true
			}
			if strings.HasPrefix(livePath, "/shop;jsessionid=") {
				tok := strings.TrimPrefix(livePath, "/shop;jsessionid=")
				if tok == "LIVE_SESSION_TOKEN_987654" {
					return recJSession, true
				}
				return "/shop;jsessionid=red:" + reverseValue(tok), true
			}
			// Simulate minRedactionSpace refusal for low-entropy short value.
			if strings.HasPrefix(livePath, "/verify/") {
				return "", false
			}
			return "", false
		})

		for _, proven := range []string{"", "1"} {
			t.Setenv("KEPLOY_PROVEN", proven)
			if !h.MatchURLPath("https://hooks.slack.com"+recSlackPath, liveSlackPath, nil, false) {
				t.Fatalf("proven=%q: expected redacted Slack path to match", proven)
			}
			if !h.MatchURLPath("https://shop.example"+recJSession, liveJSession, nil, false) {
				t.Fatalf("proven=%q: expected redacted ;jsessionid= path to match", proven)
			}
			// Different secret must fail closed.
			if h.MatchURLPath("https://hooks.slack.com"+recSlackPath, "/services/T01234567/B89ABCDEF/differentSecretToken9999", nil, false) {
				t.Fatalf("proven=%q: different Slack secret must miss", proven)
			}
			if h.MatchURLPath("https://shop.example"+recJSession, "/shop;jsessionid=OTHER_SESSION_TOKEN_0000", nil, false) {
				t.Fatalf("proven=%q: different ;jsessionid= secret must miss", proven)
			}
			// Refusal (ok=false) must fail closed.
			if h.MatchURLPath("https://api.example"+recShortPin, liveShortPin, nil, false) {
				t.Fatalf("proven=%q: ok=false refusal must miss", proven)
			}
		}
	})
}

func TestHTTPMatch_URLPathRedaction_EndToEndAndHost(t *testing.T) {
	const (
		liveSlackPath = "/services/T01234567/B89ABCDEF/liveSlackSecretToken0001"
		recSlackPath  = "/services/T01234567/B89ABCDEF/redSlackSecretToken0001"
		liveJSession  = "/shop;jsessionid=LIVE_SESSION_TOKEN_987654"
		recJSession   = "/shop;jsessionid=RED_SESSION_TOKEN_987654"
	)

	useTestURLPathRedaction(t, func(livePath string) (string, bool) {
		switch livePath {
		case liveSlackPath:
			return recSlackPath, true
		case liveJSession:
			return recJSession, true
		default:
			if strings.HasPrefix(livePath, "/services/T01234567/B89ABCDEF/") {
				return "/services/T01234567/B89ABCDEF/red:" + reverseValue(strings.TrimPrefix(livePath, "/services/T01234567/B89ABCDEF/")), true
			}
			if strings.HasPrefix(livePath, "/shop;jsessionid=") {
				return "/shop;jsessionid=red:" + reverseValue(strings.TrimPrefix(livePath, "/shop;jsessionid=")), true
			}
			return "", false
		}
	})

	slackMock := onHost("slack-webhook", "https://hooks.slack.com"+recSlackPath, "hooks.slack.com")
	jsessMock := onHost("shop-jsession", "https://shop.example"+recJSession, "shop.example")

	for _, proven := range []string{"", "1"} {
		t.Run("proven="+proven, func(t *testing.T) {
			t.Setenv("KEPLOY_PROVEN", proven)

			// Plain store (matchOnce)
			if got, _ := matchOnce(t, context.Background(), getTo(liveSlackPath, "hooks.slack.com"), slackMock, jsessMock); got == nil || got.Name != "slack-webhook" {
				t.Fatalf("plain store Slack: got %v, want slack-webhook", got)
			}
			if got, _ := matchOnce(t, context.Background(), getTo(liveJSession, "shop.example"), slackMock, jsessMock); got == nil || got.Name != "shop-jsession" {
				t.Fatalf("plain store jsessionid: got %v, want shop-jsession", got)
			}

			// Keyed store (exercises keyedExactBody / keyedLaxRead / keyedStrictRead)
			kdb := keyedDB(slackMock, jsessMock)
			ok, got, _, err := newHTTP().match(context.Background(), getTo(liveJSession, "shop.example"), kdb, nil, nil, nil, false, false, false, true, false)
			if err != nil || !ok || got == nil || got.Name != "shop-jsession" {
				t.Fatalf("keyed store jsessionid: ok=%v got=%v err=%v; want shop-jsession", ok, got, err)
			}
			kdb2 := keyedDB(slackMock, jsessMock)
			ok, got, _, err = newHTTP().match(context.Background(), getTo(liveSlackPath, "hooks.slack.com"), kdb2, nil, nil, nil, false, false, false, true, false)
			if err != nil || !ok || got == nil || got.Name != "slack-webhook" {
				t.Fatalf("keyed store Slack: ok=%v got=%v err=%v; want slack-webhook", ok, got, err)
			}

			// Wrong secret must miss even with keyed store.
			kdbWrong := keyedDB(slackMock, jsessMock)
			ok, got, _, err = newHTTP().match(context.Background(), getTo("/shop;jsessionid=WRONG_SESSION_TOKEN_0000", "shop.example"), kdbWrong, nil, nil, nil, false, false, false, true, false)
			if err != nil || ok || got != nil {
				t.Fatalf("wrong jsessionid secret: ok=%v got=%v err=%v; want miss", ok, got, err)
			}

			// Under KEPLOY_PROVEN=1, wrong host must still miss even when redacted path matches.
			if proven == "1" {
				if got, _ := matchOnce(t, context.Background(), getTo(liveSlackPath, "evil.example"), slackMock); got != nil {
					t.Fatalf("wrong host under proven=1: got %v, want miss", got)
				}
			}
		})
	}
}

func TestStrictPathDiffsAndIndex_URLPathRedaction(t *testing.T) {
	t.Setenv("KEPLOY_PROVEN", "1")
	const (
		liveJSession = "/shop;jsessionid=LIVE_SESSION_TOKEN_987654"
		recJSession  = "/shop;jsessionid=RED_SESSION_TOKEN_987654"
	)

	recMock := recorded("mock-jsess", recJSession, nil, "")
	liveReq := sent(liveJSession, nil, "")

	// Without hook: strictDiffWith reports path diff.
	SetURLPathRedaction(nil)
	diffs := strictDiffWith(context.Background(), liveReq, destination{host: "api.example"}, recMock, strictNoise{}, nil, nil)
	if len(diffs) != 1 || diffs[0].diff.Path != "path" || diffs[0].diff.Kind != models.DiffKindValueChanged {
		t.Fatalf("nil hook: strictDiffWith = %+v, want single path DiffKindValueChanged", diffs)
	}

	useTestURLPathRedaction(t, func(livePath string) (string, bool) {
		if strings.HasPrefix(livePath, "/shop;jsessionid=") {
			tok := strings.TrimPrefix(livePath, "/shop;jsessionid=")
			if tok == "LIVE_SESSION_TOKEN_987654" {
				return recJSession, true
			}
			return "/shop;jsessionid=red:" + reverseValue(tok), true
		}
		return "", false
	})

	// Matching redacted path produces zero diffs, passes strictSieve, strictFits (with verify=true), and strictIndex.
	if diffs := strictDiffWith(context.Background(), liveReq, destination{host: "api.example"}, recMock, strictNoise{}, nil, nil); len(diffs) != 0 {
		t.Fatalf("with hook: strictDiffWith = %+v, want 0 diffs", diffs)
	}
	fits, err := strictFits(context.Background(), liveReq, destination{host: "api.example"}, []*models.Mock{recMock}, strictNoise{}, true)
	if err != nil || len(fits) != 1 || fits[0].Name != "mock-jsess" {
		t.Fatalf("strictFits(verify=true) = %v, %v; want [mock-jsess]", fits, err)
	}
	ix := buildStrictIndex(1, []*models.Mock{recMock}, nil, strictNoise{})
	pos, err := ix.positions(context.Background(), newStrictSieve(liveReq, strictNoise{}), 0, false)
	if err != nil || len(pos) != 1 || pos[0] != 0 {
		t.Fatalf("strictIndex.positions = %v, %v; want [0]", pos, err)
	}
	owned := buildStrictOwned([]*models.Mock{recMock}, strictNoise{})
	if got := owned.at(newStrictSieve(liveReq, strictNoise{})); len(got) != 1 || got[0] != 0 {
		t.Fatalf("strictOwned.at = %v; want [0]", got)
	}

	// Wrong secret fails strictDiffWith and strictFits(verify=true).
	wrongReq := sent("/shop;jsessionid=OTHER_SESSION_TOKEN_0000", nil, "")
	diffs = strictDiffWith(context.Background(), wrongReq, destination{host: "api.example"}, recMock, strictNoise{}, nil, nil)
	if len(diffs) != 1 || diffs[0].diff.Path != "path" {
		t.Fatalf("wrong secret: strictDiffWith = %+v, want path diff", diffs)
	}
	fits, err = strictFits(context.Background(), wrongReq, destination{host: "api.example"}, []*models.Mock{recMock}, strictNoise{}, true)
	if err != nil || len(fits) != 0 {
		t.Fatalf("wrong secret strictFits(verify=true) = %v, %v; want empty", fits, err)
	}
}

func TestQueryParamContextRedaction(t *testing.T) {
	h := newHTTP()

	// Cross-parameter context: k2 is only redacted as a Twilio secret when
	// sibling query parameter provider=twilio is present, or as Mailchimp when
	// svc=mailchimp is present.
	useTestQueryParamContextRedaction(t, func(liveQuery url.Values, name, live string) (string, bool) {
		if name != "k2" {
			return "", false
		}
		switch {
		case liveQuery.Get("provider") == "twilio" && strings.HasPrefix(live, "SK"):
			return "red_twilio:" + reverseValue(live), true
		case liveQuery.Get("svc") == "mailchimp" && strings.HasSuffix(live, "-us1"):
			return "red_mc:" + reverseValue(live), true
		default:
			return "", false
		}
	})

	var (
		twilioLive  = "SK" + "1234567890abcdef" + "1234567890abcdef"
		twilioOther = "SK" + "ffffffffffffffff" + "ffffffffffffffff"
		mcLive      = "abcdef1234567890" + "abcdef1234567890" + "-us1"
		mcOther     = "0000000000000000" + "0000000000000000" + "-us1"
	)
	twilioRed := "red_twilio:" + reverseValue(twilioLive)
	mcRed := "red_mc:" + reverseValue(mcLive)

	t.Run("QueryParamsMatch matches exact cross-param secret and rejects wrong secret or wrong context", func(t *testing.T) {
		if !h.QueryParamsMatch(
			map[string]string{"provider": "twilio", "k2": twilioRed},
			url.Values{"provider": {"twilio"}, "k2": {twilioLive}},
			nil,
			false,
		) {
			t.Fatal("expected Twilio cross-param query match in pass 1")
		}
		if !h.QueryParamsMatch(
			map[string]string{"svc": "mailchimp", "k2": mcRed},
			url.Values{"svc": {"mailchimp"}, "k2": {mcLive}},
			nil,
			false,
		) {
			t.Fatal("expected Mailchimp cross-param query match in pass 1")
		}
		if h.QueryParamsMatch(
			map[string]string{"provider": "twilio", "k2": twilioRed},
			url.Values{"provider": {"twilio"}, "k2": {twilioOther}},
			nil,
			false,
		) {
			t.Fatal("wrong Twilio secret must miss")
		}
		if h.QueryParamsMatch(
			map[string]string{"svc": "mailchimp", "k2": mcRed},
			url.Values{"svc": {"mailchimp"}, "k2": {mcOther}},
			nil,
			false,
		) {
			t.Fatal("wrong Mailchimp secret must miss")
		}
		// Missing sibling context: hook returns ok=false -> must miss.
		if h.QueryParamsMatch(
			map[string]string{"k2": twilioRed},
			url.Values{"k2": {twilioLive}},
			nil,
			false,
		) {
			t.Fatal("missing sibling context must miss (ok=false)")
		}
	})

	t.Run("strictDiffWith and queryDiffs honor cross-param context under KEPLOY_PROVEN=1", func(t *testing.T) {
		t.Setenv("KEPLOY_PROVEN", "1")
		recMock := recorded("mock-twilio", "/send?provider=twilio&k2="+url.QueryEscape(twilioRed), nil, "")
		liveReq := sent("/send?provider=twilio&k2="+url.QueryEscape(twilioLive), nil, "")
		if diffs := strictDiffWith(context.Background(), liveReq, destination{host: "api.example"}, recMock, strictNoise{}, nil, nil); len(diffs) != 0 {
			t.Fatalf("strictDiffWith exact cross-param = %+v, want 0 diffs", diffs)
		}

		wrongReq := sent("/send?provider=twilio&k2="+url.QueryEscape(twilioOther), nil, "")
		diffs := strictDiffWith(context.Background(), wrongReq, destination{host: "api.example"}, recMock, strictNoise{}, nil, nil)
		if len(diffs) != 1 || diffs[0].diff.Path != "query.k2" || diffs[0].diff.Kind != models.DiffKindValueChanged {
			t.Fatalf("strictDiffWith wrong cross-param secret = %+v, want DiffKindValueChanged on query.k2", diffs)
		}
	})

	t.Run("context hook takes precedence over plain hook and removing restores plain hook", func(t *testing.T) {
		useTestQueryParamRedaction(t, func(name, live string) (string, bool) {
			if name == "otp" {
				return "plain:" + reverseValue(live), true
			}
			return "", false
		})
		// While context hook is set (handles only k2), otp is NOT handled by it.
		if h.QueryParamsMatch(map[string]string{"otp": "plain:319284"}, url.Values{"otp": {"482913"}}, nil, false) {
			t.Fatal("context hook must take precedence over plain hook")
		}
		SetQueryParamContextRedaction(nil)
		if !h.QueryParamsMatch(map[string]string{"otp": "plain:319284"}, url.Values{"otp": {"482913"}}, nil, false) {
			t.Fatal("removing context hook must restore plain hook")
		}
	})
}

func TestURLPathAndContextQueryRedaction_ConcurrentRace(t *testing.T) {
	t.Cleanup(func() {
		SetURLPathRedaction(nil)
		SetQueryParamContextRedaction(nil)
	})
	h := newHTTP()
	k := strictKnown{}
	var wg sync.WaitGroup

	for g := range 4 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := range 200 {
				if (i+id)%2 == 0 {
					SetURLPathRedaction(func(livePath string) (string, bool) {
						if livePath == "/shop;jsessionid=LIVE" {
							return "/shop;jsessionid=RED", true
						}
						return "", false
					})
					SetQueryParamContextRedaction(func(q url.Values, name, live string) (string, bool) {
						if name == "k2" && q.Get("provider") == "twilio" {
							return "red:" + reverseValue(live), true
						}
						return "", false
					})
				} else {
					SetURLPathRedaction(nil)
					SetQueryParamContextRedaction(nil)
				}
			}
		}(g)
	}

	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 200 {
				_ = h.MatchURLPath("https://shop.example/shop;jsessionid=RED", "/shop;jsessionid=LIVE", nil, false)
				_ = k.pathDiffs("/shop;jsessionid=RED", "/shop;jsessionid=LIVE")
				_ = h.QueryParamsMatch(
					map[string]string{"provider": "twilio", "k2": "red:21KS"},
					url.Values{"provider": {"twilio"}, "k2": {"SK12"}},
					nil,
					false,
				)
				_ = k.queryDiffs(
					url.Values{"provider": {"twilio"}, "k2": {"red:21KS"}},
					url.Values{"provider": {"twilio"}, "k2": {"SK12"}},
				)
				req := &req{method: "GET", url: &url.URL{Path: "/shop;jsessionid=LIVE"}, header: http.Header{}}
				_ = newStrictSieve(req, strictNoise{})
			}
		}()
	}

	wg.Wait()
}

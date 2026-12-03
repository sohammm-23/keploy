package http

import "sync/atomic"

// URLPathRedaction is the redaction the build that recorded an HTTP mock made
// of livePath, a live request's decoded URL path (without its query string).
// redacted is the path exactly as the recorder wrote it into the recording; ok
// is false where the recorder would have left livePath alone or where its
// redaction cannot tell values apart (for example, low-entropy values).
//
// The open-source recorder redacts no URL paths and registers nothing; a
// redacted recorded path then never equals a live one (fail-closed). A build
// that redacts URL path segments or matrix parameters during recording
// registers this function with SetURLPathRedaction before any mock is matched.
// The function must be deterministic, cheap, safe for concurrent use without
// locks held by the matcher, and must not call back into the matcher.
type URLPathRedaction func(livePath string) (redacted string, ok bool)

var urlPathRedaction atomic.Pointer[URLPathRedaction]

// SetURLPathRedaction registers f as the HTTP matcher's URL path redaction
// hook, and nil removes it.
func SetURLPathRedaction(f URLPathRedaction) {
	if f == nil {
		urlPathRedaction.Store(nil)
		return
	}
	urlPathRedaction.Store(&f)
}

func loadURLPathRedaction() URLPathRedaction {
	p := urlPathRedaction.Load()
	if p == nil {
		return nil
	}
	return *p
}

// redactedLivePath returns the redacted form of livePath when a
// URLPathRedaction hook is registered and returns a distinct path with
// ok == true.
func redactedLivePath(livePath string) (string, bool) {
	hook := loadURLPathRedaction()
	if hook == nil {
		return "", false
	}
	red, ok := hook(livePath)
	if !ok || red == livePath {
		return "", false
	}
	return red, true
}

// samePathOrRedacted reports whether mockPath equals livePath directly or
// equals livePath's registered URLPathRedaction output.
func samePathOrRedacted(mockPath, livePath string) bool {
	if mockPath == livePath {
		return true
	}
	red, ok := redactedLivePath(livePath)
	return ok && red == mockPath
}

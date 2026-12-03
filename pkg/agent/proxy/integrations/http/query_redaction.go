package http

import (
	"net/url"
	"regexp"
	"slices"
	"sync/atomic"
)

// QueryParamRedaction is the redaction the build that recorded an HTTP mock
// made of live, a live request's query parameter value under name. redacted is
// the value exactly as the recorder wrote it into the recording; ok is false
// where the recorder would have left live alone or where its redaction cannot
// tell values apart (for example, short low-entropy values such as a 4-digit
// PIN).
//
// The open-source recorder redacts no query parameter values and registers
// nothing; a redacted recorded value then never equals a live one
// (fail-closed). A build that redacts query values during recording registers
// this function with SetQueryParamRedaction before any mock is matched. The
// function must be deterministic, cheap, safe for concurrent use without locks
// held by the matcher, and must not call back into the matcher.
type QueryParamRedaction func(name, live string) (redacted string, ok bool)

var queryParamRedaction atomic.Pointer[QueryParamRedaction]

// SetQueryParamRedaction registers f as the HTTP matcher's query parameter
// redaction hook, and nil removes it.
func SetQueryParamRedaction(f QueryParamRedaction) {
	if f == nil {
		queryParamRedaction.Store(nil)
		return
	}
	queryParamRedaction.Store(&f)
}

func loadQueryParamRedaction() QueryParamRedaction {
	p := queryParamRedaction.Load()
	if p == nil {
		return nil
	}
	return *p
}

// QueryParamContextRedaction is like QueryParamRedaction, additionally
// receiving liveQuery (all query parameters of the live request) so redactors
// that evaluate cross-parameter context (for example, ?provider=twilio&k2=SK...)
// can inspect sibling parameters when redacting live under name.
//
// When registered via SetQueryParamContextRedaction, it takes precedence over
// SetQueryParamRedaction. The function must not mutate liveQuery, must be
// deterministic, cheap, safe for concurrent use without locks held by the
// matcher, and must not call back into the matcher.
type QueryParamContextRedaction func(liveQuery url.Values, name, live string) (redacted string, ok bool)

var queryParamContextRedaction atomic.Pointer[QueryParamContextRedaction]

// SetQueryParamContextRedaction registers f as the HTTP matcher's
// context-aware query parameter redaction hook, and nil removes it.
func SetQueryParamContextRedaction(f QueryParamContextRedaction) {
	if f == nil {
		queryParamContextRedaction.Store(nil)
		return
	}
	queryParamContextRedaction.Store(&f)
}

func loadQueryParamContextRedaction() QueryParamContextRedaction {
	p := queryParamContextRedaction.Load()
	if p == nil {
		return nil
	}
	return *p
}

// queryRedactor binds the active process-wide query redaction hook to a live
// request's query values without heap allocations. When a context-aware hook
// is registered, it takes precedence over the plain single-parameter hook.
type queryRedactor struct {
	liveQuery url.Values
	ctx       QueryParamContextRedaction
	plain     QueryParamRedaction
}

func loadQueryRedactor(liveQuery url.Values) queryRedactor {
	return queryRedactor{
		liveQuery: liveQuery,
		ctx:       loadQueryParamContextRedaction(),
		plain:     loadQueryParamRedaction(),
	}
}

func (r queryRedactor) active() bool {
	return r.ctx != nil || r.plain != nil
}

func (r queryRedactor) redact(name, live string) (string, bool) {
	if r.ctx != nil {
		return r.ctx(r.liveQuery, name, live)
	}
	if r.plain != nil {
		return r.plain(name, live)
	}
	return "", false
}

// queryMembersMatchWithRedaction reports whether liveVals can be matched
// one-to-one with recVals (order-independently) such that each live value lv
// matches its assigned recorded value rv either after url noise masking
// (maskURLNoise(rv, noiseRes) == maskURLNoise(lv, noiseRes)) or via redactor
// (red, ok := redactor.redact(name, lv); ok && red == rv). Each recorded slot
// is used at most once (exact bipartite matching).
func queryMembersMatchWithRedaction(name string, recVals, liveVals []string, noiseRes []*regexp.Regexp, redactor queryRedactor) bool {
	if !redactor.active() || len(recVals) != len(liveVals) {
		return false
	}
	if len(recVals) == 0 {
		return true
	}
	// Single-value fast path (no allocations).
	if len(recVals) == 1 {
		if maskURLNoise(recVals[0], noiseRes) == maskURLNoise(liveVals[0], noiseRes) {
			return true
		}
		red, ok := redactor.redact(name, liveVals[0])
		return ok && red == recVals[0]
	}

	// Group identical recorded values so duplicates share capacity cleanly.
	type recGroup struct {
		cap      int
		assigned []int
	}
	var groups []recGroup
	byRaw := make(map[string]int, len(recVals))
	var byMasked map[string][]int
	if len(noiseRes) > 0 {
		byMasked = make(map[string][]int, len(recVals))
	}
	for _, rv := range recVals {
		if gid, exists := byRaw[rv]; exists {
			groups[gid].cap++
			continue
		}
		gid := len(groups)
		groups = append(groups, recGroup{cap: 1})
		byRaw[rv] = gid
		if byMasked != nil {
			m := maskURLNoise(rv, noiseRes)
			byMasked[m] = append(byMasked[m], gid)
		}
	}

	// Build candidate recorded groups for each live value.
	cands := make([][]int, len(liveVals))
	for j, lv := range liveVals {
		var list []int
		if byMasked != nil {
			list = append(list, byMasked[maskURLNoise(lv, noiseRes)]...)
		} else if gid, ok := byRaw[lv]; ok {
			list = append(list, gid)
		}
		if red, ok := redactor.redact(name, lv); ok {
			if gid, exists := byRaw[red]; exists && !slices.Contains(list, gid) {
				list = append(list, gid)
			}
		}
		if len(list) == 0 {
			return false
		}
		cands[j] = list
	}

	// Exact bipartite matching via Kuhn's augmenting-path DFS over recorded groups.
	visited := make([]int, len(groups))
	stamp := 0
	var augment func(j int) bool
	augment = func(j int) bool {
		for _, gid := range cands[j] {
			if visited[gid] == stamp {
				continue
			}
			visited[gid] = stamp
			if len(groups[gid].assigned) < groups[gid].cap {
				groups[gid].assigned = append(groups[gid].assigned, j)
				return true
			}
			for slot, other := range groups[gid].assigned {
				if augment(other) {
					groups[gid].assigned[slot] = j
					return true
				}
			}
		}
		return false
	}

	for j := range liveVals {
		stamp++
		if !augment(j) {
			return false
		}
	}
	return true
}

package briefing

import (
	"cmp"
	"fmt"
	"slices"
	"time"

	"github.com/Morditux/llm-memory/internal/store"
)

// Budget uses the tightest explicit constraint. Without an explicit limit,
// a client may reserve five percent of its model window for the briefing.
func Budget(chars, tokens, window int) (int, error) {
	if tokens != 0 && (tokens < 100 || tokens > 25000) {
		return 0, fmt.Errorf("max_tokens must be between 100 and 25000")
	}
	if window != 0 && window < 2000 {
		return 0, fmt.Errorf("context_window must be at least 2000 tokens")
	}
	if tokens > 0 && (chars <= 0 || tokens*4 < chars) {
		chars = tokens * 4
	}
	if chars <= 0 && window > 0 {
		chars = min(window/20*4, 100000)
	}
	return chars, nil
}

// Preserve chronological order on ties. Focus rank comes from the configured
// searcher, including semantic matches when available.
func rank(ms []store.Memory, focused []store.Memory, reads map[int64]int, now time.Time) {
	scores := make(map[int64]int, len(ms))
	for _, m := range ms {
		days := max(0, int(now.Sub(m.UpdatedAt).Hours()/24))
		scores[m.ID] = 20*m.Importance + max(0, 30-days) + 5*min(6, reads[m.ID])
	}
	for i, m := range focused {
		scores[m.ID] += 5 * (maxRecent - i)
	}
	slices.SortStableFunc(ms, func(a, b store.Memory) int { return cmp.Compare(scores[b.ID], scores[a.ID]) })
}

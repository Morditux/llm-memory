// Package hygiene analyses stored memories for maintenance issues: probable
// duplicates, stale handoffs and tasks, broken dependencies, and briefing
// budget pressure. All checks are local, deterministic and read-only.
package hygiene

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Morditux/llm-memory/internal/briefing"
	"github.com/Morditux/llm-memory/internal/semantic"
	"github.com/Morditux/llm-memory/internal/store"
)

// Default analysis thresholds.
const (
	DefaultStaleDays        = 14
	DefaultMinSimilarity    = 0.82
	DefaultMinLexical       = 0.65
	DefaultMaxDuplicates    = 25
	HighBudgetPercent       = 85
	MaxRecommendedEssential = 5
	minSharedLexicalWords   = 3
	heavyMemoryRunes        = 600
	heavyEssentialRunes     = 300
	maxHeavyMemories        = 3
	snippetMaxRunes         = 120
	dateLayout              = "2006-01-02"
)

// Options configures Analyze.
type Options struct {
	Namespace     string    // empty = all namespaces
	StaleDays     int       // 0 = DefaultStaleDays; <0 disables age checks
	MinSimilarity float64   // 0 = DefaultMinSimilarity (semantic cosine threshold in (0, 1])
	MinLexical    float64   // 0 = DefaultMinLexical (lexical Dice threshold in (0, 1])
	MaxChars      int       // briefing budget to evaluate (0 = briefing.DefaultMaxChars)
	EmbedModel    string    // optional embedding model; empty auto-selects the best stored model
	MaxDuplicates int       // 0 = DefaultMaxDuplicates
	Now           time.Time // optional reference clock; zero = time.Now().UTC()
}

// MemoryRef is a compact reference to a memory in a hygiene finding.
type MemoryRef struct {
	ID         int64      `json:"id"`
	Namespace  string     `json:"namespace"`
	Kind       store.Kind `json:"kind"`
	Title      string     `json:"title,omitempty"`
	Snippet    string     `json:"snippet,omitempty"`
	Importance int        `json:"importance"`
	UpdatedAt  time.Time  `json:"updated_at"`
	Chars      int        `json:"chars,omitempty"`
}

// DuplicatePair is a pair of active memories in the same namespace that look redundant.
type DuplicatePair struct {
	Namespace  string    `json:"namespace"`
	A          MemoryRef `json:"a"`
	B          MemoryRef `json:"b"`
	Similarity float64   `json:"similarity"`
	Method     string    `json:"method"` // "semantic", "lexical", or "both"
}

// StaleHandoff is an active handoff that appears outdated.
type StaleHandoff struct {
	Namespace     string    `json:"namespace"`
	Memory        MemoryRef `json:"memory"`
	AgeDays       int       `json:"age_days"`
	NewerMemories int       `json:"newer_memories"`
	Reasons       []string  `json:"reasons"`
}

// StaleTask is an active task_state unchanged for at least StaleDays.
type StaleTask struct {
	Namespace string    `json:"namespace"`
	Memory    MemoryRef `json:"memory"`
	AgeDays   int       `json:"age_days"`
}

// BudgetReport summarises how much of get_context's character budget a namespace uses.
type BudgetReport struct {
	Namespace      string      `json:"namespace"`
	UsedChars      int         `json:"used_chars"`
	MaxChars       int         `json:"max_chars"`
	UsagePercent   int         `json:"usage_percent"`
	OmittedCount   int         `json:"omitted_count"`
	EssentialCount int         `json:"essential_count"`
	EssentialChars int         `json:"essential_chars"`
	HighPressure   bool        `json:"high_pressure"`
	HeavyMemories  []MemoryRef `json:"heavy_memories,omitempty"`
}

// Report is the result of Analyze.
type Report struct {
	GeneratedAt         time.Time                `json:"generated_at"`
	Namespace           string                   `json:"namespace,omitempty"`
	ActiveCount         int                      `json:"active_count"`
	IssueCount          int                      `json:"issue_count"`
	SemanticModel       string                   `json:"semantic_model,omitempty"`
	UnindexedCount      int                      `json:"unindexed_count,omitempty"`
	Duplicates          []DuplicatePair          `json:"duplicates"`
	DuplicatesTruncated int                      `json:"duplicates_truncated,omitempty"`
	StaleHandoffs       []StaleHandoff           `json:"stale_handoffs"`
	StaleTasks          []StaleTask              `json:"stale_tasks"`
	BrokenDependencies  []store.BrokenDependency `json:"broken_dependencies"`
	Budget              []BudgetReport           `json:"budget"`
}

// Analyze inspects st according to opts and returns a deterministic hygiene report.
func Analyze(ctx context.Context, st *store.Store, opts Options) (Report, error) {
	now := opts.Now.UTC()
	if now.IsZero() {
		now = time.Now().UTC()
	}
	staleDays := opts.StaleDays
	if staleDays == 0 {
		staleDays = DefaultStaleDays
	}
	minSim := opts.MinSimilarity
	if minSim == 0 {
		minSim = DefaultMinSimilarity
	}
	if minSim < 0 || minSim > 1 {
		return Report{}, &store.ValidationError{Field: "min_similarity", Msg: "must be between 0 and 1"}
	}
	minLex := opts.MinLexical
	if minLex == 0 {
		minLex = DefaultMinLexical
	}
	if minLex < 0 || minLex > 1 {
		return Report{}, &store.ValidationError{Field: "min_lexical", Msg: "must be between 0 and 1"}
	}
	maxDup := opts.MaxDuplicates
	if maxDup <= 0 {
		maxDup = DefaultMaxDuplicates
	}
	maxChars := opts.MaxChars
	if maxChars <= 0 {
		maxChars = briefing.DefaultMaxChars
	}

	targetNS := ""
	if strings.TrimSpace(opts.Namespace) != "" {
		var err error
		if targetNS, err = st.RequireNamespace(ctx, opts.Namespace); err != nil {
			return Report{}, err
		}
	}

	active, err := st.List(ctx, store.ListFilter{Namespace: targetNS})
	if err != nil {
		return Report{}, err
	}

	// Group active memories by namespace.
	byNS := map[string][]store.Memory{}
	for _, m := range active {
		byNS[m.Namespace] = append(byNS[m.Namespace], m)
	}
	var namespaces []string
	if targetNS != "" {
		namespaces = []string{targetNS}
	} else {
		allNS, err := st.ListNamespaces(ctx)
		if err != nil {
			return Report{}, err
		}
		for _, n := range allNS {
			if len(byNS[n.Name]) > 0 {
				namespaces = append(namespaces, n.Name)
			}
		}
		sort.Strings(namespaces)
	}

	// Load stored embeddings (pure SQLite read, no network calls).
	embedModel := strings.TrimSpace(opts.EmbedModel)
	if embedModel == "" {
		if stats, err := st.Stats(ctx); err == nil {
			embedModel = pickStoredModel(stats.Embeddings)
		}
	}
	vecByID := map[int64][]float32{}
	unindexed := 0
	if embedModel != "" {
		vecs, err := st.Vectors(ctx, embedModel, store.VectorFilter{Namespace: targetNS})
		if err != nil {
			return Report{}, err
		}
		for _, v := range vecs {
			vecByID[v.ID] = v.Values
		}
		for _, m := range active {
			if _, ok := vecByID[m.ID]; !ok {
				unindexed++
			}
		}
	}

	// 1. Probable duplicates per namespace.
	best := duplicateResults{limit: maxDup, pairs: []DuplicatePair{}}
	for _, ns := range namespaces {
		if err := findDuplicates(ctx, ns, byNS[ns], vecByID, minSim, minLex, &best); err != nil {
			return Report{}, err
		}
	}
	best.trim()
	allDups := best.pairs
	dupTruncated := best.total - len(allDups)

	// 2. Stale handoffs and stale ongoing tasks.
	staleHandoffs := []StaleHandoff{}
	staleTasks := []StaleTask{}
	for _, ns := range namespaces {
		ms := byNS[ns]
		for _, m := range ms {
			switch m.Kind {
			case store.KindHandoff:
				newer := countNewerNonHandoff(ms, m)
				age := ageDays(now, m.UpdatedAt)
				var reasons []string
				if newer > 0 {
					reasons = append(reasons, fmt.Sprintf("%s written since handoff", plural(newer, "newer active memory", "newer active memories")))
				}
				if staleDays > 0 && age >= staleDays {
					reasons = append(reasons, fmt.Sprintf("unchanged for %d days (threshold %d)", age, staleDays))
				}
				if len(reasons) > 0 {
					staleHandoffs = append(staleHandoffs, StaleHandoff{
						Namespace:     ns,
						Memory:        refOf(m),
						AgeDays:       age,
						NewerMemories: newer,
						Reasons:       reasons,
					})
				}
			case store.KindTaskState:
				age := ageDays(now, m.UpdatedAt)
				if staleDays > 0 && age >= staleDays {
					staleTasks = append(staleTasks, StaleTask{
						Namespace: ns,
						Memory:    refOf(m),
						AgeDays:   age,
					})
				}
			}
		}
	}
	sort.Slice(staleTasks, func(i, j int) bool {
		if !staleTasks[i].Memory.UpdatedAt.Equal(staleTasks[j].Memory.UpdatedAt) {
			return staleTasks[i].Memory.UpdatedAt.Before(staleTasks[j].Memory.UpdatedAt)
		}
		return staleTasks[i].Memory.ID < staleTasks[j].Memory.ID
	})

	// 3. Broken depends_on links.
	brokenDeps, err := st.BrokenDependencies(ctx, targetNS)
	if err != nil {
		return Report{}, err
	}

	// 4. Briefing budget pressure.
	budgets := []BudgetReport{}
	budgetIssues := 0
	for _, ns := range namespaces {
		br, err := evaluateBudget(ctx, st, ns, byNS[ns], maxChars)
		if err != nil {
			return Report{}, err
		}
		if br.HighPressure {
			budgetIssues++
		}
		if targetNS != "" || br.HighPressure {
			budgets = append(budgets, br)
		}
	}

	return Report{
		GeneratedAt:         now,
		Namespace:           targetNS,
		ActiveCount:         len(active),
		IssueCount:          len(allDups) + dupTruncated + len(staleHandoffs) + len(staleTasks) + len(brokenDeps) + budgetIssues,
		SemanticModel:       embedModel,
		UnindexedCount:      unindexed,
		Duplicates:          allDups,
		DuplicatesTruncated: dupTruncated,
		StaleHandoffs:       staleHandoffs,
		StaleTasks:          staleTasks,
		BrokenDependencies:  brokenDeps,
		Budget:              budgets,
	}, nil
}

func pickStoredModel(models []store.ModelCount) string {
	best := ""
	bestCount := 0
	for _, m := range models {
		if m.Count > bestCount || (m.Count == bestCount && m.Count > 0 && (best == "" || m.Model < best)) {
			best = m.Model
			bestCount = m.Count
		}
	}
	return best
}

// Keep only the best pairs plus a bounded batch for amortized sorting.
// Count all matches even when the report truncates them.
type duplicateResults struct {
	limit, total int
	pairs        []DuplicatePair
}

func (d *duplicateResults) trim() {
	sort.Slice(d.pairs, func(i, j int) bool {
		a, b := d.pairs[i], d.pairs[j]
		if a.Similarity != b.Similarity {
			return a.Similarity > b.Similarity
		}
		if a.Namespace != b.Namespace {
			return a.Namespace < b.Namespace
		}
		if a.A.ID != b.A.ID {
			return a.A.ID < b.A.ID
		}
		return a.B.ID < b.B.ID
	})
	d.pairs = d.pairs[:min(d.limit, len(d.pairs))]
}

// For Dice >= t, each set of n words must share at least t*n/(2-t)
// words with its partner. Under a common word order the first shared
// word must occur in both prefixes. Order rare words first so common
// boilerplate rarely produces candidates. Verify every candidate exactly.
func prefix(words map[string]bool, freq map[string]int, t float64) []string {
	if len(words) < 2 {
		return nil
	}
	keys := make([]string, 0, len(words))
	for w := range words {
		keys = append(keys, w)
	}
	sort.Slice(keys, func(i, j int) bool {
		a, b := keys[i], keys[j]
		if freq[a] != freq[b] {
			return freq[a] < freq[b]
		}
		return a < b
	})
	// Compare in the same precision as diceSimilarity at the boundary.
	required := min(minSharedLexicalWords, len(keys))
	for required < len(keys) && float64(2*required)/float64(len(keys)+required) < t {
		required++
	}
	return keys[:len(keys)-required+1]
}

func findDuplicates(ctx context.Context, ns string, ms []store.Memory, vecByID map[int64][]float32, minSim, minLex float64, out *duplicateResults) error {
	words := make([]map[string]bool, len(ms))
	freq := map[string]int{}
	for i, m := range ms {
		if err := ctx.Err(); err != nil {
			return err
		}
		if m.Kind == store.KindHandoff {
			continue
		}
		words[i] = store.SignificantWords(m.Title + " " + m.Content)
		for w := range words[i] {
			freq[w]++
		}
	}
	postings := map[string][]int{}
	vectors := map[int][]int{}
	seen := make([]int, len(ms))
	var candidates []int
	for i, m := range ms {
		if err := ctx.Err(); err != nil {
			return err
		}
		if m.Kind == store.KindHandoff {
			continue
		}
		candidates = candidates[:0]
		va := vecByID[m.ID]
		// Semantic matches need not share words. Include every prior vector
		// with the same dimension, even for empty lexical signatures.
		if len(va) > 0 {
			candidates = append(candidates, vectors[len(va)]...)
			vectors[len(va)] = append(vectors[len(va)], i)
		}
		for _, w := range prefix(words[i], freq, minLex) {
			for _, j := range postings[w] {
				if seen[j] == i {
					continue
				}
				seen[j] = i
				if len(va) == 0 || len(vecByID[ms[j].ID]) != len(va) {
					candidates = append(candidates, j)
				}
			}
			postings[w] = append(postings[w], i)
		}
		for _, j := range candidates {
			vb := vecByID[ms[j].ID]
			var sem float64
			if len(va) > 0 && len(vb) == len(va) {
				sem = semantic.Cosine(va, vb)
			}
			var lex float64
			if seen[j] == i {
				lex = diceSimilarity(words[i], words[j])
			}
			if sem < minSim && lex < minLex {
				continue
			}
			method := "lexical"
			score := lex
			if sem >= minSim {
				method = "semantic"
				score = sem
				if lex >= minLex {
					method = "both"
					score = max(sem, lex)
				}
			}
			a, b := m, ms[j]
			if a.ID > b.ID {
				a, b = b, a
			}
			out.total++
			out.pairs = append(out.pairs, DuplicatePair{Namespace: ns, A: refOf(a), B: refOf(b), Similarity: math.Round(score*1000) / 1000, Method: method})
			if len(out.pairs)-out.limit >= out.limit {
				out.trim()
			}
		}
	}
	return nil
}

// diceSimilarity returns 2*|a∩b|/(|a|+|b|) when the overlap is substantive
// (at least minSharedLexicalWords shared words, or an exact match on 2-word sets).
func diceSimilarity(a, b map[string]bool) float64 {
	if len(a) < 2 || len(b) < 2 {
		return 0
	}
	small, large := a, b
	if len(b) < len(a) {
		small, large = b, a
	}
	shared := 0
	for w := range small {
		if large[w] {
			shared++
		}
	}
	if shared < minSharedLexicalWords && (shared != 2 || len(a) != 2 || len(b) != 2) {
		return 0
	}
	return float64(2*shared) / float64(len(a)+len(b))
}

func countNewerNonHandoff(ms []store.Memory, handoff store.Memory) int {
	n := 0
	for _, m := range ms {
		if m.Kind == store.KindHandoff || m.ID == handoff.ID {
			continue
		}
		if m.UpdatedAt.Sub(handoff.UpdatedAt) >= briefing.StaleHandoffGrace {
			n++
		}
	}
	return n
}

func ageDays(now, t time.Time) int {
	d := now.Sub(t)
	if d <= 0 {
		return 0
	}
	return int(d / (24 * time.Hour))
}

func evaluateBudget(ctx context.Context, st *store.Store, ns string, ms []store.Memory, maxChars int) (BudgetReport, error) {
	res, err := briefing.BuildDetailed(ctx, st, briefing.Options{Namespace: ns, MaxChars: maxChars})
	if err != nil {
		return BudgetReport{}, err
	}
	essCount := 0
	essChars := 0
	var heavy []MemoryRef
	for _, m := range ms {
		chars := utf8.RuneCountInString(m.Title) + utf8.RuneCountInString(m.Content)
		if m.Importance == 3 && m.Kind != store.KindHandoff {
			essCount++
			essChars += chars
		}
		if (m.Importance == 3 && chars >= heavyEssentialRunes) || chars >= heavyMemoryRunes {
			r := refOf(m)
			r.Chars = chars
			heavy = append(heavy, r)
		}
	}
	pct := 0
	if res.MaxChars > 0 {
		pct = int(math.Round(float64(res.UsedChars) * 100 / float64(res.MaxChars)))
	}
	high := res.OmittedCount > 0 || pct >= HighBudgetPercent || essCount > MaxRecommendedEssential
	if !high {
		heavy = nil
	} else {
		sort.Slice(heavy, func(i, j int) bool {
			if heavy[i].Chars != heavy[j].Chars {
				return heavy[i].Chars > heavy[j].Chars
			}
			return heavy[i].ID < heavy[j].ID
		})
		if len(heavy) > maxHeavyMemories {
			heavy = heavy[:maxHeavyMemories]
		}
	}
	return BudgetReport{
		Namespace:      ns,
		UsedChars:      res.UsedChars,
		MaxChars:       res.MaxChars,
		UsagePercent:   pct,
		OmittedCount:   res.OmittedCount,
		EssentialCount: essCount,
		EssentialChars: essChars,
		HighPressure:   high,
		HeavyMemories:  heavy,
	}, nil
}

func refOf(m store.Memory) MemoryRef {
	return MemoryRef{
		ID:         m.ID,
		Namespace:  m.Namespace,
		Kind:       m.Kind,
		Title:      m.Title,
		Snippet:    snippet(m.Content, snippetMaxRunes),
		Importance: m.Importance,
		UpdatedAt:  m.UpdatedAt,
		Chars:      utf8.RuneCountInString(m.Title) + utf8.RuneCountInString(m.Content),
	}
}

func snippet(s string, maxRunes int) string {
	s = strings.Join(strings.Fields(s), " ")
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return strings.TrimRight(string(r[:maxRunes-1]), " ") + "…"
}

func labelOf(r MemoryRef) string {
	if r.Title != "" {
		return fmt.Sprintf("#%d [%s] **%s**", r.ID, r.Kind, r.Title)
	}
	return fmt.Sprintf("#%d [%s] %s", r.ID, r.Kind, r.Snippet)
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// FormatMarkdown renders r as a readable Markdown report suitable for both
// terminal output and LLM consolidation prompts.
func FormatMarkdown(r Report) string {
	var b strings.Builder
	scope := "all namespaces"
	if r.Namespace != "" {
		scope = fmt.Sprintf("namespace %q", r.Namespace)
	}
	fmt.Fprintf(&b, "# Memory hygiene review — %s\n\n", scope)
	fmt.Fprintf(&b, "%s analysed · %s",
		plural(r.ActiveCount, "active memory", "active memories"),
		plural(r.IssueCount, "issue", "issues"))
	if r.SemanticModel != "" {
		fmt.Fprintf(&b, " · semantic: %s", r.SemanticModel)
		if r.UnindexedCount > 0 {
			fmt.Fprintf(&b, " (%d unindexed, run `llm-memory reindex`)", r.UnindexedCount)
		}
	} else {
		b.WriteString(" · lexical only (no stored embeddings)")
	}
	b.WriteString("\n")

	if r.IssueCount == 0 {
		b.WriteString("\nNo hygiene issues found.\n")
	}

	if len(r.Duplicates) > 0 {
		b.WriteString("\n## Probable duplicates\n")
		for _, d := range r.Duplicates {
			nsPrefix := ""
			if r.Namespace == "" {
				nsPrefix = "(" + d.Namespace + ") "
			}
			fmt.Fprintf(&b, "- %s%.0f%% (%s): %s ↔ %s\n",
				nsPrefix, d.Similarity*100, d.Method, labelOf(d.A), labelOf(d.B))
		}
		if r.DuplicatesTruncated > 0 {
			fmt.Fprintf(&b, "- … and %s omitted.\n", plural(r.DuplicatesTruncated, "more pair", "more pairs"))
		}
	}

	if len(r.StaleHandoffs) > 0 {
		b.WriteString("\n## Stale handoffs\n")
		for _, h := range r.StaleHandoffs {
			nsPrefix := ""
			if r.Namespace == "" {
				nsPrefix = "(" + h.Namespace + ") "
			}
			fmt.Fprintf(&b, "- %s#%d (updated %s): %s\n",
				nsPrefix, h.Memory.ID, h.Memory.UpdatedAt.UTC().Format(dateLayout), strings.Join(h.Reasons, "; "))
		}
	}

	if len(r.StaleTasks) > 0 {
		b.WriteString("\n## Stale ongoing tasks\n")
		for _, t := range r.StaleTasks {
			nsPrefix := ""
			if r.Namespace == "" {
				nsPrefix = "(" + t.Namespace + ") "
			}
			fmt.Fprintf(&b, "- %s%s — unchanged for %d days (updated %s)\n",
				nsPrefix, labelOf(t.Memory), t.AgeDays, t.Memory.UpdatedAt.UTC().Format(dateLayout))
		}
	}

	if len(r.BrokenDependencies) > 0 {
		b.WriteString("\n## Broken dependencies\n")
		for _, d := range r.BrokenDependencies {
			state := "archived"
			if !d.TargetArchived && d.TargetExpired {
				state = "expired"
			}
			srcTitle := ""
			if d.SourceTitle != "" {
				srcTitle = fmt.Sprintf(" **%s**", d.SourceTitle)
			}
			dstTitle := ""
			if d.TargetTitle != "" {
				dstTitle = fmt.Sprintf(" **%s**", d.TargetTitle)
			}
			repl := ""
			if len(d.ReplacedByIDs) > 0 {
				parts := make([]string, len(d.ReplacedByIDs))
				for i, id := range d.ReplacedByIDs {
					parts[i] = fmt.Sprintf("#%d", id)
				}
				repl = fmt.Sprintf(" (superseded by %s)", strings.Join(parts, ", "))
			}
			nsPrefix := ""
			if r.Namespace == "" {
				nsPrefix = "(" + d.SourceNamespace + ") "
			}
			fmt.Fprintf(&b, "- %s#%d [%s]%s depends_on %s #%d [%s]%s%s\n",
				nsPrefix, d.SourceID, d.SourceKind, srcTitle, state, d.TargetID, d.TargetKind, dstTitle, repl)
		}
	}

	if len(r.Budget) > 0 {
		b.WriteString("\n## Briefing budget\n")
		for _, br := range r.Budget {
			status := "ok"
			if br.HighPressure {
				status = "high pressure"
			}
			fmt.Fprintf(&b, "- %s: %d / %d chars (%d%%, %s)", br.Namespace, br.UsedChars, br.MaxChars, br.UsagePercent, status)
			if br.OmittedCount > 0 {
				fmt.Fprintf(&b, " · %s omitted", plural(br.OmittedCount, "memory", "memories"))
			}
			if br.EssentialCount > 0 {
				fmt.Fprintf(&b, " · %d essential (%d chars)", br.EssentialCount, br.EssentialChars)
			}
			b.WriteString("\n")
			for _, hm := range br.HeavyMemories {
				fmt.Fprintf(&b, "  - heavy: %s (%d chars, importance %d)\n", labelOf(hm), hm.Chars, hm.Importance)
			}
		}
	}

	return b.String()
}

// Package briefing composes the Markdown text returned by get_context: what
// a new LLM session needs to pick up the work where the previous one left it.
package briefing

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Morditux/llm-memory/internal/gitrepo"
	"github.com/Morditux/llm-memory/internal/store"
)

// Budget bounds (in characters) and staleness thresholds.
const (
	DefaultMaxChars      = 6000
	MinMaxChars          = 400       // smaller budgets are raised to this value
	StaleHandoffGrace    = time.Hour // newer memories written at least this long after a handoff mark it outdated
	maxLineRunes         = 240       // a single list item is cut beyond this length
	maxDecisionLineRunes = 1000      // decisions and importance-3 items keep full claim, caveat and source ID
	maxRecent            = 10        // decisions and facts shown at most
	dateLayout           = "2006-01-02 15:04 UTC"
)

// Searcher runs a recall query (implemented by *store.Store and *semantic.Engine).
type Searcher interface {
	Search(ctx context.Context, q store.SearchQuery) ([]store.SearchResult, error)
}

// Options configures Build.
type Options struct {
	Project       gitrepo.Project
	Namespace     string // default "global"
	MaxChars      int    // default 6000, minimum 400
	MaxTokens     int
	ContextWindow int
	Reads         map[int64]int
	Focus         string   // optional topic/query to prioritize relevant memories
	Searcher      Searcher // optional search backend for Focus; defaults to st
}

// Result holds the rendered briefing together with budget and staleness diagnostics.
type Result struct {
	Text            string
	EstimatedTokens int
	UsedChars       int
	MaxChars        int
	OmittedCount    int
	HandoffID       int64
	HandoffStale    bool
	NewerMemories   int
}

// Build loads the namespace and renders its briefing. If a valid namespace does
// not exist yet, it still renders an empty briefing (plus global memories and
// existing namespaces) without creating the namespace in the store.
func Build(ctx context.Context, st *store.Store, opt Options) (string, error) {
	res, err := BuildDetailed(ctx, st, opt)
	if err != nil {
		return "", err
	}
	return res.Text, nil
}

// BuildDetailed loads the namespace, renders its briefing and returns budget
// and staleness diagnostics.
func BuildDetailed(ctx context.Context, st *store.Store, opt Options) (Result, error) {
	budget, err := Budget(opt.MaxChars, opt.MaxTokens, opt.ContextWindow)
	if err != nil {
		return Result{}, err
	}
	nsName := opt.Namespace
	if strings.TrimSpace(nsName) == "" {
		nsName = store.DefaultNamespace
	}
	ns, err := store.NormalizeNamespace(nsName)
	if err != nil {
		return Result{}, err
	}
	d := data{namespace: ns, focus: strings.TrimSpace(opt.Focus)}
	_, reqErr := st.RequireNamespace(ctx, ns)
	var nf *store.NamespaceNotFoundError
	switch {
	case reqErr == nil:
		if d.active, err = st.List(ctx, store.ListFilter{Namespace: ns}); err != nil {
			return Result{}, err
		}
		last, err := st.List(ctx, store.ListFilter{Namespace: ns, Archived: store.IncludeArchived, Limit: 1})
		if err != nil {
			return Result{}, err
		}
		if len(last) > 0 {
			d.last = &last[0]
		}
		if d.focus != "" {
			searcher := opt.Searcher
			if searcher == nil {
				searcher = st
			}
			res, serr := searcher.Search(ctx, store.SearchQuery{Query: d.focus, Namespace: ns, Limit: maxRecent})
			if serr == nil {
				for _, r := range res {
					d.relevant = append(d.relevant, r.Memory)
				}
			}
		}
	case errors.As(reqErr, &nf):
		// Namespace has no memories yet: render an empty briefing without creating it.
	default:
		return Result{}, reqErr
	}
	if ns != store.DefaultNamespace {
		if d.global, err = st.List(ctx, store.ListFilter{Namespace: store.DefaultNamespace}); err != nil {
			return Result{}, err
		}
	}
	all, err := st.ListNamespaces(ctx)
	if err != nil {
		return Result{}, err
	}
	for _, n := range all {
		if n.Name != ns {
			d.others = append(d.others, n)
		}
	}
	for _, m := range d.active {
		if m.Kind == store.KindHandoff {
			d.gitStatus, d.gitChanged = opt.Project.Difference(ctx, ns, m.Tags)
			break
		}
	}
	now := time.Now()
	rank(d.active, d.relevant, opt.Reads, now)
	rank(d.global, nil, opt.Reads, now)
	rank(d.relevant, d.relevant, opt.Reads, now)
	return render(d, budget), nil
}

// data is everything render needs; render itself does no I/O.
type data struct {
	gitStatus  string
	gitChanged bool
	namespace  string
	focus      string
	active     []store.Memory // active memories of the namespace, most recent first
	global     []store.Memory // active memories of "global" (empty when namespace is global)
	relevant   []store.Memory // active memories matching focus
	last       *store.Memory  // most recently written memory of the namespace, archived included
	others     []store.Namespace
}

func render(d data, maxChars int) Result {
	switch {
	case maxChars <= 0:
		maxChars = DefaultMaxChars
	case maxChars < MinMaxChars:
		maxChars = MinMaxChars
	}
	w := &writer{max: maxChars}
	isGlobal := d.namespace == store.DefaultNamespace
	res := Result{MaxChars: maxChars}

	// 1. Header (always written).
	w.force(fmt.Sprintf("# Shared memory — namespace \"%s\"\n\n", d.namespace))
	status := plural(len(d.active), "active memory", "active memories")
	if d.last != nil {
		status += fmt.Sprintf(" · last activity %s (%s)", date(d.last.UpdatedAt), d.last.UpdatedBy)
	}
	w.add(status + "\n")
	w.add("Use the ids (#42) with get_memory, update_memory and forget.\n")

	if len(d.active) == 0 && len(d.global) == 0 {
		if !w.add(welcome) {
			w.add("\nNo memory stored yet. Use remember to create one.\n")
		}
		w.footer(d.others)
		res.Text = w.String()
		res.UsedChars = w.used
		res.EstimatedTokens = (w.used + 3) / 4
		return res
	}
	if len(d.active) == 0 {
		w.add("\nNo active memory in this namespace yet: use remember to create one.\n")
	}

	shown := map[int64]bool{} // already placed in an earlier section

	// 2. Keep space for other sections when a long handoff would crowd them out.
	var handoff *store.Memory
	for _, m := range d.active {
		if m.Kind == store.KindHandoff {
			shown[m.ID] = true
			newer := countNewerMemories(d.active, m)
			res.HandoffID = m.ID
			res.NewerMemories = newer
			res.HandoffStale = newer > 0 || d.gitChanged
			if d.gitStatus != "" {
				w.add(d.gitStatus + "\n")
			}
			handoff = &m
			break
		}
	}

	type section struct {
		title string
		lines []string
		extra int
		kind  string
	}
	var sections []section
	queue := func(title string, lines []string, extra int, kind string) {
		if len(lines) > 0 {
			sections = append(sections, section{title, lines, extra, kind})
		}
	}
	// 3. Importance 3, all kinds (namespace, then global).
	var imp []string
	for _, src := range []struct {
		ms     []store.Memory
		marker string
	}{{d.active, ""}, {d.global, " (global)"}} {
		for _, m := range src.ms {
			if m.Importance == 3 && m.Kind != store.KindHandoff && !shown[m.ID] {
				shown[m.ID] = true
				imp = append(imp, item(m, fmt.Sprintf("[%s]%s ", m.Kind, src.marker), false))
			}
		}
	}
	queue("Essential (importance 3)", imp, 0, "")

	// 3b. Contextualized focus results, if requested.
	if d.focus != "" && len(d.relevant) > 0 {
		var rel []string
		for _, m := range d.relevant {
			if !shown[m.ID] {
				shown[m.ID] = true
				rel = append(rel, item(m, fmt.Sprintf("[%s] ", m.Kind), false))
			}
		}
		queue(fmt.Sprintf("Relevant to %q", d.focus), rel, 0, "")
	}

	// 4. Active task states.
	tasks, _ := pick(d.active, store.KindTaskState, shown, -1, false)
	queue("Ongoing tasks", tasks, 0, "task_state")

	// 5. Preferences: namespace, then global.
	prefs, _ := pick(d.active, store.KindPreference, shown, -1, false)
	if isGlobal {
		queue("Preferences", prefs, 0, "preference")
	} else {
		queue("Project preferences", prefs, 0, "preference")
		gprefs, _ := pick(d.global, store.KindPreference, shown, -1, false)
		queue("Global preferences", gprefs, 0, "preference")
	}

	// 6. Ten highest-ranked decisions.
	decisions, more := pick(d.active, store.KindDecision, shown, maxRecent, false)
	queue("Recent decisions", decisions, more, "decision")

	// 7. Ten highest-ranked facts (title only when there is one).
	facts, more := pick(d.active, store.KindFact, shown, maxRecent, true)
	queue("Recent facts", facts, more, "fact")

	// Use the entire spare budget for the handoff if everything else fits.
	// Otherwise leave at least 60% of the space after the header to the lists.
	if handoff != nil {
		need := 0
		for _, sec := range sections {
			need += utf8.RuneCountInString("\n## " + sec.title + "\n")
			for _, line := range sec.lines {
				need += utf8.RuneCountInString(line)
			}
			if sec.extra > 0 {
				need += utf8.RuneCountInString(omittedNote(sec.extra, sec.kind))
			}
		}
		w.max = max(maxChars-need, w.used+(maxChars-w.used)*2/5)
		w.handoff(*handoff, res.NewerMemories)
		w.max = maxChars
	}

	// Reserve space for the first item of each remaining section. When
	// there is too little space for all headings, favor earlier sections.
	share := (maxChars - w.used) / max(1, len(sections))
	reserve := make([]int, len(sections))
	reserved := 0
	if share >= 100 {
		for i, sec := range sections {
			size := utf8.RuneCountInString("\n## " + sec.title + "\n" + sec.lines[0])
			if len(sec.lines)+sec.extra > 1 {
				size += utf8.RuneCountInString(omittedNote(len(sec.lines)+sec.extra-1, sec.kind))
			}
			reserve[i] = min(share, size)
			reserved += reserve[i]
		}
	}
	for i, sec := range sections {
		reserved -= reserve[i]
		w.max = maxChars - reserved
		w.section(sec.title, sec.lines, sec.extra, sec.kind)
	}
	w.max = maxChars
	// Remaining kinds (notes, older handoffs) are only counted.
	notes := 0
	for _, m := range d.active {
		if m.Kind == store.KindNote && !shown[m.ID] {
			notes++
		}
	}
	if notes > 0 {
		w.add(fmt.Sprintf("\n%s not shown: use recall (kinds: note).\n", plural(notes, "note", "notes")))
	}

	if w.omitted > 0 {
		w.add(fmt.Sprintf("\n(Budget reached: %s not shown, use recall.)\n", plural(w.omitted, "memory", "memories")))
	}

	// 8. Footer.
	w.footer(d.others)
	res.Text = w.String()
	res.UsedChars = w.used
	res.EstimatedTokens = (w.used + 3) / 4
	res.OmittedCount = w.omitted
	return res
}

// countNewerMemories counts active non-handoff memories in the same namespace
// updated at least StaleHandoffGrace after handoff.UpdatedAt.
func countNewerMemories(active []store.Memory, handoff store.Memory) int {
	n := 0
	for _, m := range active {
		if m.Kind == store.KindHandoff || m.ID == handoff.ID {
			continue
		}
		if m.UpdatedAt.Sub(handoff.UpdatedAt) >= StaleHandoffGrace {
			n++
		}
	}
	return n
}

const welcome = `
No memory stored yet. This memory is shared with other assistants:
- remember: store a decision and its reason, a lasting preference or a stable fact about the project;
- recall: look information up before asking for it again;
- handoff: before ending a session, summarise the state, next steps and open questions;
- never store secrets in it (passwords, keys, tokens).
`

// pick formats the memories of kind k not yet shown, up to limit (-1 = all).
// It returns the lines and the number of further memories left out by limit.
func pick(ms []store.Memory, k store.Kind, shown map[int64]bool, limit int, titleOnly bool) ([]string, int) {
	var lines []string
	more := 0
	for _, m := range ms {
		if m.Kind != k || shown[m.ID] {
			continue
		}
		shown[m.ID] = true
		if limit >= 0 && len(lines) >= limit {
			more++
			continue
		}
		lines = append(lines, item(m, "", titleOnly))
	}
	return lines, more
}

// item renders one list line: "- #42 prefix **Title**: content".
func item(m store.Memory, prefix string, titleOnly bool) string {
	content := oneLine(m.Content)
	var body string
	switch {
	case m.Title != "" && titleOnly:
		body = "**" + m.Title + "**"
	case m.Title != "":
		body = "**" + m.Title + "**: " + content
	default:
		body = content
	}
	limit := maxLineRunes
	if m.Kind == store.KindDecision || m.Importance == 3 {
		limit = maxDecisionLineRunes
	}
	return cutItem(fmt.Sprintf("- #%d %s%s", m.ID, prefix, body), limit, m.ID) + "\n"
}

// ---- Budgeted writer --------------------------------------------------------

type writer struct {
	b       strings.Builder
	used    int
	max     int
	omitted int // memories left out because of the budget
}

func (w *writer) String() string { return w.b.String() }

func (w *writer) fits(s string) bool { return w.used+utf8.RuneCountInString(s) <= w.max }

// force writes s regardless of the budget (header only).
func (w *writer) force(s string) {
	w.b.WriteString(s)
	w.used += utf8.RuneCountInString(s)
}

func (w *writer) add(s string) bool {
	if !w.fits(s) {
		return false
	}
	w.force(s)
	return true
}

func omittedNote(n int, kind string) string {
	hint := ""
	if kind != "" {
		hint = " (kinds: " + kind + ")"
	}
	return fmt.Sprintf("- … %d more, use recall%s\n", n, hint)
}

// section writes a heading and as many lines as the budget allows, then a
// "… N more" note counting what was left out (by the budget or by the extra cap).
func (w *writer) section(title string, lines []string, extra int, kind string) {
	total := len(lines) + extra
	if total == 0 {
		return
	}
	heading := "\n## " + title + "\n"
	// The heading is written only if at least the "… N more" note fits after
	// it (or the single line, when there is nothing else to announce).
	single := total == 1 && len(lines) == 1 && w.fits(heading+lines[0])
	if !single && !w.fits(heading+omittedNote(total, kind)) {
		w.omitted += total
		return
	}
	w.force(heading)
	for i, line := range lines {
		rest := total - i - 1
		if w.fits(line) && (rest == 0 || w.fits(line+omittedNote(rest, kind))) {
			w.force(line)
			continue
		}
		// Fits: reserved when the previous line (or the heading) was accepted.
		// Include a useful excerpt of the first item even in a tight section.
		if i == 0 {
			room := w.max - w.used
			if rest > 0 {
				room -= utf8.RuneCountInString(omittedNote(rest, kind))
			}
			if room >= 48 && utf8.RuneCountInString(line) > room {
				w.force(string([]rune(line)[:room-2]) + "…\n")
				if rest > 0 {
					w.add(omittedNote(rest, kind))
				}
				w.omitted += len(lines) - 1
				return
			}
		}
		w.force(omittedNote(total-i, kind))
		w.omitted += len(lines) - i
		return
	}
	if extra > 0 {
		w.add(omittedNote(extra, kind))
	}
}

// handoff writes the full handoff, truncated only if the budget requires it.
func (w *writer) handoff(m store.Memory, newer int) {
	staleNote := ""
	if newer > 0 {
		staleNote = fmt.Sprintf(" · may be outdated: %s since", plural(newer, "newer memory", "newer memories"))
	}
	heading := fmt.Sprintf("\n## Latest handoff (#%d, %s, %s%s)\n", m.ID, m.UpdatedBy, date(m.UpdatedAt), staleNote)
	body := demoteHeadings(strings.TrimSpace(m.Content)) + "\n"
	if w.add(heading + body) {
		return
	}
	tail := fmt.Sprintf("… (truncated: get_memory #%d for the full text)\n", m.ID)
	room := w.max - w.used - utf8.RuneCountInString(heading+tail) - 1 // -1: newline before tail
	if room < 40 {
		if !w.add(fmt.Sprintf("\n## Latest handoff: #%d (no room left, get_memory #%d)\n", m.ID, m.ID)) {
			w.omitted++
		}
		return
	}
	r := []rune(body)
	w.force(heading + strings.TrimRight(string(r[:room]), " \n") + "\n" + tail)
}

func (w *writer) footer(others []store.Namespace) {
	if len(others) == 0 {
		return
	}
	parts := make([]string, len(others))
	for i, n := range others {
		parts[i] = fmt.Sprintf("%s (%d)", n.Name, n.ActiveCount)
	}
	w.add("\n---\nOther namespaces: " + strings.Join(parts, ", ") + ".\n")
}

// ---- Helpers ----------------------------------------------------------------

// demoteHeadings pushes Markdown headings of embedded text two levels down,
// so that "## Summary" inside a handoff does not compete with the briefing's
// own sections.
func demoteHeadings(s string) string {
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		if strings.HasPrefix(l, "#") {
			lines[i] = "##" + l
		}
	}
	return strings.Join(lines, "\n")
}

func date(t time.Time) string { return t.UTC().Format(dateLayout) }

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

func cutItem(s string, n int, id int64) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	tail := fmt.Sprintf("… (get_memory #%d)", id)
	tailRunes := utf8.RuneCountInString(tail)
	if n <= tailRunes {
		return strings.TrimRight(string(r[:n-1]), " ") + "…"
	}
	return strings.TrimRight(string(r[:n-tailRunes]), " ") + tail
}

// plural renders "1 memory" / "0 memories" / "3 memories".
func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

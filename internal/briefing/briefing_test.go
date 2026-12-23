package briefing

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/Morditux/llm-memory/internal/store"
)

var update = flag.Bool("update", false, "rewrite testdata/*.golden")

var dateRe = regexp.MustCompile(`\d{4}-\d{2}-\d{2} \d{2}:\d{2} UTC`)

func newStore(t *testing.T) *store.Store {
	t.Helper()
	s, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "mem.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func mustCreate(t *testing.T, s *store.Store, m store.NewMemory) store.Memory {
	t.Helper()
	got, err := s.Create(context.Background(), m)
	if err != nil {
		t.Fatalf("Create(%+v): %v", m, err)
	}
	return got
}

// loadedStore builds a realistic base: a "demo" project, global preferences
// and a second project.
func loadedStore(t *testing.T) *store.Store {
	t.Helper()
	s := newStore(t)
	ctx := context.Background()
	g := func(kind store.Kind, title, content string, imp int) {
		mustCreate(t, s, store.NewMemory{Namespace: "global", Kind: kind, Title: title, Content: content, Importance: imp, Source: "claude-desktop"})
	}
	d := func(kind store.Kind, title, content string, imp int, src string) store.Memory {
		return mustCreate(t, s, store.NewMemory{Namespace: "demo", Kind: kind, Title: title, Content: content, Importance: imp, Source: src})
	}

	g(store.KindPreference, "Langue", "Répondre en français, de façon concise.", 2)
	g(store.KindPreference, "", "Ne jamais stocker de secrets dans le dépôt.", 3)
	g(store.KindFact, "Éditeur", "VS Code avec l'extension Go.", 2)

	_, _ = s.EnsureNamespace(ctx, "api", "API publique")
	mustCreate(t, s, store.NewMemory{Namespace: "api", Kind: store.KindDecision, Content: "Pagination par curseur opaque.", Source: "vscode"})

	d(store.KindPreference, "Tests", "Tests en table, base dans t.TempDir().", 2, "claude-code")
	d(store.KindFact, "Hébergement", "VPS Hetzner, déploiement Docker Compose.", 2, "claude-code")
	d(store.KindFact, "", "Les migrations s'appliquent au démarrage via PRAGMA user_version.", 2, "claude-code")
	for i := 1; i <= 12; i++ {
		d(store.KindDecision, fmt.Sprintf("Décision %02d", i), fmt.Sprintf("Contenu de la décision numéro %d, avec sa raison.", i), 2, "claude-desktop")
	}
	d(store.KindDecision, "Base de données", "PostgreSQL plutôt que MySQL, pour le support JSONB.", 3, "claude-desktop")
	d(store.KindTaskState, "API REST", "Tests d'intégration écrits pour /orders ; reste /users.\nBloqué par l'absence de fixtures.", 2, "claude-code")
	d(store.KindNote, "", "Idée : exposer GraphQL plus tard.", 1, "vscode")
	long := strings.Repeat("Un fait très long qui doit être coupé dans la liste. ", 10)
	d(store.KindFact, "", long, 2, "vscode")
	old := d(store.KindHandoff, "", "Old handoff.", 2, "vscode")
	if _, err := s.Archive(ctx, old.ID, "vscode", "remplacée"); err != nil {
		t.Fatal(err)
	}
	d(store.KindHandoff, "Passation", "## Summary\nThe schema is in place, search works.\n\n## Next steps\n- write the briefing\n- wire the MCP server\n\n## Open questions\n- duplicate threshold?", 2, "claude-desktop")
	return s
}

func golden(t *testing.T, name, got string) {
	t.Helper()
	got = dateRe.ReplaceAllString(got, "<DATE>")
	path := filepath.Join("testdata", name+".golden")
	if *update {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read golden (run go test -update): %v", err)
	}
	if got != string(want) {
		t.Errorf("%s mismatch (run go test ./internal/briefing -update to accept)\n--- got ---\n%s\n--- want ---\n%s", name, got, want)
	}
}

func build(t *testing.T, s *store.Store, opt Options) string {
	t.Helper()
	out, err := Build(context.Background(), s, opt)
	if err != nil {
		t.Fatalf("Build(%+v): %v", opt, err)
	}
	return out
}

func TestGolden(t *testing.T) {
	empty := newStore(t)
	loaded := loadedStore(t)

	cases := []struct {
		name string
		s    *store.Store
		opt  Options
	}{
		{"empty", empty, Options{}},
		{"loaded_demo", loaded, Options{Namespace: "demo"}},
		{"loaded_global", loaded, Options{}},
		{"no_handoff", loaded, Options{Namespace: "api"}},
		{"budget_1200", loaded, Options{Namespace: "demo", MaxChars: 1200}},
		{"budget_min", loaded, Options{Namespace: "demo", MaxChars: 10}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			golden(t, c.name, build(t, c.s, c.opt))
		})
	}
}

func TestEmptyNamespaceInLoadedBase(t *testing.T) {
	s := loadedStore(t)
	if _, err := s.EnsureNamespace(context.Background(), "vide", ""); err != nil {
		t.Fatal(err)
	}
	out := build(t, s, Options{Namespace: "vide"})
	for _, want := range []string{"0 active memories", "No active memory", "Global preferences", "Ne jamais stocker", "Other namespaces"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
}

func TestBudgetNeverExceeded(t *testing.T) {
	s := loadedStore(t)
	full := build(t, s, Options{Namespace: "demo", MaxChars: 100000})
	for budget := MinMaxChars; budget <= utf8.RuneCountInString(full)+50; budget += 37 {
		out := build(t, s, Options{Namespace: "demo", MaxChars: budget})
		if n := utf8.RuneCountInString(out); n > budget {
			t.Fatalf("budget %d: output has %d characters", budget, n)
		}
		if !strings.HasPrefix(out, "# Shared memory") {
			t.Fatalf("budget %d: header missing", budget)
		}
	}
}

func TestContentOrderAndDedup(t *testing.T) {
	s := loadedStore(t)
	out := build(t, s, Options{Namespace: "demo"})

	order := []string{"## Latest handoff", "## Essential", "## Ongoing tasks", "## Project preferences",
		"## Global preferences", "## Recent decisions", "## Recent facts", "Other namespaces"}
	pos := -1
	for _, h := range order {
		p := strings.Index(out, h)
		if p < 0 || p < pos {
			t.Fatalf("section %q missing or out of order in:\n%s", h, out)
		}
		pos = p
	}
	// Importance-3 decision appears once (in Essential), not again in decisions.
	if strings.Count(out, "PostgreSQL plutôt que MySQL") != 1 {
		t.Error("importance-3 memory duplicated")
	}
	// Cap of 10 decisions, the 2 oldest announced.
	if strings.Contains(out, "Décision 01") || strings.Contains(out, "Décision 02") || !strings.Contains(out, "Décision 12") {
		t.Error("decision cap or ordering wrong")
	}
	if !strings.Contains(out, "2 more, use recall (kinds: decision)") {
		t.Error("missing omitted-decisions note")
	}
	// Archived handoff is not shown; the active one is shown in full.
	if strings.Contains(out, "Old handoff") || !strings.Contains(out, "duplicate threshold?") {
		t.Error("handoff selection wrong")
	}
	// Facts with a title show only the title.
	if strings.Contains(out, "VPS Hetzner") || !strings.Contains(out, "**Hébergement**") {
		t.Error("fact with title should show the title only")
	}
	// Long lines are cut.
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(l, "- #") && utf8.RuneCountInString(l) > maxLineRunes {
			t.Errorf("line too long (%d): %s", utf8.RuneCountInString(l), l)
		}
	}
}

func TestUnknownNamespace(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	out, err := Build(ctx, s, Options{Namespace: "nope"})
	if err != nil {
		t.Fatalf("Build(nope): %v", err)
	}
	for _, want := range []string{`# Shared memory — namespace "nope"`, "0 active memories", "Other namespaces: global (0)"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	// Must not create the namespace in the database.
	var nf *store.NamespaceNotFoundError
	if _, err := s.RequireNamespace(ctx, "nope"); !errors.As(err, &nf) {
		t.Errorf("Build created namespace nope unexpectedly: %v", err)
	}

	if _, err := Build(ctx, s, Options{Namespace: "-bad"}); err == nil {
		t.Error("expected validation error for -bad")
	}
}

func TestHandoffTruncatedOnSmallBudget(t *testing.T) {
	s := newStore(t)
	m := mustCreate(t, s, store.NewMemory{Kind: store.KindHandoff, Content: strings.Repeat("étape ", 300), Source: "a"})
	out := build(t, s, Options{MaxChars: 600})
	if utf8.RuneCountInString(out) > 600 {
		t.Fatalf("over budget: %d", utf8.RuneCountInString(out))
	}
	if !strings.Contains(out, fmt.Sprintf("get_memory #%d", m.ID)) || !strings.Contains(out, "truncated") {
		t.Errorf("truncated handoff should point to get_memory:\n%s", out)
	}
}

func TestBuildFocus(t *testing.T) {
	s := newStore(t)
	note := mustCreate(t, s, store.NewMemory{
		Namespace: "demo",
		Kind:      store.KindNote,
		Title:     "Redis cache",
		Content:   "Redis cluster runs on port 6379 with TLS",
	})
	out := build(t, s, Options{Namespace: "demo", Focus: "redis"})
	if !strings.Contains(out, `## Relevant to "redis"`) {
		t.Fatalf("missing focus section in:\n%s", out)
	}
	if !strings.Contains(out, fmt.Sprintf("#%d", note.ID)) {
		t.Errorf("missing focused note #%d in:\n%s", note.ID, out)
	}
	// Focused note should not be counted as unshown note.
	if strings.Contains(out, "not shown: use recall (kinds: note)") {
		t.Errorf("focused note should be marked shown:\n%s", out)
	}
}

func TestDecisionPreservesClaimCaveatSource(t *testing.T) {
	s := newStore(t)
	// > 240 runes (would previously be clipped), < maxDecisionLineRunes.
	content := "Use PostgreSQL 16 with transactional outbox for order state persistence so billing and fulfillment stay atomic. " +
		"Caveat: assumes shard write throughput stays below 4,000 TPS; above that, partition by tenant_id before enabling sync replication. " +
		"Source: ADR-042 / PR #184."
	if utf8.RuneCountInString(content) <= maxLineRunes {
		t.Fatalf("test fixture too short (%d runes)", utf8.RuneCountInString(content))
	}
	d := mustCreate(t, s, store.NewMemory{
		Namespace: "demo",
		Kind:      store.KindDecision,
		Title:     "Order store engine",
		Content:   content,
		Source:    "claude-desktop",
	})

	// Extra-long decision (> maxDecisionLineRunes) must advertise get_memory #<id>.
	veryLong := mustCreate(t, s, store.NewMemory{
		Namespace: "demo",
		Kind:      store.KindDecision,
		Title:     "Very long decision",
		Content:   strings.Repeat("clause ", 200) + "Caveat: final tail.",
		Source:    "claude-desktop",
	})

	out := build(t, s, Options{Namespace: "demo"})
	for _, want := range []string{
		"Use PostgreSQL 16 with transactional outbox",
		"Caveat: assumes shard write throughput stays below 4,000 TPS",
		"Source: ADR-042 / PR #184.",
		fmt.Sprintf("… (get_memory #%d)", veryLong.ID),
	} {
		if !strings.Contains(out, want) {
			t.Errorf("briefing missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, fmt.Sprintf("get_memory #%d)", d.ID)) {
		t.Errorf("decision #%d should not have been truncated:\n%s", d.ID, out)
	}
}

type stubSearcher struct {
	results []store.SearchResult
	called  bool
	query   store.SearchQuery
}

func (s *stubSearcher) Search(_ context.Context, q store.SearchQuery) ([]store.SearchResult, error) {
	s.called = true
	s.query = q
	return s.results, nil
}

func TestBuildFocusUsesCustomSearcher(t *testing.T) {
	s := newStore(t)
	note := mustCreate(t, s, store.NewMemory{
		Namespace: "demo",
		Kind:      store.KindNote,
		Title:     "Semantic hit",
		Content:   "PostgreSQL handles JSONB natively",
	})
	stub := &stubSearcher{
		results: []store.SearchResult{{Memory: note}},
	}
	out := build(t, s, Options{Namespace: "demo", Focus: "SGBD", Searcher: stub})
	if !stub.called || stub.query.Query != "SGBD" || stub.query.Namespace != "demo" {
		t.Fatalf("custom searcher not called properly: %+v", stub)
	}
	if !strings.Contains(out, fmt.Sprintf("#%d", note.ID)) {
		t.Errorf("briefing missing semantic focus hit #%d:\n%s", note.ID, out)
	}
}

func TestStaleHandoffNotice(t *testing.T) {
	base := time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)

	// Within the grace window (30m later): not marked stale.
	fresh := render(data{
		namespace: "demo",
		active: []store.Memory{
			{ID: 2, Namespace: "demo", Kind: store.KindFact, Title: "Wrap-up note", Content: "Saved right after handoff.", UpdatedAt: base.Add(30 * time.Minute), UpdatedBy: "cli"},
			{ID: 1, Namespace: "demo", Kind: store.KindHandoff, Content: "Work summary.", UpdatedAt: base, UpdatedBy: "claude-code"},
		},
	}, DefaultMaxChars)
	if fresh.HandoffStale || fresh.NewerMemories != 0 {
		t.Fatalf("expected fresh handoff, got %+v", fresh)
	}
	if strings.Contains(fresh.Text, "may be outdated") {
		t.Errorf("unexpected stale marker in fresh briefing:\n%s", fresh.Text)
	}

	// Past the grace window (2h and 2d later): marked stale with count.
	stale := render(data{
		namespace: "demo",
		active: []store.Memory{
			{ID: 3, Namespace: "demo", Kind: store.KindDecision, Title: "Release", Content: "Shipped v1.6.", UpdatedAt: base.Add(48 * time.Hour), UpdatedBy: "opencode"},
			{ID: 2, Namespace: "demo", Kind: store.KindFact, Title: "Follow-up", Content: "Merged PR.", UpdatedAt: base.Add(2 * time.Hour), UpdatedBy: "cli"},
			{ID: 1, Namespace: "demo", Kind: store.KindHandoff, Content: "Old plan.", UpdatedAt: base, UpdatedBy: "antigravity"},
		},
	}, DefaultMaxChars)
	if !stale.HandoffStale || stale.HandoffID != 1 || stale.NewerMemories != 2 {
		t.Fatalf("expected stale handoff with 2 newer memories, got %+v", stale)
	}
	if !strings.Contains(stale.Text, "may be outdated: 2 newer memories since") {
		t.Errorf("missing stale marker in briefing:\n%s", stale.Text)
	}
}

func TestBuildDetailedMetrics(t *testing.T) {
	s := loadedStore(t)
	res, err := BuildDetailed(context.Background(), s, Options{Namespace: "demo", MaxChars: 1200})
	if err != nil {
		t.Fatal(err)
	}
	if res.MaxChars != 1200 {
		t.Errorf("MaxChars = %d, want 1200", res.MaxChars)
	}
	if res.UsedChars != utf8.RuneCountInString(res.Text) {
		t.Errorf("UsedChars = %d, rune count = %d", res.UsedChars, utf8.RuneCountInString(res.Text))
	}
	if res.OmittedCount <= 0 {
		t.Errorf("expected omitted memories at budget 1200, got %d", res.OmittedCount)
	}
	if res.HandoffID == 0 || res.HandoffStale {
		t.Errorf("unexpected handoff fields: %+v", res)
	}
}

func TestAdaptiveBudget(t *testing.T) {
	s := newStore(t)
	mustCreate(t, s, store.NewMemory{Kind: store.KindHandoff, Content: strings.Repeat("étape ", 1100)})
	for _, k := range []store.Kind{store.KindTaskState, store.KindPreference, store.KindDecision, store.KindFact} {
		mustCreate(t, s, store.NewMemory{Kind: k, Content: "visible " + string(k)})
	}
	for _, tc := range []struct{ chars, tokens, window, want int }{
		{0, 0, 0, 6000}, {0, 0, 10000, 2000}, {0, 0, 1000000, 100000}, {1500, 500, 8000, 1500}, {3000, 500, 8000, 2000},
	} {
		r, err := BuildDetailed(t.Context(), s, Options{MaxChars: tc.chars, MaxTokens: tc.tokens, ContextWindow: tc.window})
		if err != nil || r.MaxChars != tc.want || r.UsedChars != utf8.RuneCountInString(r.Text) || r.UsedChars > tc.want || r.EstimatedTokens != (r.UsedChars+3)/4 || strings.Count(r.Text, "visible ") != 4 {
			t.Fatalf("budget %+v: %v, %s", tc, err, r.Text)
		}
	}
	for _, opt := range []Options{{MaxTokens: 99}, {ContextWindow: 1000}, {MaxTokens: 25001}} {
		if _, err := BuildDetailed(t.Context(), s, opt); err == nil {
			t.Errorf("accepted %+v", opt)
		}
	}
}

func TestRankSignals(t *testing.T) {
	now := time.Now()
	ms := []store.Memory{{ID: 1, Importance: 1, UpdatedAt: now}, {ID: 2, Importance: 2, UpdatedAt: now.Add(-40 * 24 * time.Hour)}, {ID: 3, Importance: 2, UpdatedAt: now}}
	rank(ms, nil, nil, now)
	if ms[0].ID != 3 || ms[1].ID != 1 {
		t.Fatalf("recency: %+v", ms)
	}
	rank(ms, []store.Memory{ms[2]}, nil, now)
	if ms[0].ID != 2 {
		t.Fatalf("focus: %+v", ms)
	}
	rank(ms, nil, map[int64]int{1: 6}, now)
	if ms[0].ID != 1 {
		t.Fatalf("reads: %+v", ms)
	}
}

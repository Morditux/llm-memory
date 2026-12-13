package hygiene

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Morditux/llm-memory/internal/store"
)

func openTestStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "mem.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func mustCreate(t *testing.T, st *store.Store, m store.NewMemory) store.Memory {
	t.Helper()
	got, err := st.Create(context.Background(), m)
	if err != nil {
		t.Fatalf("Create(%+v): %v", m, err)
	}
	return got
}

func TestAnalyzeCleanNamespace(t *testing.T) {
	st := openTestStore(t)
	ctx := context.Background()

	mustCreate(t, st, store.NewMemory{Namespace: "demo", Kind: store.KindDecision, Title: "Database", Content: "Use PostgreSQL 16 for JSONB indexing."})
	mustCreate(t, st, store.NewMemory{Namespace: "demo", Kind: store.KindFact, Title: "CI runner", Content: "GitHub Actions builds Linux and macOS binaries."})
	mustCreate(t, st, store.NewMemory{Namespace: "demo", Kind: store.KindHandoff, Content: "All green, ready for review."})

	rep, err := Analyze(ctx, st, Options{Namespace: "demo"})
	if err != nil {
		t.Fatal(err)
	}
	if rep.ActiveCount != 3 {
		t.Errorf("ActiveCount = %d, want 3", rep.ActiveCount)
	}
	if rep.IssueCount != 0 {
		t.Errorf("IssueCount = %d, want 0 (report: %+v)", rep.IssueCount, rep)
	}
	if len(rep.Budget) != 1 || rep.Budget[0].HighPressure {
		t.Errorf("Budget = %+v, want 1 healthy budget report for single namespace", rep.Budget)
	}
	md := FormatMarkdown(rep)
	if !strings.Contains(md, "No hygiene issues found.") || !strings.Contains(md, "## Briefing budget") {
		t.Errorf("unexpected markdown:\n%s", md)
	}
}

func TestAnalyzeLexicalAndSemanticDuplicates(t *testing.T) {
	st := openTestStore(t)
	ctx := context.Background()

	// Lexical duplicates (same wording, slightly rephrased).
	a := mustCreate(t, st, store.NewMemory{
		Namespace: "demo", Kind: store.KindDecision, Title: "PostgreSQL choice",
		Content: "Choose PostgreSQL over MySQL for JSONB indexing and transactional DDL support.",
	})
	b := mustCreate(t, st, store.NewMemory{
		Namespace: "demo", Kind: store.KindDecision, Title: "PostgreSQL selection",
		Content: "Choose PostgreSQL over MySQL for JSONB indexing and transactional DDL.",
	})
	// Semantically identical via embeddings, disjoint wording.
	c := mustCreate(t, st, store.NewMemory{
		Namespace: "demo", Kind: store.KindFact, Title: "Auth token TTL",
		Content: "Access JWT expires after fifteen minutes.",
	})
	d := mustCreate(t, st, store.NewMemory{
		Namespace: "demo", Kind: store.KindFact, Title: "Session lifetime",
		Content: "Bearer credentials become invalid once 900 seconds elapse.",
	})
	// Handoff repeating text must NOT be flagged as a duplicate.
	mustCreate(t, st, store.NewMemory{
		Namespace: "demo", Kind: store.KindHandoff,
		Content: "Choose PostgreSQL over MySQL for JSONB indexing and transactional DDL support.",
	})

	// Store vectors for a, b, c, d (leave handoff unindexed to test UnindexedCount).
	err := st.SetEmbeddings(ctx, "test-model", []store.Vector{
		{ID: a.ID, Values: []float32{1, 0, 0}},
		{ID: b.ID, Values: []float32{0.99, 0.1, 0}},
		{ID: c.ID, Values: []float32{0, 1, 0}},
		{ID: d.ID, Values: []float32{0, 0.99, 0.1}},
	})
	if err != nil {
		t.Fatal(err)
	}

	rep, err := Analyze(ctx, st, Options{Namespace: "demo"})
	if err != nil {
		t.Fatal(err)
	}
	if rep.SemanticModel != "test-model" {
		t.Errorf("SemanticModel = %q, want test-model", rep.SemanticModel)
	}
	if rep.UnindexedCount != 1 {
		t.Errorf("UnindexedCount = %d, want 1", rep.UnindexedCount)
	}
	if len(rep.Duplicates) != 2 {
		t.Fatalf("Duplicates = %+v, want 2 pairs", rep.Duplicates)
	}

	methods := map[string]bool{}
	for _, p := range rep.Duplicates {
		methods[p.Method] = true
		if p.A.Kind == store.KindHandoff || p.B.Kind == store.KindHandoff {
			t.Errorf("handoff should not appear in duplicates: %+v", p)
		}
	}
	if !methods["both"] || !methods["semantic"] {
		t.Errorf("methods = %v, want both and semantic", methods)
	}

	md := FormatMarkdown(rep)
	for _, want := range []string{"## Probable duplicates", "semantic: test-model", "1 unindexed"} {
		if !strings.Contains(md, want) {
			t.Errorf("markdown missing %q:\n%s", want, md)
		}
	}
}

func TestAnalyzeStaleHandoffsAndTasks(t *testing.T) {
	st := openTestStore(t)
	ctx := context.Background()

	h := mustCreate(t, st, store.NewMemory{Namespace: "demo", Kind: store.KindHandoff, Content: "Old handoff."})
	task := mustCreate(t, st, store.NewMemory{Namespace: "demo", Kind: store.KindTaskState, Title: "Migrate API", Content: "Halfway done."})

	// Evaluate 20 days in the future: both handoff and task are stale by age.
	future := time.Now().UTC().Add(20 * 24 * time.Hour)
	rep, err := Analyze(ctx, st, Options{Namespace: "demo", StaleDays: 14, Now: future})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.StaleHandoffs) != 1 || rep.StaleHandoffs[0].Memory.ID != h.ID || rep.StaleHandoffs[0].AgeDays < 19 {
		t.Fatalf("StaleHandoffs = %+v", rep.StaleHandoffs)
	}
	if len(rep.StaleTasks) != 1 || rep.StaleTasks[0].Memory.ID != task.ID || rep.StaleTasks[0].AgeDays < 19 {
		t.Fatalf("StaleTasks = %+v", rep.StaleTasks)
	}

	// Disabling age checks via StaleDays < 0 clears age-only findings.
	repNoAge, err := Analyze(ctx, st, Options{Namespace: "demo", StaleDays: -1, Now: future})
	if err != nil {
		t.Fatal(err)
	}
	if len(repNoAge.StaleHandoffs) != 0 || len(repNoAge.StaleTasks) != 0 {
		t.Fatalf("expected no age findings with StaleDays=-1, got handoffs=%+v tasks=%+v", repNoAge.StaleHandoffs, repNoAge.StaleTasks)
	}
}

func TestAnalyzeBrokenDependenciesAndBudgetPressure(t *testing.T) {
	st := openTestStore(t)
	ctx := context.Background()

	oldDec := mustCreate(t, st, store.NewMemory{Namespace: "demo", Kind: store.KindDecision, Title: "Legacy auth", Content: "Use cookie sessions."})
	dep := mustCreate(t, st, store.NewMemory{
		Namespace: "demo", Kind: store.KindFact, Title: "CSRF middleware", Content: "Requires cookie session middleware.",
		Links: []store.LinkRef{{TargetID: oldDec.ID, Kind: store.LinkDependsOn}},
	})
	newDec := mustCreate(t, st, store.NewMemory{
		Namespace: "demo", Kind: store.KindDecision, Title: "JWT auth", Content: "Use stateless bearer JWT tokens.",
		Supersedes: []int64{oldDec.ID},
	})
	// Add verbose essential memories to trigger budget pressure at small maxChars.
	for i := 0; i < 6; i++ {
		mustCreate(t, st, store.NewMemory{
			Namespace: "demo", Kind: store.KindDecision, Importance: 3,
			Title:   "Essential rule",
			Content: strings.Repeat("Detailed architectural requirement covering edge cases and invariants. ", 10),
		})
	}

	rep, err := Analyze(ctx, st, Options{Namespace: "demo", MaxChars: 1200})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.BrokenDependencies) != 1 {
		t.Fatalf("BrokenDependencies = %+v, want 1", rep.BrokenDependencies)
	}
	bd := rep.BrokenDependencies[0]
	if bd.SourceID != dep.ID || bd.TargetID != oldDec.ID || len(bd.ReplacedByIDs) != 1 || bd.ReplacedByIDs[0] != newDec.ID {
		t.Errorf("unexpected broken dep: %+v", bd)
	}
	if len(rep.Budget) != 1 || !rep.Budget[0].HighPressure || rep.Budget[0].OmittedCount == 0 {
		t.Errorf("expected high pressure budget report, got %+v", rep.Budget)
	}
	if len(rep.Budget[0].HeavyMemories) == 0 {
		t.Errorf("expected heavy memories listed in budget report: %+v", rep.Budget[0])
	}

	md := FormatMarkdown(rep)
	for _, want := range []string{"## Broken dependencies", "superseded by #", "## Briefing budget", "high pressure", "heavy:"} {
		if !strings.Contains(md, want) {
			t.Errorf("markdown missing %q:\n%s", want, md)
		}
	}
}

func TestAnalyzeValidationErrors(t *testing.T) {
	st := openTestStore(t)
	ctx := context.Background()

	if _, err := Analyze(ctx, st, Options{MinSimilarity: 1.5}); err == nil {
		t.Errorf("expected error for MinSimilarity > 1")
	}
	if _, err := Analyze(ctx, st, Options{MinLexical: -0.1}); err == nil {
		t.Errorf("expected error for MinLexical < 0")
	}
	_, err := Analyze(ctx, st, Options{Namespace: "missing"})
	var nf *store.NamespaceNotFoundError
	if !errors.As(err, &nf) {
		t.Errorf("expected NamespaceNotFoundError, got %v", err)
	}
}

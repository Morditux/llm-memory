package server

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestPreviewAndExplain(t *testing.T) {
	cs := newSession(t, "reader")
	a := callOK[RememberOutput](t, cs, "remember", map[string]any{"kind": "fact", "content": "PostgreSQL database"})
	b := callOK[RememberOutput](t, cs, "remember", map[string]any{"kind": "fact", "content": "SQLite database"})
	args := map[string]any{"context_window": 8000}
	first := callOK[previewOutput](t, cs, "preview_context", args)
	if first.MaxChars != 1600 || first.UsedChars != utf8.RuneCountInString(first.Briefing) || first.EstimatedTokens != (first.UsedChars+3)/4 || first.Briefing != briefingText(t, cs, args) {
		t.Fatalf("preview: %+v", first)
	}
	if strings.Index(first.Briefing, "SQLite") > strings.Index(first.Briefing, "PostgreSQL") {
		t.Fatal(first.Briefing)
	}
	callOK[GetMemoryOutput](t, cs, "get_memory", map[string]any{"id": a.Memory.ID})
	next := briefingText(t, cs, args)
	if !strings.Contains(next, "PostgreSQL") || strings.Index(next, "SQLite") < strings.Index(next, "PostgreSQL") {
		t.Fatal(next)
	}
	query := map[string]any{"query": "sqlite"}
	ex := callOK[explanations](t, cs, "explain_recall", query)
	if len(ex.Results) != 1 || ex.Results[0].ID != b.Memory.ID || ex.Results[0].Scoring != "weighted_bm25" || ex.Results[0].Method != "lexical" || ex.Results[0].LexicalRank != 1 || ex.Results[0].Score >= 0 {
		t.Fatalf("explanation: %+v", ex)
	}
	if recent := callOK[explanations](t, cs, "explain_recall", map[string]any{"query": ""}); recent.Results[0].Method != "recent" {
		t.Fatal(recent)
	}
	callErr(t, cs, "get_context", map[string]any{"context_window": -1})
}

func TestMergeAndRelated(t *testing.T) {
	cs := newSession(t, "editor")
	a := callOK[RememberOutput](t, cs, "remember", map[string]any{"kind": "decision", "content": "database = PostgreSQL"}).Memory.ID
	b := callOK[RememberOutput](t, cs, "remember", map[string]any{"kind": "decision", "content": "database = SQLite", "related_to": []int64{a}}).Memory.ID
	c := callOK[RememberOutput](t, cs, "remember", map[string]any{"kind": "decision", "content": "Other project", "namespace": "other"}).Memory.ID
	conflicts := callOK[conflictsOutput](t, cs, "find_conflicts", map[string]any{})
	if len(conflicts.Candidates) != 1 || conflicts.Candidates[0].A != b || conflicts.Candidates[0].B != a {
		t.Fatal(conflicts)
	}
	args := map[string]any{"kind": "decision", "content": "SQLite chosen for local storage"}
	for _, ids := range [][]int64{{a}, {a, a}, {a, c}, {a, 999}} {
		args["ids"] = ids
		callErr(t, cs, "merge_memories", args)
	}
	args["ids"] = []int64{a, b}
	merged := callOK[RememberOutput](t, cs, "merge_memories", args)
	if len(merged.Superseded) != 2 || merged.Memory.Source != "editor" {
		t.Fatal(merged)
	}
	callErr(t, cs, "merge_memories", args)
	old := callOK[GetMemoryOutput](t, cs, "get_memory", map[string]any{"id": a, "with_history": true})
	if old.Memory.ArchivedAt == "" || len(old.History) != 2 || old.Memory.Content != "database = PostgreSQL" {
		t.Fatal(old)
	}
	d := callOK[RememberOutput](t, cs, "remember", map[string]any{"kind": "fact", "content": "local app", "depends_on": []int64{merged.Memory.ID}}).Memory.ID
	graph := callOK[relatedOutput](t, cs, "get_related", map[string]any{"id": d, "depth": 5})
	if graph.Truncated || len(graph.Results) != 3 || graph.Results[0].Link.ID != merged.Memory.ID || graph.Results[2].Depth != 2 || !graph.Results[2].Link.Archived {
		t.Fatal(graph)
	}
	truncated := callOK[relatedOutput](t, cs, "get_related", map[string]any{"id": d, "limit": 1})
	if !truncated.Truncated || len(truncated.Results) != 1 {
		t.Fatal(truncated)
	}
	callErr(t, cs, "get_related", map[string]any{"id": a, "depth": 6})
}

func TestHistoryPagesAndDelta(t *testing.T) {
	cs := newSession(t, "writer")
	const since = "2000-01-01T00:00:00Z"
	callOK[RememberOutput](t, cs, "remember", map[string]any{"kind": "fact", "namespace": "other", "content": "private project"})
	id := callOK[RememberOutput](t, cs, "remember", map[string]any{"kind": "fact", "content": "école"}).Memory.ID
	callOK[UpdateMemoryOutput](t, cs, "update_memory", map[string]any{"id": id, "content": strings.Repeat("é", 500)})
	callOK[ForgetOutput](t, cs, "forget", map[string]any{"id": id})
	args := map[string]any{"since": since, "limit": 1}
	for i, action := range []string{"create", "update", "archive"} {
		page := callOK[changesOutput](t, cs, "get_changes", args)
		if len(page.Changes) != 1 || page.Changes[0].Action != action || page.Changes[0].ID != id || page.HasMore != (i < 2) {
			t.Fatalf("%s: %+v", action, page)
		}
		args["since"] = page.NextSince
		args["after_id"] = page.NextAfterID
	}
	if p := callOK[changesOutput](t, cs, "get_changes", args); len(p.Changes) != 0 {
		t.Fatal(p)
	}
	delta := briefingText(t, cs, map[string]any{"since": since, "max_tokens": 100})
	if utf8.RuneCountInString(delta) > 400 || !strings.Contains(delta, fmt.Sprintf("create #%d", id)) || !strings.Contains(delta, "get_changes") || strings.Contains(delta, "private project") {
		t.Fatal(delta)
	}
	callErr(t, cs, "get_changes", map[string]any{"since": "bad"}, "RFC3339")
	callErr(t, cs, "get_context", map[string]any{"since": since, "focus": "test"})
}

func TestConflictPolarity(t *testing.T) {
	cs := newSession(t, "writer")
	for _, m := range [][2]string{{"cache", "Utiliser Redis."}, {"migration", "Ne pas utiliser Redis."}, {"deployment", "Always deploy locally."}, {"deployment", "Never deploy locally."}, {"other", "Utiliser SQLite."}} {
		callOK[RememberOutput](t, cs, "remember", map[string]any{"kind": "decision", "title": m[0], "content": m[1]})
	}
	conflicts := callOK[conflictsOutput](t, cs, "find_conflicts", map[string]any{})
	if len(conflicts.Candidates) != 2 {
		t.Fatalf("expected one pair per language: %+v", conflicts)
	}
}

func TestGitReferences(t *testing.T) {
	cs := newSession(t, "editor")
	hash := strings.Repeat("a", 40)
	files := []string{"Source File.go", "docs/readme.md"}
	m := callOK[RememberOutput](t, cs, "remember", map[string]any{"kind": "decision", "content": "Keep migrations", "git_commit": hash, "git_files": files})
	q := map[string]any{"query": "", "git_commit": hash, "git_files": files}
	r := callOK[RecallOutput](t, cs, "recall", q)
	if len(r.Results) != 1 || r.Results[0].ID != m.Memory.ID {
		t.Fatal(r)
	}
	q["git_files"] = []string{"other.go"}
	if e := callOK[explanations](t, cs, "explain_recall", q); len(e.Results) != 0 {
		t.Fatal(e)
	}
	callErr(t, cs, "remember", map[string]any{"kind": "fact", "content": "x", "git_commit": "--help"})
	callErr(t, cs, "remember", map[string]any{"kind": "fact", "content": "x", "git_files": []string{"../secret"}})
	callErr(t, cs, "remember", map[string]any{"kind": "fact", "content": "x", "git_commit": "HEAD"})
}

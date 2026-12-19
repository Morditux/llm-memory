package view

import (
	"testing"

	"fyne.io/fyne/v2/test"

	"github.com/Morditux/llm-memory/internal/hygiene"
	"github.com/Morditux/llm-memory/internal/store"
)

func TestHygieneToggleAndRender(t *testing.T) {
	app := test.NewApp()
	t.Cleanup(app.Quit)

	fb := newFake()
	fb.ReviewValue = hygiene.Report{
		ActiveCount: 2,
		IssueCount:  1,
		Duplicates: []hygiene.DuplicatePair{
			{
				Namespace:  "demo",
				A:          hygiene.MemoryRef{ID: 1, Kind: store.KindDecision, Title: "Keep me"},
				B:          hygiene.MemoryRef{ID: 2, Kind: store.KindDecision, Title: "Drop me"},
				Similarity: 0.88,
				Method:     "lexical",
			},
		},
		Budget: []hygiene.BudgetReport{
			{Namespace: "demo", UsedChars: 1200, MaxChars: 6000, UsagePercent: 20},
		},
	}

	w, wait := build(t, app, fb)
	wait(initialUpdates)

	// Open hygiene view and wait for Loading + Ready updates.
	test.Tap(w.hygieneBtn)
	wait(2)

	if !w.hygieneActive {
		t.Fatal("expected hygieneActive=true")
	}
	if w.hygieneBtn.Text != "Hygiene (1)" {
		t.Errorf("hygieneBtn.Text = %q, want %q", w.hygieneBtn.Text, "Hygiene (1)")
	}
	if w.memoriesPane.Visible() {
		t.Error("expected memoriesPane hidden when hygiene view is active")
	}
	if !w.hygienePane.Visible() {
		t.Error("expected hygienePane visible when hygiene view is active")
	}

	// Switch back to memories view.
	test.Tap(w.hygieneBtn)
	if w.hygieneActive || w.hygienePane.Visible() || !w.memoriesPane.Visible() {
		t.Errorf("expected back to memories view (active=%v, hygVis=%v, memVis=%v)",
			w.hygieneActive, w.hygienePane.Visible(), w.memoriesPane.Visible())
	}
}

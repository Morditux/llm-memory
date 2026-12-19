package core

import (
	"context"
	"testing"

	"github.com/Morditux/llm-memory/internal/hygiene"
	"github.com/Morditux/llm-memory/internal/store"
)

func TestControllerHygiene(t *testing.T) {
	ctx := context.Background()
	rep := hygiene.Report{
		Namespace:   "demo",
		ActiveCount: 3,
		IssueCount:  2,
		Duplicates: []hygiene.DuplicatePair{
			{
				Namespace:  "demo",
				A:          hygiene.MemoryRef{ID: 1, Kind: store.KindDecision, Title: "A"},
				B:          hygiene.MemoryRef{ID: 2, Kind: store.KindDecision, Title: "B"},
				Similarity: 0.92,
				Method:     "lexical",
			},
		},
		BrokenDependencies: []store.BrokenDependency{
			{SourceID: 3, SourceNamespace: "demo", TargetID: 1, TargetArchived: true, ReplacedByIDs: []int64{4}},
		},
	}
	fb := &FakeBackend{ReviewValue: rep}
	var views []HygieneView
	var banners []string
	c := NewController(fb, Observer{
		Hygiene: func(v HygieneView) { views = append(views, v) },
		Banner:  func(msg string, _ bool) { banners = append(banners, msg) },
	})
	c.SelectNamespace("demo")
	c.SetHygieneActive(true)
	if !c.HygieneActive() {
		t.Fatal("expected HygieneActive true")
	}

	if err := c.LoadHygiene(ctx); err != nil {
		t.Fatalf("LoadHygiene: %v", err)
	}
	if len(views) != 2 || views[0].State != HygieneLoading || views[1].State != HygieneReady {
		t.Fatalf("unexpected views: %+v", views)
	}
	if views[1].Report.IssueCount != 2 {
		t.Fatalf("IssueCount = %d, want 2", views[1].Report.IssueCount)
	}

	if err := c.RepointDependency(ctx, 3, 1, 4); err != nil {
		t.Fatalf("RepointDependency: %v", err)
	}
	if fb.Calls("Review") != 2 {
		t.Errorf("expected Review refreshed after RepointDependency, got %d calls", fb.Calls("Review"))
	}
	if err := c.UnlinkDependency(ctx, 3, 4); err != nil {
		t.Fatalf("UnlinkDependency: %v", err)
	}
	if fb.Calls("Review") != 3 {
		t.Errorf("expected Review refreshed after UnlinkDependency, got %d calls", fb.Calls("Review"))
	}
	if len(banners) != 2 {
		t.Errorf("expected 2 banners, got %+v", banners)
	}
}

package core

import (
	"context"
	"fmt"

	"github.com/Morditux/llm-memory/internal/hygiene"
	"github.com/Morditux/llm-memory/internal/store"
)

// HygieneState represents the loading state of the hygiene report.
type HygieneState int

// HygieneState values.
const (
	HygieneLoading HygieneState = iota + 1
	HygieneReady
	HygieneFailed
)

// HygieneView carries the progress or result of a hygiene review.
type HygieneView struct {
	State  HygieneState
	Report hygiene.Report
	Err    string
}

// SetHygieneActive records whether the hygiene view is currently displayed so
// refreshes reload the report alongside the memory list.
func (c *Controller) SetHygieneActive(active bool) {
	c.mu.Lock()
	c.hygieneActive = active
	c.mu.Unlock()
}

// HygieneActive reports whether the hygiene view is currently displayed.
func (c *Controller) HygieneActive() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.hygieneActive
}

// LoadHygiene runs the hygiene analysis scoped to the selected namespace and
// notifies the observer. Stale responses from superseded calls are dropped.
func (c *Controller) LoadHygiene(ctx context.Context) error {
	gen := c.next("hygiene")
	ns := c.Filters().Namespace
	c.notifyHygiene(HygieneView{State: HygieneLoading})

	rep, err := c.backend.Review(ctx, hygiene.Options{Namespace: ns})
	if c.stale("hygiene", gen) {
		return nil
	}
	if err != nil {
		c.notifyHygiene(HygieneView{State: HygieneFailed, Err: err.Error()})
		return c.bannerErr(err)
	}
	c.notifyHygiene(HygieneView{State: HygieneReady, Report: rep})
	return nil
}

// UnlinkDependency removes a depends_on link and refreshes the view.
func (c *Controller) UnlinkDependency(ctx context.Context, srcID, targetID int64) error {
	if _, err := c.backend.RemoveLink(ctx, srcID, targetID, store.LinkDependsOn); err != nil {
		return c.bannerErr(err)
	}
	c.banner(fmt.Sprintf("Removed depends_on link #%d -> #%d", srcID, targetID), false)
	c.refresh(ctx, srcID)
	return nil
}

// RepointDependency replaces a broken depends_on link with a new target and
// refreshes the view.
func (c *Controller) RepointDependency(ctx context.Context, srcID, oldTargetID, newTargetID int64) error {
	if _, err := c.backend.AddLink(ctx, srcID, newTargetID, store.LinkDependsOn); err != nil {
		return c.bannerErr(err)
	}
	if _, err := c.backend.RemoveLink(ctx, srcID, oldTargetID, store.LinkDependsOn); err != nil {
		return c.bannerErr(err)
	}
	c.banner(fmt.Sprintf("Repointed #%d depends_on #%d -> #%d", srcID, oldTargetID, newTargetID), false)
	c.refresh(ctx, srcID)
	return nil
}

func (c *Controller) notifyHygiene(v HygieneView) {
	if c.obs.Hygiene != nil {
		c.emit(func() { c.obs.Hygiene(v) })
	}
}

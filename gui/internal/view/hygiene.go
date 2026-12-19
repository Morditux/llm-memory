package view

import (
	"fmt"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/widget"

	"github.com/Morditux/llm-memory/gui/internal/core"
	"github.com/Morditux/llm-memory/internal/hygiene"
)

func (w *MainWindow) buildHygienePane() fyne.CanvasObject {
	w.hygieneBox = container.NewVBox()
	w.hygienePane = container.NewVScroll(w.hygieneBox)
	w.hygienePane.Hide()
	return w.hygienePane
}

func (w *MainWindow) toggleHygiene() {
	w.setHygieneMode(!w.hygieneActive)
}

func (w *MainWindow) setHygieneMode(active bool) {
	w.hygieneActive = active
	w.ctrl.SetHygieneActive(active)
	if active {
		w.memoriesPane.Hide()
		w.hygienePane.Show()
		w.hygieneBtn.Importance = widget.HighImportance
		w.hygieneBtn.Refresh()
		w.loadHygiene()
	} else {
		w.hygienePane.Hide()
		w.memoriesPane.Show()
		w.hygieneBtn.Importance = widget.MediumImportance
		w.hygieneBtn.Refresh()
	}
}

func (w *MainWindow) loadHygiene() {
	go func() { _ = w.ctrl.LoadHygiene(w.ctx) }()
}

func (w *MainWindow) setHygiene(v core.HygieneView) {
	w.hygieneBox.Objects = nil
	switch v.State {
	case core.HygieneLoading:
		lbl := widget.NewLabel("Analyzing memory hygiene…")
		lbl.Importance = widget.LowImportance
		w.hygieneBox.Add(lbl)
	case core.HygieneFailed:
		lbl := widget.NewLabel("Hygiene review failed: " + v.Err)
		lbl.Importance = widget.DangerImportance
		lbl.Wrapping = fyne.TextWrapWord
		w.hygieneBox.Add(lbl)
	case core.HygieneReady:
		w.renderHygieneReport(v.Report)
	}
	w.hygieneBox.Refresh()
}

func (w *MainWindow) renderHygieneReport(rep hygiene.Report) {
	if rep.IssueCount > 0 {
		w.hygieneBtn.SetText(fmt.Sprintf("Hygiene (%d)", rep.IssueCount))
	} else {
		w.hygieneBtn.SetText("Hygiene")
	}

	scope := rep.Namespace
	if scope == "" {
		scope = AllNamespaces
	}
	meta := fmt.Sprintf("%d active · %d issue(s)", rep.ActiveCount, rep.IssueCount)
	if rep.SemanticModel != "" {
		meta += " · semantic: " + rep.SemanticModel
	}
	if rep.UnindexedCount > 0 {
		meta += fmt.Sprintf(" · %d unindexed", rep.UnindexedCount)
	}

	hdrTitle := widget.NewLabelWithStyle("Hygiene Review · "+scope, fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
	hdrMeta := widget.NewLabel(meta)
	hdrMeta.Importance = widget.LowImportance
	refreshBtn := widget.NewButton("Refresh", w.loadHygiene)
	backBtn := widget.NewButton("← Memories", func() { w.setHygieneMode(false) })
	header := container.NewBorder(nil, nil, nil, container.NewHBox(refreshBtn, backBtn),
		container.NewVBox(hdrTitle, hdrMeta))
	w.hygieneBox.Add(header)
	w.hygieneBox.Add(widget.NewSeparator())

	// Probable duplicates
	dupTitle := fmt.Sprintf("Probable duplicates (%d)", len(rep.Duplicates))
	if rep.DuplicatesTruncated > 0 {
		dupTitle = fmt.Sprintf("Probable duplicates (%d+%d)", len(rep.Duplicates), rep.DuplicatesTruncated)
	}
	w.hygieneBox.Add(sectionHeading(dupTitle))
	if len(rep.Duplicates) == 0 {
		w.hygieneBox.Add(mutedLabel("No probable duplicates detected."))
	} else {
		for _, p := range rep.Duplicates {
			pair := p
			metaLbl := mutedLabel(fmt.Sprintf("%s · %.0f%% %s", pair.Namespace, pair.Similarity*100, pair.Method))
			keepA := widget.NewButton(fmt.Sprintf("Keep #%d (supersede #%d)", pair.A.ID, pair.B.ID), func() {
				go func() { _ = w.ctrl.Supersede(w.ctx, pair.A.ID, pair.B.ID) }()
			})
			keepA.Importance = widget.HighImportance
			keepB := widget.NewButton(fmt.Sprintf("Keep #%d (supersede #%d)", pair.B.ID, pair.A.ID), func() {
				go func() { _ = w.ctrl.Supersede(w.ctx, pair.B.ID, pair.A.ID) }()
			})
			card := widget.NewCard("", "", container.NewVBox(
				metaLbl,
				w.hygieneRefRow(pair.A),
				w.hygieneRefRow(pair.B),
				container.NewHBox(keepA, keepB),
			))
			w.hygieneBox.Add(card)
		}
	}

	// Stale handoffs
	w.hygieneBox.Add(sectionHeading(fmt.Sprintf("Stale handoffs (%d)", len(rep.StaleHandoffs))))
	if len(rep.StaleHandoffs) == 0 {
		w.hygieneBox.Add(mutedLabel("No stale handoffs."))
	} else {
		for _, h := range rep.StaleHandoffs {
			item := h
			reasons := strings.Join(item.Reasons, "; ")
			archiveBtn := widget.NewButton(fmt.Sprintf("Archive #%d", item.Memory.ID), func() {
				go func() { _ = w.ctrl.Archive(w.ctx, item.Memory.ID) }()
			})
			archiveBtn.Importance = widget.DangerImportance
			w.hygieneBox.Add(widget.NewCard("", "", container.NewVBox(
				mutedLabel(fmt.Sprintf("%s · %dd old · %s", item.Namespace, item.AgeDays, reasons)),
				w.hygieneRefRow(item.Memory),
				container.NewHBox(archiveBtn),
			)))
		}
	}

	// Stale tasks
	w.hygieneBox.Add(sectionHeading(fmt.Sprintf("Stale tasks (%d)", len(rep.StaleTasks))))
	if len(rep.StaleTasks) == 0 {
		w.hygieneBox.Add(mutedLabel("No stale tasks."))
	} else {
		for _, tk := range rep.StaleTasks {
			item := tk
			archiveBtn := widget.NewButton(fmt.Sprintf("Archive #%d", item.Memory.ID), func() {
				go func() { _ = w.ctrl.Archive(w.ctx, item.Memory.ID) }()
			})
			archiveBtn.Importance = widget.DangerImportance
			w.hygieneBox.Add(widget.NewCard("", "", container.NewVBox(
				mutedLabel(fmt.Sprintf("%s · %dd unchanged", item.Namespace, item.AgeDays)),
				w.hygieneRefRow(item.Memory),
				container.NewHBox(archiveBtn),
			)))
		}
	}

	// Broken dependencies
	w.hygieneBox.Add(sectionHeading(fmt.Sprintf("Broken dependencies (%d)", len(rep.BrokenDependencies))))
	if len(rep.BrokenDependencies) == 0 {
		w.hygieneBox.Add(mutedLabel("No broken dependencies."))
	} else {
		for _, d := range rep.BrokenDependencies {
			dep := d
			status := "archived"
			if dep.TargetExpired && !dep.TargetArchived {
				status = "expired"
			}
			replID := int64(0)
			for _, rid := range dep.ReplacedByIDs {
				if rid != dep.SourceID {
					replID = rid
					break
				}
			}
			srcBtn := widget.NewButton(fmt.Sprintf("#%d", dep.SourceID), func() { w.loadDetail(dep.SourceID) })
			dstBtn := widget.NewButton(fmt.Sprintf("#%d", dep.TargetID), func() { w.loadDetail(dep.TargetID) })
			desc := widget.NewLabel(fmt.Sprintf("%s depends_on %s (%s)", dep.SourceTitle, dep.TargetTitle, status))
			desc.Wrapping = fyne.TextWrapWord

			actions := container.NewHBox()
			if replID > 0 {
				repointBtn := widget.NewButton(fmt.Sprintf("Repoint → #%d", replID), func() {
					go func() { _ = w.ctrl.RepointDependency(w.ctx, dep.SourceID, dep.TargetID, replID) }()
				})
				repointBtn.Importance = widget.HighImportance
				actions.Add(repointBtn)
			}
			unlinkBtn := widget.NewButton("Unlink", func() {
				go func() { _ = w.ctrl.UnlinkDependency(w.ctx, dep.SourceID, dep.TargetID) }()
			})
			archiveBtn := widget.NewButton(fmt.Sprintf("Archive #%d", dep.SourceID), func() {
				go func() { _ = w.ctrl.Archive(w.ctx, dep.SourceID) }()
			})
			archiveBtn.Importance = widget.DangerImportance
			actions.Add(unlinkBtn)
			actions.Add(archiveBtn)

			w.hygieneBox.Add(widget.NewCard("", "", container.NewVBox(
				mutedLabel(dep.SourceNamespace),
				container.NewHBox(srcBtn, widget.NewLabel("→"), dstBtn),
				desc,
				actions,
			)))
		}
	}

	// Briefing budget
	w.hygieneBox.Add(sectionHeading(fmt.Sprintf("Briefing budget (%d)", len(rep.Budget))))
	if len(rep.Budget) == 0 {
		w.hygieneBox.Add(mutedLabel("No active namespaces."))
	} else {
		for _, b := range rep.Budget {
			item := b
			bar := widget.NewProgressBar()
			bar.Min, bar.Max = 0, 100
			bar.SetValue(float64(min(100, max(0, item.UsagePercent))))
			line := fmt.Sprintf("%s — %d / %d chars (%d%%)", item.Namespace, item.UsedChars, item.MaxChars, item.UsagePercent)
			info := fmt.Sprintf("%d essential (%d chars) · %d omitted", item.EssentialCount, item.EssentialChars, item.OmittedCount)
			body := container.NewVBox(
				widget.NewLabelWithStyle(line, fyne.TextAlignLeading, fyne.TextStyle{Bold: true}),
				bar,
				mutedLabel(info),
			)
			if len(item.HeavyMemories) > 0 {
				heavyRow := container.NewHBox(mutedLabel("Heavy:"))
				for _, hm := range item.HeavyMemories {
					id := hm.ID
					btn := widget.NewButton(fmt.Sprintf("#%d (%dc)", hm.ID, hm.Chars), func() { w.loadDetail(id) })
					heavyRow.Add(btn)
				}
				body.Add(heavyRow)
			}
			w.hygieneBox.Add(widget.NewCard("", "", body))
		}
	}
}

func (w *MainWindow) hygieneRefRow(r hygiene.MemoryRef) fyne.CanvasObject {
	idBtn := widget.NewButton(fmt.Sprintf("#%d", r.ID), func() { w.loadDetail(r.ID) })
	title := strings.TrimSpace(r.Title)
	if title == "" {
		title = "(untitled)"
	}
	lbl := widget.NewLabel(fmt.Sprintf("[%s] %s", r.Kind, title))
	lbl.Wrapping = fyne.TextWrapWord
	box := container.NewVBox(container.NewBorder(nil, nil, idBtn, nil, lbl))
	if r.Snippet != "" {
		snip := widget.NewLabel(r.Snippet)
		snip.Importance = widget.LowImportance
		snip.Wrapping = fyne.TextWrapWord
		box.Add(snip)
	}
	return box
}

func sectionHeading(text string) *widget.Label {
	return widget.NewLabelWithStyle(text, fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
}

package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/Morditux/llm-memory/internal/briefing"
	"github.com/Morditux/llm-memory/internal/config"
	"github.com/Morditux/llm-memory/internal/hygiene"
	"github.com/Morditux/llm-memory/internal/store"
)

func (a app) cmdReview(ctx context.Context, args []string) error {
	fs := a.newFlagSet("review")
	flags := config.Register(fs)
	staleDays := fs.Int("stale-days", hygiene.DefaultStaleDays, "days without update before a handoff or task_state is flagged (-1 disables age checks)")
	minSim := fs.Float64("min-similarity", hygiene.DefaultMinSimilarity, "minimum semantic cosine similarity for duplicate detection (0..1)")
	minLex := fs.Float64("min-lexical", hygiene.DefaultMinLexical, "minimum lexical similarity for duplicate detection (0..1)")
	maxChars := fs.Int("max-chars", briefing.DefaultMaxChars, "briefing character budget to evaluate")
	maxDups := fs.Int("max-duplicates", hygiene.DefaultMaxDuplicates, "maximum duplicate pairs to report")
	asJSON := fs.Bool("json", false, "output as JSON")
	interactive := fs.Bool("interactive", false, "interactively triage actionable findings")
	if _, err := parse(fs, args, 0, 0); err != nil {
		return err
	}
	if *interactive && *asJSON {
		fmt.Fprintln(a.stderr, "--interactive cannot be combined with --json")
		return errUsage
	}
	st, cfg, err := a.openStore(ctx, flags)
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()

	embedModel := ""
	if cfg.Embed.Enabled() {
		embedModel = cfg.Embed.Model
	}
	rep, err := hygiene.Analyze(ctx, st, hygiene.Options{
		Namespace:     namespaceFilter(fs, cfg),
		StaleDays:     *staleDays,
		MinSimilarity: *minSim,
		MinLexical:    *minLex,
		MaxChars:      *maxChars,
		EmbedModel:    embedModel,
		MaxDuplicates: *maxDups,
	})
	if err != nil {
		return err
	}
	if *interactive {
		return runReviewTriage(ctx, st, rep, a.stdin, a.stdout)
	}
	if *asJSON {
		return writeJSON(a.stdout, rep)
	}
	_, err = fmt.Fprint(a.stdout, hygiene.FormatMarkdown(rep))
	return err
}

type triageStats struct {
	superseded int
	archived   int
	unlinked   int
	repointed  int
	skipped    int
}

func (t triageStats) summary() string {
	return fmt.Sprintf("Triage complete: %d superseded, %d archived, %d unlinked, %d repointed, %d skipped.\n",
		t.superseded, t.archived, t.unlinked, t.repointed, t.skipped)
}

func runReviewTriage(ctx context.Context, st *store.Store, rep hygiene.Report, in io.Reader, out io.Writer) error {
	total := len(rep.Duplicates) + len(rep.StaleHandoffs) + len(rep.StaleTasks) + len(rep.BrokenDependencies)
	if total == 0 {
		_, err := fmt.Fprintln(out, "No actionable hygiene issues to triage.")
		return err
	}

	sc := bufio.NewScanner(in)
	var stats triageStats
	quit := false

	prompt := func(label string, allowed ...string) (string, bool) {
		ok := make(map[string]bool, len(allowed))
		for _, a := range allowed {
			ok[a] = true
		}
		for {
			_, _ = fmt.Fprintf(out, "%s [s]: ", label)
			if !sc.Scan() {
				_, _ = fmt.Fprintln(out)
				return "q", false
			}
			ans := strings.ToLower(strings.TrimSpace(sc.Text()))
			if ans == "" {
				return "s", true
			}
			if ok[ans] {
				return ans, true
			}
			_, _ = fmt.Fprintf(out, "Invalid choice %q (expected one of %s).\n", ans, strings.Join(allowed, ", "))
		}
	}

	isActive := func(id int64) bool {
		m, err := st.Get(ctx, id)
		return err == nil && !m.Archived()
	}

	formatRef := func(r hygiene.MemoryRef) string {
		title := strings.TrimSpace(r.Title)
		if title == "" {
			title = "(untitled)"
		}
		if r.Snippet != "" {
			return fmt.Sprintf("#%d [%s] %s — %s", r.ID, r.Kind, title, r.Snippet)
		}
		return fmt.Sprintf("#%d [%s] %s", r.ID, r.Kind, title)
	}

	_, _ = fmt.Fprintf(out, "Interactive hygiene triage (%d actionable item(s)).\n\n", total)

	for i, p := range rep.Duplicates {
		if quit {
			break
		}
		if !isActive(p.A.ID) || !isActive(p.B.ID) {
			continue
		}
		_, _ = fmt.Fprintf(out, "[Duplicate %d/%d · %s · %.0f%% %s]\n  A: %s\n  B: %s\n",
			i+1, len(rep.Duplicates), p.Namespace, p.Similarity*100, p.Method, formatRef(p.A), formatRef(p.B))
		ans, more := prompt("Action [a=keep A (supersede B), b=keep B (supersede A), s=skip, q=quit]", "a", "b", "s", "q")
		switch ans {
		case "a":
			if _, err := st.Supersede(ctx, p.A.ID, p.B.ID, "cli"); err != nil {
				return err
			}
			_, _ = fmt.Fprintf(out, "  -> Kept #%d, archived #%d as superseded.\n\n", p.A.ID, p.B.ID)
			stats.superseded++
		case "b":
			if _, err := st.Supersede(ctx, p.B.ID, p.A.ID, "cli"); err != nil {
				return err
			}
			_, _ = fmt.Fprintf(out, "  -> Kept #%d, archived #%d as superseded.\n\n", p.B.ID, p.A.ID)
			stats.superseded++
		case "q":
			quit = true
		default:
			_, _ = fmt.Fprintln(out, "  -> Skipped.")
			stats.skipped++
		}
		if !more {
			quit = true
		}
	}

	for i, h := range rep.StaleHandoffs {
		if quit {
			break
		}
		if !isActive(h.Memory.ID) {
			continue
		}
		reasons := strings.Join(h.Reasons, "; ")
		_, _ = fmt.Fprintf(out, "[Stale handoff %d/%d · %s · %dd old]\n  %s\n  Reasons: %s\n",
			i+1, len(rep.StaleHandoffs), h.Namespace, h.AgeDays, formatRef(h.Memory), reasons)
		ans, more := prompt("Action [a=archive, s=skip, q=quit]", "a", "s", "q")
		switch ans {
		case "a":
			if _, err := st.Archive(ctx, h.Memory.ID, "cli", "archived during review triage (stale handoff)"); err != nil {
				return err
			}
			_, _ = fmt.Fprintf(out, "  -> Archived #%d.\n\n", h.Memory.ID)
			stats.archived++
		case "q":
			quit = true
		default:
			_, _ = fmt.Fprintln(out, "  -> Skipped.")
			stats.skipped++
		}
		if !more {
			quit = true
		}
	}

	for i, tk := range rep.StaleTasks {
		if quit {
			break
		}
		if !isActive(tk.Memory.ID) {
			continue
		}
		_, _ = fmt.Fprintf(out, "[Stale task %d/%d · %s · %dd old]\n  %s\n",
			i+1, len(rep.StaleTasks), tk.Namespace, tk.AgeDays, formatRef(tk.Memory))
		ans, more := prompt("Action [a=archive, s=skip, q=quit]", "a", "s", "q")
		switch ans {
		case "a":
			if _, err := st.Archive(ctx, tk.Memory.ID, "cli", "archived during review triage (stale task)"); err != nil {
				return err
			}
			_, _ = fmt.Fprintf(out, "  -> Archived #%d.\n\n", tk.Memory.ID)
			stats.archived++
		case "q":
			quit = true
		default:
			_, _ = fmt.Fprintln(out, "  -> Skipped.")
			stats.skipped++
		}
		if !more {
			quit = true
		}
	}

	for i, d := range rep.BrokenDependencies {
		if quit {
			break
		}
		if !isActive(d.SourceID) {
			continue
		}
		status := "archived"
		if d.TargetExpired && !d.TargetArchived {
			status = "expired"
		}
		replID := int64(0)
		for _, rid := range d.ReplacedByIDs {
			if rid != d.SourceID {
				replID = rid
				break
			}
		}
		_, _ = fmt.Fprintf(out, "[Broken dependency %d/%d · %s]\n  #%d (%s) depends_on #%d (%s, %s)\n",
			i+1, len(rep.BrokenDependencies), d.SourceNamespace, d.SourceID, d.SourceTitle, d.TargetID, d.TargetTitle, status)
		var (
			ans  string
			more bool
		)
		if replID > 0 {
			_, _ = fmt.Fprintf(out, "  Suggested replacement: #%d\n", replID)
			ans, more = prompt(fmt.Sprintf("Action [r=repoint to #%d, u=unlink, a=archive source, s=skip, q=quit]", replID), "r", "u", "a", "s", "q")
		} else {
			ans, more = prompt("Action [u=unlink, a=archive source, s=skip, q=quit]", "u", "a", "s", "q")
		}
		switch ans {
		case "r":
			if err := st.AddLink(ctx, d.SourceID, replID, store.LinkDependsOn, "cli"); err != nil {
				return err
			}
			if err := st.RemoveLink(ctx, d.SourceID, d.TargetID, store.LinkDependsOn, "cli"); err != nil {
				return err
			}
			_, _ = fmt.Fprintf(out, "  -> Repointed #%d depends_on #%d -> #%d.\n\n", d.SourceID, d.TargetID, replID)
			stats.repointed++
		case "u":
			if err := st.RemoveLink(ctx, d.SourceID, d.TargetID, store.LinkDependsOn, "cli"); err != nil {
				return err
			}
			_, _ = fmt.Fprintf(out, "  -> Removed depends_on link #%d -> #%d.\n\n", d.SourceID, d.TargetID)
			stats.unlinked++
		case "a":
			if _, err := st.Archive(ctx, d.SourceID, "cli", "archived during review triage (broken dependency)"); err != nil {
				return err
			}
			_, _ = fmt.Fprintf(out, "  -> Archived #%d.\n\n", d.SourceID)
			stats.archived++
		case "q":
			quit = true
		default:
			_, _ = fmt.Fprintln(out, "  -> Skipped.")
			stats.skipped++
		}
		if !more {
			quit = true
		}
	}

	if err := sc.Err(); err != nil {
		return err
	}
	_, err := fmt.Fprint(out, stats.summary())
	return err
}

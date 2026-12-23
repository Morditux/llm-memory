package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/Morditux/llm-memory/internal/bootstrap"
	"github.com/Morditux/llm-memory/internal/config"
	"github.com/Morditux/llm-memory/internal/server"
	"github.com/Morditux/llm-memory/internal/store"
)

func (a app) cmdList(ctx context.Context, args []string) error {
	fs := a.newFlagSet("list")
	flags := config.Register(fs)
	var f filterFlags
	registerFilters(fs, &f, 0, "include archived memories")
	if _, err := parse(fs, args, 0, 0); err != nil {
		return err
	}
	st, cfg, err := a.openStore(ctx, flags)
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()
	filter := store.ListFilter{
		Namespace: namespaceFilter(fs, cfg),
		Kinds:     parseKinds(f.kinds),
		Tags:      parseTags(f.tags),
		Limit:     f.limit,
	}
	if f.archived {
		filter.Archived = store.IncludeArchived
	}
	ms, err := st.List(ctx, filter)
	if err != nil {
		return err
	}
	if f.asJSON {
		return writeJSON(a.stdout, ms)
	}
	if len(ms) == 0 {
		fmt.Fprintln(a.stdout, "No memories.")
		return nil
	}
	tw := tabwriter.NewWriter(a.stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tNAMESPACE\tKIND\tTITLE / CONTENT\tSOURCE\tUPDATED (UTC)")
	for _, m := range ms {
		fmt.Fprintf(tw, "%d\t%s\t%s\t%s\t%s\t%s\n", m.ID, m.Namespace, kindLabel(m), summary(m), m.Source, m.UpdatedAt.Format(cliDate))
	}
	return tw.Flush()
}

// ---- show -------------------------------------------------------------------

func (a app) cmdShow(ctx context.Context, args []string) error {
	fs := a.newFlagSet("show")
	flags := config.Register(fs)
	asJSON := fs.Bool("json", false, "output as JSON")
	pos, err := parse(fs, args, 1, 1)
	if err != nil {
		return err
	}
	id, err := parseID(pos[0])
	if err != nil {
		return err
	}
	st, _, err := a.openStore(ctx, flags)
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()
	m, err := st.Get(ctx, id)
	if err != nil {
		return err
	}
	hs, err := st.History(ctx, id)
	if err != nil {
		return err
	}
	links, err := st.Links(ctx, id)
	if err != nil {
		return err
	}
	if *asJSON {
		return writeJSON(a.stdout, struct {
			Memory  store.Memory         `json:"memory"`
			History []store.HistoryEntry `json:"history"`
			Links   []store.LinkView     `json:"links,omitempty"`
		}{Memory: m, History: hs, Links: links})
	}
	w := a.stdout
	fmt.Fprintf(w, "#%d  %s  [%s]\n", m.ID, m.Namespace, kindLabel(m))
	if m.Title != "" {
		fmt.Fprintf(w, "Title:      %s\n", m.Title)
	}
	if len(m.Tags) > 0 {
		fmt.Fprintf(w, "Tags:       %s\n", strings.Join(m.Tags, " "))
	}
	fmt.Fprintf(w, "Importance: %d\n", m.Importance)
	fmt.Fprintf(w, "Created:    %s by %s\n", m.CreatedAt.Format(cliDate), m.Source)
	fmt.Fprintf(w, "Updated:    %s by %s\n", m.UpdatedAt.Format(cliDate), m.UpdatedBy)
	if m.ArchivedAt != nil {
		fmt.Fprintf(w, "Archived:   %s (restore with: llm-memory restore %d)\n", m.ArchivedAt.Format(cliDate), m.ID)
	}
	if len(links) > 0 {
		fmt.Fprintln(w, "Links:")
		for _, l := range links {
			dir := "->"
			if l.Direction == "incoming" {
				dir = "<-"
			}
			arch := ""
			if l.Archived {
				arch = " (archived)"
			}
			title := ""
			if l.Title != "" {
				title = " " + l.Title
			}
			fmt.Fprintf(w, "  %s %-10s #%d [%s]%s%s\n", dir, l.Kind, l.ID, l.MemoryKind, title, arch)
		}
	}
	fmt.Fprintf(w, "\n%s\n\nHistory:\n", m.Content)
	for _, h := range hs {
		snap, reason, err := h.Decode()
		if err != nil {
			return err
		}
		line := fmt.Sprintf("  %s  %-7s  by %s", h.ChangedAt.Format(cliDate), h.Action, h.ChangedBy)
		if reason != "" {
			line += " — " + reason
		}
		if h.Action == store.ActionCreate || h.Action == store.ActionUpdate {
			line += "\n      " + summary(snap)
		}
		fmt.Fprintln(w, line)
	}
	return nil
}

// ---- search -----------------------------------------------------------------

type gitFlags struct {
	commit string
	files  []string
}

func (g *gitFlags) register(fs *flag.FlagSet) {
	fs.StringVar(&g.commit, "git-commit", "", "HEAD or a full Git commit ID")
	fs.Func("git-file", "repository-relative file path (repeatable)", func(file string) error { g.files = append(g.files, file); return nil })
}

func (a app) cmdSearch(ctx context.Context, args []string) error {
	fs := a.newFlagSet("search")
	var git gitFlags
	git.register(fs)
	explain := fs.Bool("explain", false, "show ranking signals and scores")
	flags := config.Register(fs)
	var f filterFlags
	registerFilters(fs, &f, store.DefaultSearchLimit, "also search archived memories")
	pos, err := parse(fs, args, 0, -1)
	if err != nil {
		return err
	}
	st, cfg, err := a.openStore(ctx, flags)
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()
	var engine server.Searcher = st
	logger := slog.New(slog.NewTextHandler(a.stderr, &slog.HandlerOptions{Level: cfg.LogLevel}))
	if e, err := bootstrap.NewEngine(st, cfg, logger); err != nil {
		return err
	} else if e != nil {
		engine = e
	}
	refs, err := cfg.GitProject(a.env).References(ctx, cfg.Namespace, git.commit, git.files)
	if err != nil {
		return err
	}
	res, err := engine.Search(ctx, store.SearchQuery{
		Query:           strings.Join(pos, " "),
		Namespace:       namespaceFilter(fs, cfg),
		Kinds:           parseKinds(f.kinds),
		Tags:            append(parseTags(f.tags), refs...),
		IncludeArchived: f.archived,
		Limit:           f.limit,
	})
	if err != nil {
		return err
	}
	var details []server.Explanation
	if *explain {
		details = server.Explain(res)
		if f.asJSON {
			return writeJSON(a.stdout, details)
		}
	}
	if f.asJSON {
		return writeJSON(a.stdout, res)
	}
	if len(res) == 0 {
		fmt.Fprintln(a.stdout, "No results.")
		return nil
	}
	for i, r := range res {
		title := r.Title
		if title != "" {
			title = " " + title
		}
		fmt.Fprintf(a.stdout, "#%d  %s  [%s]%s  (%s, %s)\n    %s\n",
			r.ID, r.Namespace, kindLabel(r.Memory), title, r.Source, r.UpdatedAt.Format(cliDate), r.Snippet)
		if *explain {
			d := details[i]
			fmt.Fprintf(a.stdout, "    rank=%d method=%s importance=%d", d.Rank, d.Method, d.Importance)
			if d.Scoring != "" {
				fmt.Fprintf(a.stdout, " scoring=%s score=%.6g", d.Scoring, d.Score)
			}
			if d.LexicalRank > 0 {
				fmt.Fprintf(a.stdout, " lexical_rank=%d", d.LexicalRank)
			}
			if d.SemanticRank > 0 {
				fmt.Fprintf(a.stdout, " semantic_rank=%d cosine=%.4f", d.SemanticRank, d.Cosine)
			}
			fmt.Fprintln(a.stdout)
		}
	}
	return nil
}

// ---- restore ----------------------------------------------------------------

func (a app) cmdRestore(ctx context.Context, args []string) error {
	fs := a.newFlagSet("restore")
	flags := config.Register(fs)
	pos, err := parse(fs, args, 1, 1)
	if err != nil {
		return err
	}
	id, err := parseID(pos[0])
	if err != nil {
		return err
	}
	st, _, err := a.openStore(ctx, flags)
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()
	m, err := st.Restore(ctx, id, cliSource)
	if err != nil {
		return err
	}
	fmt.Fprintf(a.stdout, "Restored #%d (%s, %s): %s\n", m.ID, m.Namespace, m.Kind, summary(m))
	return nil
}

// ---- purge ------------------------------------------------------------------

func (a app) cmdPurge(ctx context.Context, args []string) error {
	fs := a.newFlagSet("purge")
	flags := config.Register(fs)
	before := fs.String("archived-before", "", "delete memories archived before this date (YYYY-MM-DD, UTC, or RFC 3339)")
	yes := fs.Bool("yes", false, "do not ask for confirmation")
	if _, err := parse(fs, args, 0, 0); err != nil {
		return err
	}
	if *before == "" {
		fmt.Fprintln(a.stderr, "purge requires --archived-before")
		return errUsage
	}
	t, err := parseDate(*before)
	if err != nil {
		return err
	}
	st, _, err := a.openStore(ctx, flags)
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()
	n, err := st.CountArchivedBefore(ctx, t)
	if err != nil {
		return err
	}
	if n == 0 {
		fmt.Fprintf(a.stdout, "No memory archived before %s.\n", t.UTC().Format(cliDate))
		return nil
	}
	if !*yes {
		fmt.Fprintf(a.stdout, "Permanently delete %d archived memor%s and their history? [y/N] ", n, plural(n, "y", "ies"))
		answer, _ := bufio.NewReader(a.stdin).ReadString('\n')
		if ans := strings.ToLower(strings.TrimSpace(answer)); ans != "y" && ans != "yes" {
			fmt.Fprintln(a.stdout, "Aborted.")
			return nil
		}
	}
	deleted, err := st.Purge(ctx, t)
	if err != nil {
		return err
	}
	fmt.Fprintf(a.stdout, "Deleted %d memor%s.\n", deleted, plural(deleted, "y", "ies"))
	return nil
}

// ---- remember / forget / handoff -------------------------------------------

func (a app) cmdRemember(ctx context.Context, args []string) error {
	fs := a.newFlagSet("remember")
	var git gitFlags
	git.register(fs)
	flags := config.Register(fs)
	kind := fs.String("kind", "", "memory kind: "+writableKindNames())
	title := fs.String("title", "", "one-line summary")
	tags := fs.String("tag", "", "comma-separated tags")
	importance := fs.Int("importance", store.DefaultImportance, "1 (low), 2 (normal), 3 (essential)")
	supersedes := fs.String("supersedes", "", "comma-separated IDs to archive")
	expiresIn := fs.String("expires-in", "", "optional TTL duration (e.g. 24h, 7d)")
	asJSON := fs.Bool("json", false, "output as JSON")
	pos, err := parse(fs, args, 1, -1)
	if err != nil {
		return err
	}
	if strings.TrimSpace(*kind) == "" {
		fmt.Fprintln(a.stderr, "remember requires --kind")
		return errUsage
	}
	if store.Kind(*kind) == store.KindHandoff {
		return errors.New("use `llm-memory handoff` for handoffs")
	}
	exp, err := parseCLIExpiration(*expiresIn)
	if err != nil {
		return err
	}
	supIDs, err := parseIDList(*supersedes)
	if err != nil {
		return err
	}
	content, err := readPositionalOrStdin(pos, a.stdin)
	if err != nil {
		return err
	}
	st, cfg, err := a.openStore(ctx, flags)
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()
	refs, err := cfg.GitProject(a.env).References(ctx, cfg.Namespace, git.commit, git.files)
	if err != nil {
		return err
	}
	m, archived, err := st.CreateDetailed(ctx, store.NewMemory{
		Namespace:  cfg.Namespace,
		Kind:       store.Kind(*kind),
		Title:      *title,
		Content:    content,
		Tags:       append(parseTags(*tags), refs...),
		Importance: *importance,
		Source:     cliActor(cfg),
		Supersedes: supIDs,
		ExpiresAt:  exp,
	})
	if err != nil {
		return err
	}
	if *asJSON {
		return writeJSON(a.stdout, struct {
			Memory     store.Memory `json:"memory"`
			Superseded []int64      `json:"superseded,omitempty"`
		}{Memory: m, Superseded: archived})
	}
	fmt.Fprintf(a.stdout, "Created #%d (%s, %s): %s\n", m.ID, m.Namespace, m.Kind, summary(m))
	return nil
}

func (a app) cmdUpdate(ctx context.Context, args []string) error {
	fs := a.newFlagSet("update")
	flags := config.Register(fs)
	kind := fs.String("kind", "", "new kind: "+writableKindNames())
	title := fs.String("title", "", "new one-line summary (empty string clears)")
	contentFlag := fs.String("content", "", "new content")
	tagsFlag := fs.String("tag", "", "new comma-separated tags (replaces existing)")
	importance := fs.Int("importance", 0, "1 (low), 2 (normal), 3 (essential)")
	expiresIn := fs.String("expires-in", "", "new TTL duration (e.g. 24h, 7d)")
	clearExpires := fs.Bool("clear-expires", false, "remove expiration timestamp")
	addLink := fs.String("add-link", "", "comma-separated links to add (kind:id, e.g. relates_to:5)")
	removeLink := fs.String("remove-link", "", "comma-separated links to remove (kind:id)")
	asJSON := fs.Bool("json", false, "output as JSON")
	pos, err := parse(fs, args, 1, -1)
	if err != nil {
		return err
	}
	id, err := parseID(pos[0])
	if err != nil {
		return err
	}
	var patch store.Patch
	if isSet(fs, "kind") {
		k := store.Kind(*kind)
		if k == store.KindHandoff {
			return errors.New("use `llm-memory handoff` for handoffs")
		}
		patch.Kind = &k
	}
	if isSet(fs, "title") {
		patch.Title = title
	}
	if isSet(fs, "content") {
		patch.Content = contentFlag
	} else if len(pos) > 1 {
		c, err := readPositionalOrStdin(pos[1:], a.stdin)
		if err != nil {
			return err
		}
		patch.Content = &c
	}
	if isSet(fs, "tag") {
		t := parseTags(*tagsFlag)
		patch.Tags = &t
	}
	if isSet(fs, "importance") {
		patch.Importance = importance
	}
	if isSet(fs, "namespace") {
		nsVal := fs.Lookup("namespace").Value.String()
		patch.Namespace = &nsVal
	}
	if *clearExpires {
		patch.ClearExpiresAt = true
	} else if isSet(fs, "expires-in") {
		exp, err := parseCLIExpiration(*expiresIn)
		if err != nil {
			return err
		}
		patch.ExpiresAt = exp
	}
	adds, err := parseLinkSpecs(*addLink)
	if err != nil {
		return err
	}
	rems, err := parseLinkSpecs(*removeLink)
	if err != nil {
		return err
	}

	hasFieldPatch := patch.Content != nil || patch.Title != nil || patch.Tags != nil ||
		patch.Importance != nil || patch.Kind != nil || patch.Namespace != nil ||
		patch.ExpiresAt != nil || patch.ClearExpiresAt
	if !hasFieldPatch && len(adds) == 0 && len(rems) == 0 {
		fmt.Fprintln(a.stderr, "update requires at least one field flag, content argument, or link change")
		return errUsage
	}

	st, cfg, err := a.openStore(ctx, flags)
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()

	if patch.Namespace != nil {
		*patch.Namespace = cfg.Namespace
	}
	var m store.Memory
	if hasFieldPatch {
		m, err = st.Update(ctx, id, patch, cliActor(cfg))
		if err != nil {
			return err
		}
	} else {
		m, err = st.Get(ctx, id)
		if err != nil {
			return err
		}
		if m.Archived() {
			return &store.StateError{ID: id, Msg: "is archived; restore it first (llm-memory restore)"}
		}
	}
	actor := cliActor(cfg)
	for _, l := range adds {
		if err := st.AddLink(ctx, id, l.TargetID, l.Kind, actor); err != nil {
			return err
		}
	}
	for _, l := range rems {
		if err := st.RemoveLink(ctx, id, l.TargetID, l.Kind, actor); err != nil {
			return err
		}
	}
	if len(adds) > 0 || len(rems) > 0 {
		if m, err = st.Get(ctx, id); err != nil {
			return err
		}
	}
	if *asJSON {
		links, err := st.Links(ctx, id)
		if err != nil {
			return err
		}
		return writeJSON(a.stdout, struct {
			Memory store.Memory     `json:"memory"`
			Links  []store.LinkView `json:"links,omitempty"`
		}{Memory: m, Links: links})
	}
	fmt.Fprintf(a.stdout, "Updated #%d (%s, %s): %s\n", m.ID, m.Namespace, m.Kind, summary(m))
	return nil
}

func (a app) cmdForget(ctx context.Context, args []string) error {
	fs := a.newFlagSet("forget")
	flags := config.Register(fs)
	reason := fs.String("reason", "", "why the memory is archived")
	asJSON := fs.Bool("json", false, "output as JSON")
	pos, err := parse(fs, args, 1, -1)
	if err != nil {
		return err
	}
	ids := make([]int64, len(pos))
	for i, p := range pos {
		id, err := parseID(p)
		if err != nil {
			return err
		}
		ids[i] = id
	}
	st, cfg, err := a.openStore(ctx, flags)
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()
	actor := cliActor(cfg)
	archived := make([]store.Memory, 0, len(ids))
	for _, id := range ids {
		m, err := st.Archive(ctx, id, actor, *reason)
		if err != nil {
			return err
		}
		archived = append(archived, m)
	}
	if *asJSON {
		return writeJSON(a.stdout, archived)
	}
	for _, m := range archived {
		fmt.Fprintf(a.stdout, "Archived #%d (%s, %s): %s\n", m.ID, m.Namespace, m.Kind, summary(m))
	}
	return nil
}

func (a app) cmdHandoff(ctx context.Context, args []string) error {
	fs := a.newFlagSet("handoff")
	flags := config.Register(fs)
	next := fs.String("next", "", "comma- or newline-separated next steps")
	questions := fs.String("questions", "", "comma- or newline-separated open questions")
	supersedes := fs.String("supersedes", "", "comma-separated IDs to archive")
	desc := fs.String("description", "", "optional namespace description")
	asJSON := fs.Bool("json", false, "output as JSON")
	pos, err := parse(fs, args, 1, -1)
	if err != nil {
		return err
	}
	supIDs, err := parseIDList(*supersedes)
	if err != nil {
		return err
	}
	rawSummary, err := readPositionalOrStdin(pos, a.stdin)
	if err != nil {
		return err
	}
	sum := strings.TrimSpace(rawSummary)
	if sum == "" {
		return errors.New("summary must not be empty")
	}
	st, cfg, err := a.openStore(ctx, flags)
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()
	title, content := server.FormatHandoff(sum, parseItems(*next), parseItems(*questions))
	m, replaced, err := st.CreateDetailed(ctx, store.NewMemory{
		Namespace:            cfg.Namespace,
		NamespaceDescription: *desc,
		Kind:                 store.KindHandoff,
		Tags:                 cfg.GitProject(a.env).HandoffTags(ctx, cfg.Namespace),
		Title:                title,
		Content:              content,
		Importance:           store.DefaultImportance,
		Source:               cliActor(cfg),
		Supersedes:           supIDs,
	})
	if err != nil {
		return err
	}
	if *asJSON {
		return writeJSON(a.stdout, struct {
			Memory   store.Memory `json:"memory"`
			Replaced []int64      `json:"replaced,omitempty"`
		}{Memory: m, Replaced: replaced})
	}
	fmt.Fprintf(a.stdout, "Handoff #%d (%s): %s\n", m.ID, m.Namespace, summary(m))
	return nil
}

func (a app) cmdNamespace(ctx context.Context, args []string) error {
	if len(args) == 0 {
		fmt.Fprintln(a.stderr, "Usage: llm-memory namespace <list|rename|merge|archive> [args]")
		return errUsage
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "list":
		fs := a.newFlagSet("namespace list")
		flags := config.Register(fs)
		asJSON := fs.Bool("json", false, "output as JSON")
		if _, err := parse(fs, rest, 0, 0); err != nil {
			return err
		}
		st, _, err := a.openStore(ctx, flags)
		if err != nil {
			return err
		}
		defer func() { _ = st.Close() }()
		nss, err := st.ListNamespaces(ctx)
		if err != nil {
			return err
		}
		if *asJSON {
			return writeJSON(a.stdout, nss)
		}
		tw := tabwriter.NewWriter(a.stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "NAME\tACTIVE\tLAST ACTIVITY\tDESCRIPTION")
		for _, n := range nss {
			last := "-"
			if n.LastActivity != nil {
				last = n.LastActivity.Local().Format(cliDate)
			}
			fmt.Fprintf(tw, "%s\t%d\t%s\t%s\n", n.Name, n.ActiveCount, last, n.Description)
		}
		return tw.Flush()
	case "rename":
		fs := a.newFlagSet("namespace rename")
		flags := config.Register(fs)
		pos, err := parse(fs, rest, 2, 2)
		if err != nil {
			return err
		}
		st, cfg, err := a.openStore(ctx, flags)
		if err != nil {
			return err
		}
		defer func() { _ = st.Close() }()
		ns, err := st.RenameNamespace(ctx, pos[0], pos[1], cliActor(cfg))
		if err != nil {
			return err
		}
		fmt.Fprintf(a.stdout, "Renamed namespace %q to %q\n", pos[0], ns)
		return nil
	case "merge":
		fs := a.newFlagSet("namespace merge")
		flags := config.Register(fs)
		pos, err := parse(fs, rest, 2, 2)
		if err != nil {
			return err
		}
		st, cfg, err := a.openStore(ctx, flags)
		if err != nil {
			return err
		}
		defer func() { _ = st.Close() }()
		moved, err := st.MergeNamespace(ctx, pos[0], pos[1], cliActor(cfg))
		if err != nil {
			return err
		}
		fmt.Fprintf(a.stdout, "Merged %q into %q (%d memories moved)\n", pos[0], pos[1], moved)
		return nil
	case "archive":
		fs := a.newFlagSet("namespace archive")
		flags := config.Register(fs)
		reason := fs.String("reason", "", "archive reason recorded in history")
		pos, err := parse(fs, rest, 1, 1)
		if err != nil {
			return err
		}
		st, cfg, err := a.openStore(ctx, flags)
		if err != nil {
			return err
		}
		defer func() { _ = st.Close() }()
		n, err := st.ArchiveNamespace(ctx, pos[0], cliActor(cfg), *reason)
		if err != nil {
			return err
		}
		fmt.Fprintf(a.stdout, "Archived %d memories in namespace %q\n", n, pos[0])
		return nil
	default:
		fmt.Fprintf(a.stderr, "unknown namespace subcommand %q (expected list, rename, merge or archive)\n", sub)
		return errUsage
	}
}

func (a app) cmdGC(ctx context.Context, args []string) error {
	fs := a.newFlagSet("gc")
	flags := config.Register(fs)
	asJSON := fs.Bool("json", false, "output as JSON")
	if _, err := parse(fs, args, 0, 0); err != nil {
		return err
	}
	st, cfg, err := a.openStore(ctx, flags)
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()
	n, err := st.ArchiveExpired(ctx, time.Now().UTC(), cliActor(cfg))
	if err != nil {
		return err
	}
	if *asJSON {
		return writeJSON(a.stdout, map[string]int64{"archived": n})
	}
	fmt.Fprintf(a.stdout, "Archived %d expired memories\n", n)
	return nil
}

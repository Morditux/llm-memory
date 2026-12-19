package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"text/tabwriter"
	"time"

	"github.com/Morditux/llm-memory/internal/bootstrap"
	"github.com/Morditux/llm-memory/internal/config"
	"github.com/Morditux/llm-memory/internal/store"
)

// ---- export / import --------------------------------------------------------

func (a app) cmdExport(ctx context.Context, args []string) error {
	fs := a.newFlagSet("export")
	flags := config.Register(fs)
	withHistory := fs.Bool("history", false, "include the history of each memory")
	outPath := fs.String("o", "", "write to this file instead of stdout")
	version := fs.Int("format-version", store.FormatVersion, "export format version; use 1 for a file that older llm-memory releases can import")
	if _, err := parse(fs, args, 0, 0); err != nil {
		return err
	}
	st, cfg, err := a.openStore(ctx, flags)
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()
	d, err := st.Export(ctx, store.ExportOptions{Namespace: namespaceFilter(fs, cfg), WithHistory: *withHistory, FormatVersion: *version})
	if err != nil {
		return err
	}
	if d.DroppedLinks > 0 {
		fmt.Fprintf(a.stderr, "Note: %d link(s) to memories outside this export were left out.\n", d.DroppedLinks)
	}
	encode := func(w io.Writer) error {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		if err := enc.Encode(d); err != nil {
			return fmt.Errorf("write export: %w", err)
		}
		return nil
	}
	if *outPath == "" {
		return encode(a.stdout)
	}
	// The export may contain personal information: keep it private.
	f, err := os.OpenFile(*outPath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("create %s: %w", *outPath, err)
	}
	if err := encode(f); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("write %s: %w", *outPath, err)
	}
	fmt.Fprintf(a.stderr, "Exported %d memories to %s\n", len(d.Memories), *outPath)
	return nil
}

func (a app) cmdImport(ctx context.Context, args []string) error {
	fs := a.newFlagSet("import")
	flags := config.Register(fs)
	dryRun := fs.Bool("dry-run", false, "check and count without writing")
	merge := fs.Bool("merge", false, "merge a format 2 export by memory uuid (newest version wins, links and history are added) instead of skipping duplicates")
	noContentMatch := fs.Bool("no-content-match", false, "with --merge: do not pair memories of identical content that have different uuids")
	pos, err := parse(fs, args, 1, 1)
	if err != nil {
		return err
	}
	r := a.stdin
	if pos[0] != "-" {
		f, err := os.Open(pos[0])
		if err != nil {
			return fmt.Errorf("open %s: %w", pos[0], err)
		}
		defer func() { _ = f.Close() }()
		r = f
	}
	var d store.Dump
	dec := json.NewDecoder(r)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&d); err != nil {
		return fmt.Errorf("read %s: not a llm-memory export: %w", pos[0], err)
	}
	st, _, err := a.openStore(ctx, flags)
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()
	prefix := ""
	if *dryRun {
		prefix = "Dry run (nothing written): "
	}
	if *merge {
		mr, err := st.Merge(ctx, d, store.MergeOptions{NoContentMatch: *noContentMatch}, *dryRun, cliSource)
		if err != nil {
			return err
		}
		fmt.Fprintf(a.stdout, "%sMerged: %d inserted, %d updated, %d kept local (newer here), %d unchanged, %d namespace(s) created.\n",
			prefix, mr.Inserted, mr.Updated, mr.KeptLocal, mr.Unchanged, mr.NamespacesCreated)
		fmt.Fprintf(a.stdout, "%s%d link(s) added, %d history line(s) added", prefix, mr.LinksAdded, mr.HistoryAdded)
		if mr.TwinsMatched > 0 {
			fmt.Fprintf(a.stdout, ", %d memory(ies) paired by identical content", mr.TwinsMatched)
		}
		fmt.Fprintln(a.stdout, ".")
		for _, c := range mr.Changes {
			fmt.Fprintf(a.stdout, "  #%d %s: %s\n", c.ID, c.Result, c.Title)
		}
		return nil
	}
	rep, err := st.Import(ctx, d, *dryRun, cliSource)
	if err != nil {
		return err
	}
	fmt.Fprintf(a.stdout, "%s%d imported, %d skipped (exact duplicates), %d namespace(s) created.\n",
		prefix, rep.Imported, rep.Skipped, rep.NamespacesCreated)
	if len(d.Links) > 0 {
		fmt.Fprintf(a.stdout, "%s%d link(s) imported, %d skipped.\n", prefix, rep.LinksImported, rep.LinksSkipped)
	}
	return nil
}

// ---- stats ------------------------------------------------------------------

func (a app) cmdStats(ctx context.Context, args []string) error {
	fs := a.newFlagSet("stats")
	flags := config.Register(fs)
	asJSON := fs.Bool("json", false, "output as JSON")
	if _, err := parse(fs, args, 0, 0); err != nil {
		return err
	}
	st, _, err := a.openStore(ctx, flags)
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()
	s, err := st.Stats(ctx)
	if err != nil {
		return err
	}
	if *asJSON {
		return writeJSON(a.stdout, s)
	}
	w := a.stdout
	fmt.Fprintf(w, "Database: %s\nSize:     %s (schema %d)\nMemories: %d active, %d archived\n",
		s.Path, humanBytes(s.FileBytes), s.SchemaVersion, s.Active, s.Archived)
	for _, g := range []struct {
		title string
		rows  []store.Count
	}{{"namespace", s.ByNamespace}, {"kind", s.ByKind}, {"source", s.BySource}} {
		fmt.Fprintf(w, "\nBy %s:\n", g.title)
		if len(g.rows) == 0 {
			fmt.Fprintln(w, "  (none)")
			continue
		}
		tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
		for _, c := range g.rows {
			fmt.Fprintf(tw, "  %s\t%d active\t%d archived\n", c.Key, c.Active, c.Archived)
		}
		if err := tw.Flush(); err != nil {
			return err
		}
	}
	if len(s.Embeddings) > 0 { // semantic search only: v1 output unchanged
		fmt.Fprintln(w, "\nEmbeddings:")
		for _, c := range s.Embeddings {
			fmt.Fprintf(w, "  %s  %d\n", c.Model, c.Count)
		}
	}
	return nil
}

// ---- reindex ----------------------------------------------------------------

func (a app) cmdReindex(ctx context.Context, args []string) error {
	fs := a.newFlagSet("reindex")
	flags := config.Register(fs)
	all := fs.Bool("all", false, "recompute every embedding of the current model, not only the missing ones")
	if _, err := parse(fs, args, 0, 0); err != nil {
		return err
	}
	st, cfg, err := a.openStore(ctx, flags)
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()
	if !cfg.Embed.Enabled() {
		return errors.New("semantic search is not configured: set --embed-provider model2vec or --embed-url and --embed-model")
	}
	logger := slog.New(slog.NewTextHandler(a.stderr, &slog.HandlerOptions{Level: cfg.LogLevel}))
	engine, err := bootstrap.NewEngine(st, cfg, logger)
	if err != nil {
		return err
	}
	total, err := st.CountMissingEmbeddings(ctx, engine.Model())
	if err != nil {
		return err
	}
	if *all {
		if total, err = st.Count(ctx); err != nil {
			return err
		}
	}
	n, err := engine.Reindex(ctx, *all, func(done int) {
		fmt.Fprintf(a.stderr, "  %d/%d\n", done, total)
	})
	if err != nil {
		return fmt.Errorf("reindex stopped after %d memories: %w", n, err)
	}
	fmt.Fprintf(a.stdout, "Indexed %d memor%s with model %s.\n", n, plural(n, "y", "ies"), engine.Model())
	return nil
}

func (a app) cmdBackup(ctx context.Context, args []string) error {
	fs := a.newFlagSet("backup")
	flags := config.Register(fs)
	keep := fs.Int("keep", 0, "keep only the N most recent auto-named backups (0 = keep all)")
	verify := fs.Bool("verify", true, "verify backup integrity after creation")
	asJSON := fs.Bool("json", false, "output as JSON")
	pos, err := parse(fs, args, 0, 1)
	if err != nil {
		return err
	}
	if *keep < 0 {
		fmt.Fprintln(a.stderr, "--keep must be >= 0")
		return errUsage
	}
	st, _, err := a.openStore(ctx, flags)
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()

	autoNamed := len(pos) == 0
	var dest string
	if autoNamed {
		dest = fmt.Sprintf("%s.backup-%s.db", st.Path(), time.Now().UTC().Format("20060102-150405"))
	} else {
		dest = pos[0]
	}

	size, err := st.Backup(ctx, dest)
	if err != nil {
		return err
	}
	absDest, err := filepath.Abs(dest)
	if err != nil {
		absDest = dest
	}

	if *verify {
		bak, err := store.Open(ctx, absDest)
		if err != nil {
			return fmt.Errorf("verify backup open: %w", err)
		}
		checkErr := bak.IntegrityCheck(ctx)
		_ = bak.Close()
		if checkErr != nil {
			return fmt.Errorf("verify backup integrity: %w", checkErr)
		}
	}

	var pruned []string
	if autoNamed && *keep > 0 {
		matches, _ := filepath.Glob(st.Path() + ".backup-*.db")
		sort.Sort(sort.Reverse(sort.StringSlice(matches)))
		if len(matches) > *keep {
			for _, old := range matches[*keep:] {
				if err := os.Remove(old); err == nil {
					pruned = append(pruned, old)
				}
			}
		}
	}

	if *asJSON {
		return writeJSON(a.stdout, struct {
			Path     string   `json:"path"`
			Bytes    int64    `json:"bytes"`
			Verified bool     `json:"verified"`
			Pruned   []string `json:"pruned,omitempty"`
		}{Path: absDest, Bytes: size, Verified: *verify, Pruned: pruned})
	}
	fmt.Fprintf(a.stdout, "backup written to %s (%d bytes", absDest, size)
	if *verify {
		fmt.Fprint(a.stdout, ", verified")
	}
	fmt.Fprintln(a.stdout, ")")
	if len(pruned) > 0 {
		fmt.Fprintf(a.stdout, "pruned %d old backup(s)\n", len(pruned))
	}
	return nil
}

package main

import (
	"context"
	"fmt"

	"github.com/Morditux/llm-memory/internal/briefing"
	"github.com/Morditux/llm-memory/internal/config"
	"github.com/Morditux/llm-memory/internal/hygiene"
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
	if _, err := parse(fs, args, 0, 0); err != nil {
		return err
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
	if *asJSON {
		return writeJSON(a.stdout, rep)
	}
	_, err = fmt.Fprint(a.stdout, hygiene.FormatMarkdown(rep))
	return err
}

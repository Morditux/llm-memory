package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/Morditux/llm-memory/internal/config"
	"github.com/Morditux/llm-memory/internal/store"
)

const (
	cliDate      = "2006-01-02 15:04"
	summaryRunes = 60
)

// filterFlags are shared by list and search.
type filterFlags struct {
	kinds    string
	tags     string
	archived bool
	asJSON   bool
	limit    int
}

func registerFilters(fs *flag.FlagSet, f *filterFlags, defLimit int, archivedHelp string) {
	fs.StringVar(&f.kinds, "kind", "", "comma-separated kinds: "+kindNames())
	fs.StringVar(&f.tags, "tag", "", "comma-separated tags (all must match)")
	fs.BoolVar(&f.archived, "archived", false, archivedHelp)
	fs.BoolVar(&f.asJSON, "json", false, "output as JSON")
	fs.IntVar(&f.limit, "limit", defLimit, "maximum number of rows")
}

func kindNames() string {
	n := make([]string, len(store.Kinds))
	for i, k := range store.Kinds {
		n[i] = string(k)
	}
	return strings.Join(n, ", ")
}

func writableKindNames() string {
	var n []string
	for _, k := range store.Kinds {
		if k != store.KindHandoff {
			n = append(n, string(k))
		}
	}
	return strings.Join(n, ", ")
}

func parseKinds(s string) []store.Kind {
	var out []store.Kind
	for _, k := range strings.Split(s, ",") {
		if k = strings.TrimSpace(k); k != "" {
			out = append(out, store.Kind(k))
		}
	}
	return out
}

func parseTags(s string) []string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	return store.NormalizeTags(strings.Split(s, ","))
}

func parseIDList(s string) ([]int64, error) {
	if strings.TrimSpace(s) == "" {
		return nil, nil
	}
	var ids []int64
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		id, err := parseID(part)
		if err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, nil
}

func parseItems(s string) []string {
	var out []string
	for _, part := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == '\n' }) {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}

func readPositionalOrStdin(pos []string, r io.Reader) (string, error) {
	if len(pos) == 1 && pos[0] == "-" {
		b, err := io.ReadAll(r)
		if err != nil {
			return "", fmt.Errorf("read stdin: %w", err)
		}
		return string(b), nil
	}
	return strings.Join(pos, " "), nil
}

func cliActor(cfg config.Config) string {
	if cfg.Source != "" {
		return cfg.Source
	}
	return cliSource
}

func writeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return fmt.Errorf("encode json: %w", err)
	}
	return nil
}

// namespaceFilter returns the namespace to filter on: only when --namespace
// is given explicitly (the env default is meant for serve and context).
func namespaceFilter(fs *flag.FlagSet, cfg config.Config) string {
	if isSet(fs, "namespace") {
		return cfg.Namespace
	}
	return ""
}

func summary(m store.Memory) string {
	s := m.Title
	if s == "" {
		s = strings.Join(strings.Fields(m.Content), " ")
	}
	if r := []rune(s); len(r) > summaryRunes {
		s = string(r[:summaryRunes-1]) + "…"
	}
	return s
}

func kindLabel(m store.Memory) string {
	if m.Archived() {
		return string(m.Kind) + " (archived)"
	}
	return string(m.Kind)
}

func parseID(s string) (int64, error) {
	id, err := strconv.ParseInt(strings.TrimPrefix(s, "#"), 10, 64)
	if err != nil || id <= 0 {
		return 0, fmt.Errorf("invalid memory id %q", s)
	}
	return id, nil
}

// ---- list -------------------------------------------------------------------

func parseDate(s string) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, nil
	}
	t, err := time.Parse("2006-01-02", s)
	if err != nil {
		return time.Time{}, fmt.Errorf("invalid date %q: use YYYY-MM-DD (UTC) or RFC 3339", s)
	}
	return t, nil
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

func parseLinkSpecs(raw string) ([]store.LinkRef, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	var out []store.LinkRef
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		kindStr, idStr, ok := strings.Cut(part, ":")
		if !ok {
			return nil, fmt.Errorf("invalid link spec %q (expected kind:id, e.g. relates_to:42)", part)
		}
		k := store.LinkKind(strings.TrimSpace(kindStr))
		if !k.Valid() {
			return nil, fmt.Errorf("invalid link kind %q (expected supersedes, relates_to or depends_on)", kindStr)
		}
		id, err := parseID(strings.TrimSpace(idStr))
		if err != nil {
			return nil, err
		}
		out = append(out, store.LinkRef{TargetID: id, Kind: k})
	}
	return out, nil
}

func humanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}

func parseCLIExpiration(s string) (*time.Time, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, nil
	}
	if strings.HasSuffix(s, "d") {
		days, err := strconv.Atoi(strings.TrimSuffix(s, "d"))
		if err != nil || days <= 0 {
			return nil, fmt.Errorf("invalid --expires-in duration %q", s)
		}
		t := time.Now().UTC().Add(time.Duration(days) * 24 * time.Hour)
		return &t, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil || d <= 0 {
		return nil, fmt.Errorf("invalid --expires-in duration %q", s)
	}
	t := time.Now().UTC().Add(d)
	return &t, nil
}

// ---- namespace / gc / doctor / setup / ui ----------------------------------

package server

import (
	"context"
	"fmt"
	"maps"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Morditux/llm-memory/internal/briefing"
	"github.com/Morditux/llm-memory/internal/store"
)

// Only explicit reads count. Keep the signal local to this server, so even
// read-only sessions never need to persist usage data.
type readCounts struct {
	mu     sync.Mutex
	counts map[int64]int
}

func (r *readCounts) record(id int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.counts == nil {
		r.counts = make(map[int64]int)
	}
	r.counts[id] = min(r.counts[id]+1, 6)
}

func (r *readCounts) snapshot() map[int64]int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return maps.Clone(r.counts)
}

type previewOutput struct {
	Briefing        string `json:"briefing"`
	MaxChars        int    `json:"max_chars"`
	UsedChars       int    `json:"used_chars"`
	EstimatedTokens int    `json:"estimated_tokens"`
	Omitted         int    `json:"omitted_by_budget"`
	HandoffStale    bool   `json:"handoff_stale"`
}

func (s *srv) buildContext(ctx context.Context, in GetContextInput) (briefing.Result, error) {
	ns := s.namespace(in.Namespace)
	if in.Since != "" {
		if in.Focus != "" {
			return briefing.Result{}, &store.ValidationError{Field: "since", Msg: "use either since or focus"}
		}
		return s.delta(ctx, in)
	}
	return briefing.BuildDetailed(ctx, s.store, briefing.Options{
		Project:   s.project,
		Namespace: ns, MaxChars: in.MaxChars, MaxTokens: in.MaxTokens, ContextWindow: in.ContextWindow,
		Focus: in.Focus, Searcher: s.search, Reads: s.reads.snapshot(),
	})
}

func (s *srv) previewContext(ctx context.Context, req *mcp.CallToolRequest, in GetContextInput) (*mcp.CallToolResult, previewOutput, error) {
	r, err := s.buildContext(ctx, in)
	if err != nil {
		return nil, previewOutput{}, s.toolError(ctx, req, "preview_context", err)
	}
	return nil, previewOutput{Briefing: r.Text, MaxChars: r.MaxChars, UsedChars: r.UsedChars, EstimatedTokens: r.EstimatedTokens, Omitted: r.OmittedCount, HandoffStale: r.HandoffStale}, nil
}

type changesInput struct {
	Namespace string `json:"namespace,omitempty" jsonschema:"Project namespace. Defaults to the server namespace."`
	Since     string `json:"since" jsonschema:"RFC3339 timestamp, exclusive. For pagination use next_since with next_after_id."`
	AfterID   int64  `json:"after_id,omitempty" jsonschema:"History ID paired with the previous page's next_since."`
	Limit     int    `json:"limit,omitempty" jsonschema:"Page size from 1 to 50. Default 10."`
}

type change struct {
	ID        int64  `json:"id"`
	HistoryID int64  `json:"history_id"`
	Action    string `json:"action"`
	ChangedAt string `json:"changed_at"`
	ChangedBy string `json:"changed_by"`
	Title     string `json:"title,omitempty"`
	Snippet   string `json:"snippet,omitempty"`
}

type changesOutput struct {
	Since       string   `json:"since"`
	Changes     []change `json:"changes"`
	HasMore     bool     `json:"has_more"`
	NextSince   string   `json:"next_since,omitempty"`
	NextAfterID int64    `json:"next_after_id,omitempty"`
}

func (s *srv) changes(ctx context.Context, in changesInput) (changesOutput, error) {
	var out changesOutput
	since, err := time.Parse(time.RFC3339, in.Since)
	if err != nil {
		return out, &store.ValidationError{Field: "since", Msg: "expected an RFC3339 timestamp"}
	}
	out.Since = store.FormatTime(since)
	if in.Limit == 0 {
		in.Limit = 10
	}
	if in.AfterID < 0 || in.Limit < 1 || in.Limit > 50 {
		return out, &store.ValidationError{Field: "page", Msg: "expected nonnegative after_id and limit between 1 and 50"}
	}
	rows, err := s.store.Changes(ctx, s.namespace(in.Namespace), since, in.AfterID, in.Limit+1)
	if err != nil {
		return out, err
	}
	out.HasMore = len(rows) > in.Limit
	rows = rows[:min(len(rows), in.Limit)]
	out.Changes = make([]change, 0, len(rows))
	for _, h := range rows {
		m, _, err := h.Decode()
		if err != nil {
			return out, err
		}
		out.NextSince = store.FormatTime(h.ChangedAt)
		out.NextAfterID = h.ID
		c := change{ID: h.MemoryID, HistoryID: h.ID, Action: string(h.Action), ChangedAt: out.NextSince, ChangedBy: h.ChangedBy, Title: m.Title}
		if h.Action != store.ActionArchive {
			c.Snippet = store.FirstWords(m.Content)
		}
		out.Changes = append(out.Changes, c)
	}
	return out, nil
}

func (s *srv) getChanges(ctx context.Context, req *mcp.CallToolRequest, in changesInput) (*mcp.CallToolResult, changesOutput, error) {
	out, err := s.changes(ctx, in)
	if err != nil {
		return nil, out, s.toolError(ctx, req, "get_changes", err)
	}
	return nil, out, nil
}

func (s *srv) delta(ctx context.Context, in GetContextInput) (briefing.Result, error) {
	limit, err := briefing.Budget(in.MaxChars, in.MaxTokens, in.ContextWindow)
	if err != nil {
		return briefing.Result{}, err
	}
	if limit == 0 {
		limit = briefing.DefaultMaxChars
	}
	out, err := s.changes(ctx, changesInput{Namespace: in.Namespace, Since: in.Since, Limit: 50})
	if err != nil {
		return briefing.Result{}, err
	}
	header := fmt.Sprintf("# Memory changes since %s\n", out.Since)
	if len(out.Changes) == 0 {
		header += "No changes.\n"
	}
	const more = "… Use get_changes with the same since to page through all changes.\n"
	var b strings.Builder
	b.WriteString(header)
	n := utf8.RuneCountInString(header)
	shown := 0
	for i, c := range out.Changes {
		line := fmt.Sprintf("- %s %s #%d %s %s\n", c.ChangedAt, c.Action, c.ID, c.Title, c.Snippet)
		size := utf8.RuneCountInString(line)
		room := limit - n
		if i+1 < len(out.Changes) || out.HasMore {
			room -= utf8.RuneCountInString(more)
		}
		// Every previous line left space for the continuation hint.
		if size > room {
			if room >= 80 {
				b.WriteString(string([]rune(line)[:room-2]) + "…\n")
				n += room
				shown++
			}
			break
		}
		b.WriteString(line)
		n += size
		shown++
	}
	if shown < len(out.Changes) || out.HasMore {
		b.WriteString(more)
		n += utf8.RuneCountInString(more)
	}
	return briefing.Result{Text: b.String(), UsedChars: n, MaxChars: limit, EstimatedTokens: (n + 3) / 4, OmittedCount: len(out.Changes) - shown}, nil
}

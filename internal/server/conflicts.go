package server

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"unicode"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Morditux/llm-memory/internal/store"
)

type conflictsInput struct {
	Namespace string `json:"namespace,omitempty" jsonschema:"Namespace to review. Defaults to the server namespace."`
	Limit     int    `json:"limit,omitempty" jsonschema:"Maximum candidates, 1 to 50. Default 10."`
}

type conflict struct {
	A      int64  `json:"a"`
	B      int64  `json:"b"`
	Reason string `json:"reason"`
	First  string `json:"first"`
	Second string `json:"second"`
}

type conflictsOutput struct {
	Candidates []conflict `json:"candidates"`
}

// Compare each claim with the newest representative of its subject. These
// are review hints, never evidence sufficient to change a stored memory.
func (s *srv) findConflicts(ctx context.Context, req *mcp.CallToolRequest, in conflictsInput) (*mcp.CallToolResult, conflictsOutput, error) {
	out := conflictsOutput{Candidates: []conflict{}}
	if in.Limit == 0 {
		in.Limit = 10
	}
	if in.Limit < 1 || in.Limit > 50 {
		return nil, out, fmt.Errorf("limit must be 1–50")
	}
	ms, err := s.store.List(ctx, store.ListFilter{Namespace: s.namespace(in.Namespace)})
	if err != nil {
		return nil, out, s.toolError(ctx, req, "find_conflicts", err)
	}
	type claim struct {
		memory store.Memory
		value  string
	}
	latest := map[string]claim{}
	for _, m := range ms {
		if m.Kind == store.KindHandoff {
			continue
		}
		// Multiple signals can identify the same pair. Report it only once.
		reported := map[int64]bool{}
		for _, signal := range claimSignals(m) {
			prev, ok := latest[signal.key]
			if !ok {
				latest[signal.key] = claim{m, signal.value}
				continue
			}
			if prev.value == signal.value || reported[prev.memory.ID] {
				continue
			}
			reported[prev.memory.ID] = true
			out.Candidates = append(out.Candidates, conflict{
				A: prev.memory.ID, B: m.ID, Reason: signal.reason,
				First: store.FirstWords(prev.memory.Content), Second: store.FirstWords(m.Content),
			})
			if len(out.Candidates) == in.Limit {
				return nil, out, nil
			}
		}
	}
	return nil, out, nil
}

type signal struct{ key, value, reason string }

func claimSignals(m store.Memory) []signal {
	var signals []signal
	text := strings.Join(strings.Fields(strings.ToLower(m.Content)), " ")
	if i := strings.IndexAny(text, "=:"); i > 0 && i < 80 && i < len(text)-1 && !strings.HasPrefix(text[i+1:], "//") {
		signals = append(signals, signal{"setting:" + strings.TrimSpace(text[:i]), strings.TrimSpace(text[i+1:]), "different values for the same setting"})
	}
	words := strings.FieldsFunc(text, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	polarity := "positive"
	var subject []string
	for _, word := range words {
		switch word {
		case "no", "not", "never", "avoid", "disabled", "false", "pas", "jamais", "sans", "interdit", "désactivé", "non", "off":
			polarity = "negative"
		case "do", "ne", "n", "always", "enabled", "true", "toujours", "activé", "oui", "on":
		default:
			subject = append(subject, word)
		}
	}
	if len(subject) > 0 {
		slices.Sort(subject)
		signals = append(signals, signal{"polarity:" + strings.Join(subject, " "), polarity, "opposite polarity on matching terms"})
	}
	if title := strings.ToLower(strings.TrimSpace(m.Title)); title != "" {
		signals = append(signals, signal{"title:" + title, text, "same title with different content"})
	}
	return signals
}

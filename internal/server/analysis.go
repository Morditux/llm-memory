package server

import (
	"context"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Morditux/llm-memory/internal/store"
)

type Explanation struct {
	Namespace    string  `json:"namespace"`
	ID           int64   `json:"id"`
	Title        string  `json:"title,omitempty"`
	Rank         int     `json:"rank"`
	Method       string  `json:"method"`
	Scoring      string  `json:"scoring,omitempty"`
	LexicalRank  int     `json:"lexical_rank,omitempty"`
	SemanticRank int     `json:"semantic_rank,omitempty"`
	Cosine       float64 `json:"cosine,omitempty"`
	Importance   int     `json:"importance"`
	Score        float64 `json:"score" jsonschema:"Lower ranks first. Weighted BM25 or negative weighted reciprocal rank fusion. Zero for recent results."`
	Snippet      string  `json:"snippet"`
}

type explanations struct {
	Results []Explanation `json:"results"`
}

func (s *srv) explainRecall(ctx context.Context, req *mcp.CallToolRequest, in RecallInput) (*mcp.CallToolResult, explanations, error) {
	hits, err := s.searchHits(ctx, in)
	if err != nil {
		return nil, explanations{}, s.toolError(ctx, req, "explain_recall", err)
	}
	return nil, explanations{Results: Explain(hits)}, nil
}

// Explain formats the same ranking signals for the MCP and CLI clients.
func Explain(hits []store.SearchResult) []Explanation {
	out := make([]Explanation, 0, len(hits))
	for i, r := range hits {
		method := "recent"
		switch {
		case r.SemanticRank > 0 && r.LexicalRank > 0:
			method = "lexical+semantic"
		case r.SemanticRank > 0:
			method = "semantic"
		case r.LexicalRank > 0:
			method = "lexical"
		}
		out = append(out, Explanation{
			Namespace: r.Namespace,
			ID:        r.ID, Title: r.Title, Rank: i + 1, Method: method, Scoring: r.Scoring,
			LexicalRank: r.LexicalRank, SemanticRank: r.SemanticRank, Cosine: r.Cosine,
			Importance: r.Importance, Score: r.Score, Snippet: r.Snippet,
		})
	}
	return out
}

type relatedInput struct {
	ID    int64 `json:"id" jsonschema:"Starting memory ID."`
	Depth int   `json:"depth,omitempty" jsonschema:"Maximum hops, 1 to 5. Default 2."`
	Limit int   `json:"limit,omitempty" jsonschema:"Maximum distinct neighbors, 1 to 50. Default 20."`
}

type neighbor struct {
	Via   int64          `json:"via"`
	Depth int            `json:"depth"`
	Link  store.LinkView `json:"link"`
}

type relatedOutput struct {
	Results   []neighbor `json:"results"`
	Truncated bool       `json:"truncated"`
}

func (s *srv) getRelated(ctx context.Context, req *mcp.CallToolRequest, in relatedInput) (*mcp.CallToolResult, relatedOutput, error) {
	out := relatedOutput{Results: []neighbor{}}
	if in.Depth == 0 {
		in.Depth = 2
	}
	if in.Limit == 0 {
		in.Limit = 20
	}
	if in.Depth < 1 || in.Depth > 5 || in.Limit < 1 || in.Limit > 50 {
		return nil, out, fmt.Errorf("depth must be 1–5 and limit 1–50")
	}
	seen := map[int64]bool{in.ID: true}
	frontier := []int64{in.ID}
	for depth := 1; depth <= in.Depth && len(frontier) > 0; depth++ {
		var next []int64
		for _, id := range frontier {
			links, err := s.store.Links(ctx, id)
			if err != nil {
				return nil, out, s.toolError(ctx, req, "get_related", err)
			}
			for _, l := range links {
				if seen[l.ID] {
					continue
				}
				if len(out.Results) >= in.Limit {
					out.Truncated = true
					return nil, out, nil
				}
				seen[l.ID] = true
				out.Results = append(out.Results, neighbor{Via: id, Depth: depth, Link: l})
				next = append(next, l.ID)
			}
		}
		frontier = next
	}
	return nil, out, nil
}

type mergeInput struct {
	IDs        []int64  `json:"ids" jsonschema:"2 to 50 distinct active memory IDs to archive as superseded."`
	Namespace  string   `json:"namespace,omitempty" jsonschema:"Namespace shared by all sources. Defaults to the server namespace."`
	Kind       string   `json:"kind" jsonschema:"New memory kind, excluding handoff."`
	Content    string   `json:"content" jsonschema:"Your synthesis of the sources, up to 8000 characters. Never secrets."`
	Title      string   `json:"title,omitempty" jsonschema:"Title of the synthesis."`
	Tags       []string `json:"tags,omitempty" jsonschema:"Tags for the new memory."`
	Importance int      `json:"importance,omitempty" jsonschema:"Importance from 1 to 3. Default 2."`
}

func (s *srv) mergeMemories(ctx context.Context, req *mcp.CallToolRequest, in mergeInput) (*mcp.CallToolResult, RememberOutput, error) {
	m, ids, err := s.store.Consolidate(ctx, store.NewMemory{
		Namespace: s.namespace(in.Namespace), Kind: store.Kind(in.Kind), Title: in.Title, Content: in.Content,
		Tags: in.Tags, Importance: in.Importance, Source: s.source(req), Supersedes: in.IDs,
	})
	if err != nil {
		return nil, RememberOutput{}, s.toolError(ctx, req, "merge_memories", err)
	}
	s.logCall(ctx, req, "merge_memories", "id", m.ID, "count", len(ids))
	return nil, RememberOutput{Memory: viewOf(m), Superseded: ids}, nil
}

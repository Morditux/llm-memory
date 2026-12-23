package server

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Morditux/llm-memory/internal/briefing"
	"github.com/Morditux/llm-memory/internal/hygiene"
	"github.com/Morditux/llm-memory/internal/store"
)

const (
	contextResourceURI         = "memory://context"
	contextResourceURITemplate = "memory://context/{namespace}"
)

func (s *srv) registerResourcesAndPrompts(server *mcp.Server) {
	server.AddResource(&mcp.Resource{
		URI:         contextResourceURI,
		Name:        "context",
		Title:       "Session briefing (default namespace)",
		Description: "Markdown briefing for the default namespace.",
		MIMEType:    "text/markdown",
	}, s.readContextResource)

	server.AddResourceTemplate(&mcp.ResourceTemplate{
		URITemplate: contextResourceURITemplate,
		Name:        "namespace_context",
		Title:       "Session briefing by namespace",
		Description: "Markdown briefing for a project namespace.",
		MIMEType:    "text/markdown",
	}, s.readContextResource)

	server.AddPrompt(&mcp.Prompt{
		Name:        "briefing",
		Title:       "Session briefing",
		Description: "Load the shared memory briefing for a project namespace.",
		Arguments: []*mcp.PromptArgument{
			{
				Name:        "namespace",
				Description: "Project namespace (omit for the server default).",
			},
		},
	}, s.promptBriefing)

	server.AddPrompt(&mcp.Prompt{
		Name:        "handoff",
		Title:       "Session handoff",
		Description: "Summarise current progress, next steps and open questions into shared memory.",
		Arguments: []*mcp.PromptArgument{
			{
				Name:        "namespace",
				Description: "Project namespace (omit for the server default).",
			},
		},
	}, s.promptHandoff)

	server.AddPrompt(&mcp.Prompt{
		Name:        "consolidate",
		Title:       "Consolidate shared memory",
		Description: "Audit shared memory for duplicates, stale handoffs/tasks, broken dependencies and briefing budget pressure, and propose cleanup actions.",
		Arguments: []*mcp.PromptArgument{
			{
				Name:        "namespace",
				Description: `Project namespace (omit for the server default, or "all" for every namespace).`,
			},
			{
				Name:        "stale_days",
				Description: "Days without update before a handoff or task_state is flagged as stale (default 14).",
			},
		},
	}, s.promptConsolidate)
}

func (s *srv) readContextResource(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
	uri := ""
	if req != nil && req.Params != nil {
		uri = req.Params.URI
	}
	var ns string
	switch {
	case uri == contextResourceURI:
		ns = s.defaultNS
	case strings.HasPrefix(uri, contextResourceURI+"/"):
		raw, err := url.PathUnescape(strings.TrimPrefix(uri, contextResourceURI+"/"))
		if err != nil {
			return nil, mcp.ResourceNotFoundError(uri)
		}
		norm, err := store.NormalizeNamespace(raw)
		if err != nil {
			return nil, mcp.ResourceNotFoundError(uri)
		}
		ns = norm
	default:
		return nil, mcp.ResourceNotFoundError(uri)
	}
	text, err := briefing.Build(ctx, s.store, briefing.Options{Project: s.project, Namespace: ns, Searcher: s.search, Reads: s.reads.snapshot()})
	if err != nil {
		return nil, err
	}
	return &mcp.ReadResourceResult{
		Contents: []*mcp.ResourceContents{
			{
				URI:      uri,
				MIMEType: "text/markdown",
				Text:     text,
			},
		},
	}, nil
}

func (s *srv) promptBriefing(ctx context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
	var rawNS string
	if req != nil && req.Params != nil {
		rawNS = req.Params.Arguments["namespace"]
	}
	ns := s.namespace(rawNS)
	text, err := briefing.Build(ctx, s.store, briefing.Options{Project: s.project, Namespace: ns, Searcher: s.search, Reads: s.reads.snapshot()})
	if err != nil {
		return nil, err
	}
	normNS, _ := store.NormalizeNamespace(ns)
	return &mcp.GetPromptResult{
		Description: fmt.Sprintf("Shared memory briefing for namespace %q.", normNS),
		Messages: []*mcp.PromptMessage{
			{
				Role: mcp.Role("user"),
				Content: &mcp.TextContent{
					Text: text + "\n\nUse this shared memory context for the task. " +
						"Store durable decisions or facts with `remember`, fix wrong memories with `update_memory`, " +
						"and leave a `handoff` before ending or switching tools.",
				},
			},
		},
	}, nil
}

func (s *srv) promptHandoff(_ context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
	var rawNS string
	if req != nil && req.Params != nil {
		rawNS = req.Params.Arguments["namespace"]
	}
	ns, err := store.NormalizeNamespace(s.namespace(rawNS))
	if err != nil {
		return nil, err
	}
	return &mcp.GetPromptResult{
		Description: fmt.Sprintf("Prompt to write a session handoff for namespace %q.", ns),
		Messages: []*mcp.PromptMessage{
			{
				Role: mcp.Role("user"),
				Content: &mcp.TextContent{
					Text: fmt.Sprintf("Call the `handoff` tool for namespace %q with a concise `summary` of current progress, "+
						"concrete `next_steps`, and any `open_questions`. If any `task_state` memories in %q are now completed, "+
						"pass their IDs in `supersedes` to archive them.", ns, ns),
				},
			},
		},
	}, nil
}

func (s *srv) promptConsolidate(ctx context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
	var rawNS, rawStale string
	if req != nil && req.Params != nil {
		rawNS = req.Params.Arguments["namespace"]
		rawStale = req.Params.Arguments["stale_days"]
	}
	ns := ""
	if !strings.EqualFold(strings.TrimSpace(rawNS), "all") {
		ns = s.namespace(rawNS)
	}
	staleDays := 0
	if strings.TrimSpace(rawStale) != "" {
		n, err := strconv.Atoi(strings.TrimSpace(rawStale))
		if err != nil {
			return nil, fmt.Errorf("invalid stale_days %q: must be an integer", rawStale)
		}
		staleDays = n
	}
	embedModel := ""
	if mp, ok := s.search.(interface{ Model() string }); ok && s.semantic {
		embedModel = mp.Model()
	}
	rep, err := hygiene.Analyze(ctx, s.store, hygiene.Options{
		Namespace:  ns,
		StaleDays:  staleDays,
		EmbedModel: embedModel,
	})
	if err != nil {
		return nil, err
	}
	scope := "all namespaces"
	if rep.Namespace != "" {
		scope = fmt.Sprintf("namespace %q", rep.Namespace)
	}
	var guidance string
	if s.readOnly {
		guidance = "Inspect the flagged memories with `get_memory` and present a concise maintenance plan to the user " +
			"(this server is read-only, so list concrete CLI commands such as `llm-memory update` or `llm-memory forget`)."
	} else {
		guidance = "Inspect the flagged memories with `get_memory` before proposing changes. " +
			"Present a concise cleanup plan and wait for user confirmation before mutating memories, then apply approved actions: " +
			"merge duplicates with `merge_memories`, update stale entries or broken `depends_on` links with `update_memory`, " +
			"and archive obsolete handoffs or finished tasks with `forget(id, reason=...)`."
	}
	return &mcp.GetPromptResult{
		Description: fmt.Sprintf("Memory hygiene audit and consolidation plan for %s.", scope),
		Messages: []*mcp.PromptMessage{
			{
				Role: mcp.Role("user"),
				Content: &mcp.TextContent{
					Text: hygiene.FormatMarkdown(rep) + "\n" + guidance,
				},
			},
		},
	}, nil
}

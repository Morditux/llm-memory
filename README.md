<p align="center">
  <img src="assets/logo.jpg" alt="llm-memory logo" width="160" />
</p>

# llm-memory

[![CI](https://github.com/Morditux/llm-memory/actions/workflows/ci.yml/badge.svg)](https://github.com/Morditux/llm-memory/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/Morditux/llm-memory)](https://github.com/Morditux/llm-memory/releases)
[![Go](https://img.shields.io/github/go-mod/go-version/Morditux/llm-memory?logo=go&logoColor=white)](https://go.dev/)
[![SQLite](https://img.shields.io/badge/SQLite-FTS5-003B57?style=flat&logo=sqlite&logoColor=white)](https://www.sqlite.org/)
[![License](https://img.shields.io/github/license/Morditux/llm-memory)](LICENSE)

A local MCP server that stores a **memory shared by several LLMs** in a SQLite file
(Claude Desktop, Claude Code, VS Code, an internal LLM…). When you switch from one client to
another, the new one retrieves the context in a single call: decisions, preferences, facts,
task state and the handoff left by the previous assistant.

- A single binary with no system dependency (pure Go, embedded SQLite, FTS5 included).
- Local full-text search; optional semantic search via built-in Model2Vec (pure Go, local) or an embeddings API.
- stdio transport: each client launches its own instance, all pointing to the same file.
- Sequential use (one LLM at a time); two clients open at the same time do not block each other.
- LLMs never delete anything: `forget` archives, and the history of every memory is kept.

## Why

AI assistants have no lasting memory, and no shared memory at all.

1. **Every session starts from scratch.** Decisions, conventions and pitfalls found the day before
   are lost, and you have to explain everything again.
2. **Each tool is a silo.** Start a task in Claude Desktop and continue it in Claude Code, VS Code
   or Codex, and the new assistant knows nothing about what was done or what is left to do.
3. **Existing options are a poor fit.**
   - Built-in memories (ChatGPT, Claude.ai…) belong to one vendor, often live in the cloud, and
     are not shared across tools.
   - `CLAUDE.md`, `AGENTS.md` and `GEMINI.md` files belong to one client. They clutter the
     repository, get duplicated from one tool to the next, cannot be searched, and grow with no
     structure.
   - The conversation context gets compacted or cleared (`/clear`), and whatever it held is gone.
4. **The *why* gets lost.** Code shows what was done, rarely why a choice was made or why an
   approach was dropped. Without that, the next assistant may make the same mistake again.

llm-memory addresses this with:

- **One memory for every client**, through the standard MCP protocol: any compatible assistant
  can read and write it.
- **Local and private storage**: a SQLite file on your machine, with no cloud and no account.
- **Structure**: kinds, importance, per-project namespaces, links between memories and history,
  rather than a loose text file.
- **Explicit handoffs** (`handoff`) so one tool picks up the work where another left it.
- **Automatic loading** through session-start hooks, so the memory does not depend on the model
  remembering to read it.

In short, you no longer have to be the memory between your AI assistants.

## Quick start

With Go ≥ 1.26:

```bash
go install github.com/Morditux/llm-memory/cmd/llm-memory@latest
```

Or from a local clone:

```bash
make build                  # → bin/llm-memory
./bin/llm-memory version    # llm-memory <version> (schema 2, …)
```

Then configure a client and check the installation:

```bash
llm-memory setup --write claude-code          # MCP server + instructions
llm-memory setup --hooks --write claude-code  # automatic briefings (optional)
llm-memory doctor                             # database, clients, hooks and embeddings
```

Copy the binary wherever you like (for example `~/.local/bin/llm-memory`) and note its **absolute
path**: MCP clients do not go through a shell and do not necessarily have the same `PATH`.

## Documentation

| Document | Contents |
| --- | --- |
| [User guide](docs/user-guide.md) | Installation, client setup, hooks, MCP tools, semantic search, backup, multi-machine use, comparison with other approaches |
| [CLI reference](docs/cli.md) | Every command, flag and environment variable |
| [Multi-machine design](docs/design/multi-machine.md) | Global memory identity, export format and merge semantics |
| [GUI design](docs/design/gui-fyne.md) | Desktop explorer architecture (in French) |
| [examples/](examples/) | Ready-to-use client configuration snippets and the instruction block |

## Development

| Target | Role |
| --- | --- |
| `make build` | Static binary (no CGO) in `bin/` |
| `make test` | `go test -race ./...` (unit, golden, MCP end-to-end, persistence) |
| `make lint` | `go vet` + `golangci-lint` v2 |
| `make cover` | Overall coverage |
| `make fmt` | `gofmt -s -w .` |
| `make release` | Cross-platform binaries in `dist/` |
| `make gui` / `make gui-test` | Build / test the desktop GUI (CGO, needs OpenGL headers) |
| `make gui-appimage` | AppImage of the GUI in `dist/` (needs `appimagetool`) |

Updating golden files: `go test ./internal/briefing ./cmd/llm-memory -update`.

Architecture: `internal/store` (SQL, no MCP), `internal/briefing` (text of `get_context`),
`internal/hygiene` (memory hygiene audit), `internal/semantic` (hybrid search & HTTP client, optional),
`internal/model2vec` (pure-Go static embeddings, optional), `internal/explorer` (shared browsing & hygiene logic),
`internal/ui` (local web explorer), `internal/server` (thin MCP handlers, no SQL),
`cmd/llm-memory` (binary and CLI), `gui/` (separate Fyne desktop GUI module).

## License

[MIT](LICENSE)

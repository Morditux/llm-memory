# User guide

This guide covers configuration, daily use and maintenance of llm-memory.
For every command and flag, see the [CLI reference](cli.md).

## How it compares

Compared with memory servers built on a vector database (Chroma, Qdrant…) or a knowledge graph
(Neo4j, Graphiti…), llm-memory is simpler to deploy, easier to read and more predictable. In
return, it is worse at finding a memory phrased with different words, and keeping memory
structured takes more discipline from the model.

### Strengths

**1. Zero infrastructure**
- A single Go binary with SQLite and FTS5 built in: no Docker, no Qdrant or Neo4j server, no
  Python, no required embeddings model.
- Full-text search works offline, with no GPU, no API key and no per-query cost.
- Install with `go install` or by copying one file, and `setup --write` configures each client.

**2. Deterministic, explainable results**
- Full-text search finds what contains the words searched for, and you can see why a result
  matched.
- Vector search always returns the "k nearest" items, even when nothing is relevant. That brings
  up noise, and the noise ends up in the model's context.
- `llm-memory context` shows exactly what the assistant will receive.

**3. Organized memory rather than a pile of fragments**
- Many solutions split everything into chunks and embed them. Here, each memory has a kind
  (preference, decision…), an importance, tags, a namespace, an expiry date and links.
- The start-of-session briefing is ordered by these fields: essential memories first, then the
  handoff, preferences and recent decisions. It does not depend on similarity to a query.
- The handoff (`handoff`) is a first-class concept, which is rare elsewhere.

**4. No hidden model calls**
- Systems such as Mem0 call a model on every write to extract and merge "facts". That costs
  money, adds latency, and memories can be rewritten or lost without you seeing it.
- Here, the assistant explicitly decides what to remember, and the server only stores it.

**5. Safety and traceability**
- The model cannot delete anything: `forget` archives, every change is kept in history, and
  memories can be restored.
- Detected secrets are rejected, and the author of every write is recorded.
- The file is local, with restricted permissions (0700/0600).
- A vector database usually keeps only the latest version, with no history.

**6. Easy to administer**
- The data lives in a single SQLite file that any tool can read.
- The CLI covers JSON export/import, hot backups, `doctor`, `stats`, `gc`, and merging and
  renaming namespaces.
- With embeddings, changing models forces a full reindex. Full-text search does not depend on
  one.

**7. Built for several clients**
- Per-project namespaces, automatic namespace detection by the hooks, and handoffs between tools:
  multi-client use is the main goal, not an add-on.

### Limitations

- **Synonyms and rephrasing**: a search for "database" will not find a memory that mentions
  "PostgreSQL" without that word. This is where vectors win. The optional semantic search partly
  fills the gap, with its own costs.
- **Large volumes**: to query thousands of documents or a document base (RAG), a real vector
  database is a better fit. llm-memory is a working memory: hundreds or a few thousand chosen
  memories.
- **Reasoning over relationships**: links are simple (supersedes, relates to, depends on). A
  graph such as Graphiti or Zep supports queries over entities and how they change over time.
- **Reliance on the model**: with no automatic extraction, memory quality depends on how
  consistently the assistant calls `remember`. That is why the instruction block and the hooks
  exist.
- **Local, sequential use**: one user and one assistant at a time. It is not a team memory shared
  over the network.

### When to choose what

| Need | Good fit |
| --- | --- |
| Personal working memory shared between several AI assistants, simple and safe | **llm-memory** |
| Querying a large document corpus (RAG) | Vector database |
| Memory extracted automatically from conversations, e.g. for agents or a product | Mem0 |
| Reasoning about entities and their relationships over time | Knowledge graph (Zep/Graphiti) |

## Installation

Prebuilt binaries are published on [GitHub Releases](https://github.com/Morditux/llm-memory/releases)
for linux/amd64, linux/arm64, darwin/arm64 and windows/amd64 (or built locally with `make release`).

The desktop explorer `llm-memory-gui` (Fyne) is published alongside:

| Platform | Asset |
| --- | --- |
| Windows (amd64) | `llm-memory-gui-windows-amd64.exe` |
| Linux / Ubuntu (amd64) | `llm-memory-gui-linux-amd64.tar.xz` (`sudo make install` inside the archive) |
| Linux, any distribution (x86_64) | `llm-memory-gui-linux-x86_64.AppImage` |
| macOS (Apple Silicon) | `llm-memory-gui-darwin-arm64.zip` (unsigned `.app`: right-click › Open the first time) |

The GUI uses OpenGL: on Linux it needs `libgl1` and X11/Wayland libraries, present on any desktop install.

With Go ≥ 1.26:

```bash
go install github.com/Morditux/llm-memory/cmd/llm-memory@latest
```

Or from a local clone:

```bash
make build                  # → bin/llm-memory
./bin/llm-memory version    # llm-memory <version> (schema 2, …)
```

Copy the binary wherever you like (for example `~/.local/bin/llm-memory`) and note its **absolute path**:
MCP clients do not go through a shell and do not necessarily have the same `PATH`.

## Easy setup

Two commands configure a client end-to-end: `setup` wires up the MCP server and client
instructions, and `hook` (or `setup --hooks`) wires up automatic lifecycle briefings. Both preview
to stdout by default and apply changes with `--write` (idempotent: rerun to update, `--remove` to
undo).

### 1. MCP server & instructions (`llm-memory setup`)

```bash
llm-memory setup --write claude-code     # ~/.claude.json + ~/.claude/CLAUDE.md
llm-memory setup --write codex           # ~/.codex/config.toml + ~/.codex/AGENTS.md
llm-memory setup --write antigravity     # ~/.gemini/config/mcp_config.json + ~/.gemini/GEMINI.md
llm-memory setup --write opencode        # ~/.config/opencode/opencode.json(c) + ~/.config/opencode/AGENTS.md
llm-memory setup --write claude-desktop  # Claude Desktop config
llm-memory setup --write vscode          # .vscode/mcp.json
```

Key options:

- **Preview (dry run)**: omit `--write` to print the generated configuration snippet without touching any file.
- **Automatic instructions**: `--write` inserts or updates a delimited `<!-- llm-memory:start -->`…`<!-- llm-memory:end -->` block (migrating an existing manual `## Shared memory` section without duplicating it); `--remove` strips it (deleting the file if empty). Pass `--no-instructions` to leave instruction files untouched.
- **Project scope (`--project`)**: writes project-local config and instructions (`./opencode.json(c)` + `./AGENTS.md`, `./.mcp.json` + `./CLAUDE.md`, `./.codex/config.toml` + `./AGENTS.md`, `./.vscode/mcp.json`).
- **OpenCode (>= 2.0)**: writes the v2 `mcp.servers.llm-memory` schema and automatically detects existing `opencode.jsonc` (or `opencode.json`) files.
- **Semantic search**: add `--model2vec` (built-in local embeddings, no external server; `--write` downloads the model into `~/.llm-memory/models` unless `--no-download` is passed; override the default model with `--embed-model`, e.g. `minishlab/potion-multilingual-128M`) or `--ollama` to include embedding flags automatically.
- **Custom path & cleanup**: `--config PATH` overrides the config file path; `--remove` removes both the MCP entry and the managed instruction block.

### 2. Automatic briefings & lifecycle hooks (`setup --hooks` / `hook`)

Hooks inject the project briefing automatically at session start (detecting the namespace from the
session directory via `--namespace auto`) and remind the assistant to save memories and handoffs
before compaction (`PreCompact`) or at session end (`Stop`). Errors are logged to stderr and never
block a session (exit status `0`).

```bash
llm-memory setup --hooks --write claude-code   # ~/.claude/settings.json
llm-memory setup --hooks --write codex         # ~/.codex/hooks.json (then trust with /hooks)
llm-memory setup --hooks --write antigravity   # ~/.gemini/config/hooks.json
llm-memory setup --hooks --write opencode      # ~/.config/opencode/plugins/llm-memory.js (OpenCode >= 2.0)
```

How `setup --hooks` and `hook` relate:

- **`llm-memory hook <client>`** is the runtime entry point invoked by the client on lifecycle events (reads the client JSON payload on stdin and prints the client-specific output on stdout).
- **`llm-memory hook --write <client>`** installs hooks just like `setup --hooks --write`, and additionally preserves `--max-chars` and `--focus` in the installed command or plugin (e.g. `llm-memory hook --write --max-chars 3000 --focus "auth" opencode`).
- **Events (`--events`)**: comma-separated list of `SessionStart`, `PreCompact`, `Stop`. OpenCode (>= 2.0) installs `SessionStart` + `PreCompact` by default via a standalone v2 plugin (`ctx.session.hook("context", ...)` and `ctx.session.hook("compaction", ...)`); `Stop` is not supported on OpenCode.
- **Project scope & removal**: pass `--project` to install hooks in the current repository (`.opencode/plugins/llm-memory.js`, `.claude/settings.json`, `.codex/hooks.json`, `.gemini/hooks.json`), or `--remove` to uninstall them.
- **Verify anytime**: run `llm-memory doctor` to check database health, MCP entries, and hook binary paths across all configured clients.

| Client | Global MCP config | Project MCP (`--project`) | Instructions file | Hook / plugin file |
| --- | --- | --- | --- | --- |
| `antigravity` | `~/.gemini/config/mcp_config.json` | *(use `--config`)* | `~/.gemini/GEMINI.md` / `GEMINI.md` | `~/.gemini/config/hooks.json` / `.gemini/hooks.json` |
| `claude-code` | `~/.claude.json` | `.mcp.json` | `~/.claude/CLAUDE.md` / `CLAUDE.md` | `~/.claude/settings.json` / `.claude/settings.json` |
| `codex` | `~/.codex/config.toml` | `.codex/config.toml` | `~/.codex/AGENTS.md` / `AGENTS.md` | `~/.codex/hooks.json` / `.codex/hooks.json` |
| `opencode` | `~/.config/opencode/opencode.json(c)` | `opencode.json(c)` | `~/.config/opencode/AGENTS.md` / `AGENTS.md` | `~/.config/opencode/plugins/llm-memory.js` / `.opencode/plugins/llm-memory.js` |
| `claude-desktop` | OS app config | *(use `--config`)* | *(manual)* | — |
| `vscode` | `.vscode/mcp.json` | `.vscode/mcp.json` | *(manual)* | — |

## Client configuration

For manual setup or custom environments, all clients launch the same binary with the same database
file (by default `~/.llm-memory/memory.db`, created on first launch, directory with mode 0700, file
with mode 0600). See [Easy setup](#easy-setup) above to configure supported clients automatically.

| Client | Example |
| --- | --- |
| Antigravity | [examples/antigravity_mcp_config.json](../examples/antigravity_mcp_config.json) (`~/.gemini/config/mcp_config.json`) |
| Claude Desktop | [examples/claude_desktop_config.json](../examples/claude_desktop_config.json) |
| Claude Code | [examples/claude_code.md](../examples/claude_code.md) |
| Codex | [examples/codex_config.toml](../examples/codex_config.toml) (`~/.codex/config.toml`) |
| OpenCode | [examples/opencode.json](../examples/opencode.json) (`~/.config/opencode/opencode.json` or `.jsonc`, OpenCode >= 2.0) |
| VS Code | [examples/vscode_mcp.json](../examples/vscode_mcp.json) (project default namespace) |
| Internal LLM | same principle if its client supports MCP over stdio; otherwise `llm-memory context` and `llm-memory search` to paste the context by hand |

**Required** (when configuring manually): add the instruction block from
[examples/instructions_client.md](../examples/instructions_client.md) to each client. Without it, LLMs
do not call the memory reliably (including writes via `remember` and `handoff`, even when hooks are
enabled).

On Windows, escape backslashes in JSON (`"C:\\tools\\llm-memory.exe"`).

Global flags, environment variables and defaults are listed in the
[CLI reference](cli.md#global-flags--environment-variables).

## MCP tools, resources & prompts

| Tool | Role |
| --- | --- |
| `get_context` | Start-of-session Markdown briefing: latest handoff, essential memories, tasks, preferences, recent decisions and facts (supports `focus`, including semantic search when enabled) |
| `remember` | Creates a memory (`preference`, `fact`, `decision`, `task_state`, `note`); reports probable duplicates; `supersedes`, `related_to` and `depends_on` create structured links; rejects detected secrets |
| `recall` | Full-text search (accents and case ignored, words matched as prefixes), namespace / kinds / tags filters |
| `get_memory` | Full content, change history (optional) and structured links (`supersedes`, `relates_to`, `depends_on`) |
| `update_memory` | Modifies the given fields or adds/removes links; the old version stays in history |
| `forget` | Archives (reversible with `llm-memory restore`) |
| `handoff` | Handoff for the next LLM (summary, next steps, open questions, optional `supersedes` and `namespace_description`); one active per namespace |
| `list_namespaces` | Namespaces, number of active memories, last activity |
| `preview_context` | Same inputs and Markdown as `get_context`, with character usage, estimated tokens, budget omissions and a stale handoff flag |
| `get_changes` | Pages through recorded creates, edits, archives and restores in one namespace |
| `explain_recall` | Same query and filters as `recall`, with lexical and semantic ranks, cosine similarity when available, importance and final score |
| `get_related` | Follows incoming and outgoing links from `id`, including archived sources and cross-project links. Each neighbor appears once, with its predecessor and depth. Defaults to 2 hops and 20 neighbors, up to 5 and 50 |
| `find_conflicts` | Suggests pairs of active memories for review, excluding handoffs |
| `merge_memories` | Saves a client-written synthesis and archives its sources in one transaction |

Resources & prompts:

- **Resources**: `memory://context` (default namespace briefing) and `memory://context/{namespace}` (Markdown).
- **Prompts**: `briefing`, `handoff`, and `consolidate` (all accept an optional `namespace` argument; `consolidate` also accepts `"all"` and `stale_days`).

A namespace usually maps to a project; `global` holds what applies everywhere
(the user's preferences). A namespace is created by the first `remember` or `handoff` in it.

### Resume work in a Git repository

Run from the working tree or set `LLM_MEMORY_GIT_ROOT` to its absolute path.
Automatic Git reads apply to the namespace detected from the working directory.
An explicit root binds to the configured default namespace. The `global`
namespace never captures HEAD. Set `LLM_MEMORY_GIT_ROOT=-` to disable Git
commands. Git is optional for ordinary use.

```sh
llm-memory handoff --namespace auto "Migration drafted, tests pending"
llm-memory context --namespace auto
llm-memory remember --namespace auto --kind decision --git-commit HEAD \
  --git-file src/db.go "Use SQLite to keep deployment local"
llm-memory search --namespace auto --git-file src/db.go --explain SQLite
```

When a commit is available, a handoff records its full ID. The next briefing
compares that ID with the current local HEAD. It shows how many commits are
newly reachable and how many dropped out of the history. A changed HEAD marks
the handoff as potentially stale in `preview_context`. Missing history, such
as an unknown commit after an import, produces an unavailable-history notice.
No commit messages or file contents are read into the briefing. Uncommitted
edits do not change HEAD.

For a separate set of memories and handoffs per branch, use
`--namespace auto-branch` or `LLM_MEMORY_NAMESPACE=auto-branch`. The namespace
combines a project label, branch label and short digest. A detached HEAD
returns an error. CLI commands resolve the branch on each invocation. Restart
a long-running MCP server after switching branches to resolve a new default.
Omit the namespace when writing through MCP to use that default. As usual,
`recall` searches all namespaces unless you pass the resolved name from
`list_namespaces`.

MCP `remember`, `recall` and `explain_recall` accept `git_commit` and `git_files`.
Supply `HEAD` or a full 40- or 64-digit hexadecimal ID. Explicit IDs are
format-checked and may refer to another clone. Paths are metadata only.
Use up to 32 case-sensitive, slash-separated paths relative to the repository
root. Repeated paths and ordinary tags combine as filters requiring every
match. References travel with exports as `git-commit:` and `git-file:` tags.
Path bytes that would change during tag normalization are percent-encoded.
Replacing all tags also replaces these references.

See [performance measurements](performance.md) for search benchmarks,
duplicate review and the experimental vector index.

### Fit a briefing to a model

For example, call `preview_context` with these arguments before switching models.

```json
{"namespace":"api","focus":"database migration","context_window":32000}
```

With a 32,000-token window the briefing gets 1,600 estimated tokens (6,400 characters).
Supply the model window explicitly. The default without a window is 6,000 characters.
The automatic budget uses 5% of the window (minimum window 2,000 tokens), capped at
100,000 characters. Explicit `max_tokens` (100–25,000) or `max_chars` (400–100,000)
override the automatic budget. When both are present the smaller allowance wins.
The estimate uses four Unicode characters per token. Actual tokenization varies by model,
language and code.

A long handoff normally gets up to 40% of the space after the header. It can use more
when the other sections fit. The renderer reserves space for the first item in each
section when possible. Within sections, ranking favors importance, recent updates,
matches for `focus` and explicit `get_memory` reads. The read bonus saturates at six
reads and resets when the server restarts. Clients sharing one HTTP server share counts.
Previewing a briefing does not increment them.

### Resume from a timestamp

Pass `{"namespace":"api","since":"2026-01-15T10:00:00Z"}` to `get_context` for a
changes-only briefing. Omit `focus`. This covers up to 50 history entries after the
timestamp, oldest first, subject to the budget. For complete pagination call
`get_changes` with the same arguments and an optional `limit` (default 10, maximum 50).
While `has_more` is true, use `next_since` as `since` and `next_after_id` as `after_id`,
keeping the namespace unchanged. This distinguishes events recorded in the same millisecond.
Keep both values to resume later. History follows the memory's current namespace and
only includes retained history entries. A purge removes the corresponding history.

### Review conflicting memories

`find_conflicts` compares active entries with the latest matching subject in the namespace.
It checks different values for a setting, differences under an identical title and
simple opposing expressions in English or French. These heuristics can miss paraphrases
and flag compatible statements. Inspect both IDs with `get_memory` before making changes.

To consolidate, provide the new text and the IDs of 2–50 distinct, active, unexpired
memories in the same namespace. For example, call `merge_memories` with

```json
{"namespace":"api","ids":[12,18],"kind":"decision","content":"Use SQLite for local storage to simplify deployment."}
```

The new memory links to each original through `supersedes`. Originals retain their
history and links. Existing dependencies are not redirected. Supply any desired
`title`, `tags` and `importance` on the new memory. Handoffs are excluded.
This is the only one of the six new tools that requires write access.

## Semantic search (optional)

By default, `recall` is a full-text search (FTS5) and **no data leaves the machine**.
With semantic search enabled, `recall` and `llm-memory search` also find memories
by meaning ("SGBD" finds "PostgreSQL rather than MySQL"): the full-text and vector rankings
are fused (Reciprocal Rank Fusion).

Two backends are supported:

1. **Built-in Model2Vec (pure Go, no external server)**: runs static embeddings locally in-process
   and downloads the model once to `~/.llm-memory/models` (or takes a local directory path).

```bash
llm-memory reindex --embed-provider model2vec
# or a multilingual model:
llm-memory reindex --embed-provider model2vec --embed-model minishlab/potion-multilingual-128M
# configure a client (downloads the model to ~/.llm-memory/models on --write; pass --no-download to skip):
llm-memory setup --model2vec --write claude-code
# or with a multilingual model:
llm-memory setup --model2vec --embed-model minishlab/potion-multilingual-128M --write opencode
```

2. **OpenAI-compatible `POST /v1/embeddings` API** (OpenAI, Ollama, LM Studio, vLLM, most
   internal gateways). Local example with Ollama:

```bash
ollama pull nomic-embed-text
llm-memory reindex --embed-url http://localhost:11434/v1/embeddings --embed-model nomic-embed-text
```

then add the same flags to the `serve` `args` in each client's configuration.

The embedding flags and environment variables are listed in the
[CLI reference](cli.md#global-flags--environment-variables). The API key is only read from
`LLM_MEMORY_EMBED_API_KEY` (never a flag).

How it works:

- Active memories without an embedding (new, imported, written by a non-configured client) in the
  searched scope are indexed in batches of 64 at the start of each `recall` (archived memories are
  only indexed when `include_archived` is set); `llm-memory reindex` indexes all memories across all
  namespaces (including archived ones), and `reindex --all` recomputes everything (after a model
  change, for example).
- Changing the title, content or tags of a memory invalidates its embedding, which is recomputed later.
- If the API is unreachable, `recall` still answers with full-text search (warning on stderr).
- `remember` also uses embeddings for duplicate detection when indexed memories exist in the target
  namespace, ignoring API errors and falling back to full-text duplicate detection: writing never
  depends on the API.
- **Privacy**: the text of indexed memories, search queries, and new `remember` entries (when
  indexed memories exist in the target namespace) is sent to the configured URL. `recall` only
  backfills active memories within its namespace filter (unless `include_archived` is true), whereas
  `llm-memory reindex` indexes all namespaces including archived memories. Prefer a local model if
  the memory contains sensitive information.

## Local services and authentication

Both `serve --listen` (Streamable HTTP MCP) and `ui` have no user authentication; keep them bound
to loopback (`127.0.0.1`) or place an authenticating reverse proxy in front. The web UI rejects
non-loopback `Host` headers and cross-origin mutations by default; the HTTP MCP server logs a
warning when bound to a non-loopback address.

## Backup

- **JSON export** (recommended, readable and portable): `llm-memory export --history -o backup.json`.
  The file is created with mode 0600. Restore: `llm-memory import backup.json` into an empty or
  existing database (memories already present identically are skipped). Exports are format 2 by
  default (memory uuids, links, origin); older releases cannot read them, so use
  `--format-version 1` to produce a file they can import.
- **File copy**: close the clients, then copy `memory.db` **and** `memory.db-wal` if it exists
  (WAL mode). With clients open, prefer `sqlite3 memory.db ".backup copy.db"`.
- Never store secrets in the memory: it is stored in clear text on disk.

## Using several machines

Every memory has a global uuid (the `#id` you see stays local to each database). To bring two
databases together, export one with its history and merge it into the other, then do the reverse:

```
machine-a$ llm-memory export --history -o a.json
machine-b$ llm-memory import --merge --dry-run a.json    # preview
machine-b$ llm-memory import --merge a.json
machine-b$ llm-memory export --history -o b.json         # then: machine-a$ llm-memory import --merge b.json
```

- Memories are matched by uuid. When both sides have one, the **most recently updated** version
  replaces the other as a whole (a tie is settled the same way on both sides). A replaced local
  version stays in that memory's history; a losing incoming version is only reported, unless the
  export carries `--history`.
- Links and history lines are added, never removed. Merging does not touch a memory's
  `updated_at`, so repeating a merge changes nothing.
- A memory with no matching uuid but identical namespace, kind and content to a local one (the same
  fact saved on both machines) is paired with it and both keep the smaller uuid;
  `--no-content-match` turns this off.
- Not synchronised: deletions (`purge` removes a row only locally, and a later merge from a machine
  that still has it brings it back), removal of a `relates_to`/`depends_on` link, and embeddings
  (rebuilt locally). Copy a database file (or `backup`) only to restore it, not to seed a second
  machine: both would share one instance id.

See [the multi-machine design](design/multi-machine.md) for the full identity and merge model.

## Checking the installation

1. `npx @modelcontextprotocol/inspector /absolute/path/llm-memory`: the 14 tools must appear (9 in read-only mode).
2. Acceptance scenario:
   1. In Claude Desktop: "Note that for the demo project we chose PostgreSQL over MySQL, for JSONB support."
   2. Then: "Write a handoff, I'm continuing in VS Code."
   3. In VS Code or Claude Code, new session: "Let's get back to the demo project." The LLM must call
      `get_context` and mention the decision and the handoff.
   4. `llm-memory list --namespace demo` shows both memories with different `source` values.

   If step 3 fails because the LLM does not call the tool, check the client's instruction block.

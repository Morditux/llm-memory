# CLI reference

`llm-memory` is the MCP server and its administration CLI. Run `llm-memory help` for the
built-in summary. Flags may be placed before or after positional arguments. Writes made from
the CLI are recorded with the author `cli` (overridable with `--source`).

Exit status: `0` on success (live hook failures also exit `0` so they never block a session),
`1` on a runtime error, `2` on a usage error.

## Global flags & environment variables

Priority: flag > environment variable > default. Every command accepts the common flags below;
the embedding flags are only used by commands that open the semantic engine (`serve`, `search`,
`context`, `reindex`, `ui`, `review`, `remember` for duplicate detection, `doctor`).

| Flag | Variable | Default | Role |
| --- | --- | --- | --- |
| `--db` | `LLM_MEMORY_DB` | `~/.llm-memory/memory.db` | Database file (`~` expanded by the program) |
| `--namespace` | `LLM_MEMORY_NAMESPACE` | `global` | Default namespace. Use `auto` for the project or `auto-branch` for a branch-specific namespace |
| — | `LLM_MEMORY_GIT_ROOT` | working directory | Local repository for Git metadata and automatic namespace detection. Set to `-` to disable Git commands |
| `--source` | `LLM_MEMORY_SOURCE` | `clientInfo.name` (MCP) / `cli` (CLI) | Author recorded for writes |
| `--log-level` | `LLM_MEMORY_LOG_LEVEL` | `info` | Logs on stderr (`debug`, `info`, `warn`, `error`) |
| `--embed-provider` | `LLM_MEMORY_EMBED_PROVIDER` | `http` when `--embed-url` is set, or `model2vec` | Embeddings backend: `http` or `model2vec` |
| `--embed-url` | `LLM_MEMORY_EMBED_URL` | empty = disabled | OpenAI-compatible `POST /v1/embeddings` endpoint |
| `--embed-model` | `LLM_MEMORY_EMBED_MODEL` | `minishlab/potion-base-8M` (with `model2vec`), required with `--embed-url` | Embeddings model or Model2Vec repo/path |
| `--embed-cache-dir` | `LLM_MEMORY_EMBED_CACHE_DIR` | `~/.llm-memory/models` (`model2vec` only) | Model2Vec cache directory |
| — | `LLM_MEMORY_EMBED_API_KEY` | none | Sent as `Authorization: Bearer`; never a flag |
| `--embed-min-score` | `LLM_MEMORY_EMBED_MIN_SCORE` | `0.3` | Minimum cosine similarity (model-dependent, `-1` disables) |
| `--embed-timeout` | `LLM_MEMORY_EMBED_TIMEOUT` | `30s` | Embeddings request timeout |

Most mutating and query commands accept `--json` for machine-readable output.

## Commands

### Server and local tools

#### `llm-memory [serve] [--listen ADDR] [--stateless] [--read-only]`

Starts the MCP server (default command). Without `--listen`, it speaks MCP over stdio.
With `--listen`, it serves Streamable HTTP on `/mcp` and `/healthz`.

| Flag | Role |
| --- | --- |
| `--listen ADDR` | Serve Streamable HTTP MCP on this address (e.g. `127.0.0.1:8766`) |
| `--stateless` | Disable MCP session tracking in HTTP mode |
| `--read-only` | Expose the nine read tools. Hide `remember`, `merge_memories`, `update_memory`, `forget` and `handoff` |

#### `llm-memory context [--max-chars N] [--max-tokens N] [--context-window N] [--focus Q] [--json]`

Prints the selected namespace's briefing without the running MCP server's in-memory
read counts. `--focus` prioritizes relevant memories, including semantic matches when enabled.
The default budget is 6,000 characters. With `--context-window N` the automatic budget
is 5% of the model window in tokens. Explicit `--max-chars` or `--max-tokens` limits
override it, using the tighter limit when both are given. `--json` includes
`max_chars`, `used_chars` and `estimated_tokens` (one token per four characters).
See [briefing budgets](user-guide.md#fit-a-briefing-to-a-model) for ranges and examples.

#### `llm-memory ui [--addr 127.0.0.1:8765]`

Starts the local web explorer: create/edit, tags, TTL, links, namespaces, diff history,
similar/supersede, hygiene review and GC. No user authentication; keep it on loopback or behind
an authenticating reverse proxy.

#### `llm-memory doctor [--json]`

Checks database integrity, schema version, file/directory permissions, expired memories, embeddings
configuration and client MCP/hook configurations. Exits non-zero when an integrity or embedding
check fails; warnings alone are printed but leave the exit status at `0`.

#### `llm-memory version`

Prints the binary version and latest schema version.

#### `llm-memory completion <bash|zsh|fish>`

Prints a shell completion script.

### Memory commands

#### `llm-memory remember --kind K [flags] <content|->`

Creates a memory. `--kind` is required: `preference`, `fact`, `decision`, `task_state` or `note`
(use `handoff` for handoffs). Content is read from positional arguments or stdin when `-` is given.
Detected secrets are rejected; probable duplicates are reported.

| Flag | Role |
| --- | --- |
| `--kind K` | Memory kind (required) |
| `--git-commit HEAD\|ID` | Link to local HEAD or a full commit ID |
| `--git-file PATH` | Link to a repository-relative path (repeatable) |
| `--title T` | One-line summary |
| `--tag t1,t2` | Comma-separated tags |
| `--importance N` | `1` (low), `2` (normal, default), `3` (essential) |
| `--supersedes 1,2` | IDs archived because this memory replaces them |
| `--expires-in D` | Optional TTL duration (e.g. `24h`, `7d`) |
| `--json` | JSON output |

#### `llm-memory update [flags] <id> [content|-]`

Modifies an active memory; the previous version stays in history. Omitted fields are unchanged.
New content can be passed with `--content` or positionally (or `-` for stdin).

| Flag | Role |
| --- | --- |
| `--kind K` | New kind |
| `--title T` | New title (empty string clears) |
| `--content C` | New content |
| `--tag t1,t2` | New tags (replaces existing) |
| `--importance N` | `1`, `2` or `3` |
| `--namespace X` | Move the memory to another namespace |
| `--expires-in D` | New TTL duration |
| `--clear-expires` | Remove the expiration timestamp |
| `--add-link kind:id` | Add links, comma-separated (e.g. `relates_to:5,depends_on:6`) |
| `--remove-link kind:id` | Remove links, comma-separated |
| `--json` | JSON output |

#### `llm-memory handoff [flags] <summary|->`

Writes a handoff for the next assistant in the selected namespace (one active handoff per
namespace). The summary can also be read from stdin with `-`.

| Flag | Role |
| --- | --- |
| `--next "step 1,step 2"` | Comma- or newline-separated next steps |
| `--questions "q1,q2"` | Comma- or newline-separated open questions |
| `--supersedes 3` | Comma-separated IDs to archive |
| `--description "..."` | Optional namespace description |
| `--json` | JSON output |

#### `llm-memory forget [--reason R] [--json] <id>...`

Archives one or more memories (reversible with `restore`).

#### `llm-memory restore <id>`

Un-archives a memory.

#### `llm-memory purge --archived-before DATE [--yes]`

Permanently deletes memories (and their history) archived before `DATE` (`YYYY-MM-DD` in UTC or
RFC 3339). Asks for confirmation unless `--yes` is passed.

#### `llm-memory list [flags]`

Lists memories, most recent first.

| Flag | Role |
| --- | --- |
| `--kind K[,K]` | Filter by kind(s) |
| `--tag t1,t2` | Filter by tags (all must match) |
| `--archived` | Include archived memories |
| `--limit N` | Maximum number of rows |
| `--json` | JSON output |

#### `llm-memory show [--json] <id>`

Shows full content, metadata, links and history of a memory.

#### `llm-memory search [flags] <query...>`

Full-text search (same engine as `recall`, enhanced by semantic search when configured).

| Flag | Role |
| --- | --- |
| `--kind K[,K]` | Filter by kind(s) |
| `--tag t1,t2` | Filter by tags (all must match) |
| `--git-commit HEAD\|ID` | Filter by the linked commit |
| `--git-file PATH` | Filter by linked paths, case-sensitive. Repeat to require all paths |
| `--explain` | Show rank, method, importance, score and available lexical and semantic signals. With `--json`, return an array of explanations |
| `--archived` | Also search archived memories |
| `--limit N` | Maximum number of results (default `10`) |
| `--json` | JSON output |

#### `llm-memory gc [--json]`

Archives expired (TTL) memories.

### Namespaces

#### `llm-memory namespace list [--json]`

Lists namespaces with active memory count, last activity and description.

#### `llm-memory namespace rename <old> <new>`

Renames a namespace.

#### `llm-memory namespace merge <from> <into>`

Moves all memories from one namespace into another.

#### `llm-memory namespace archive <name> [--reason R]`

Archives all memories in a namespace, recording `R` in history.

### Data, backup and indexing

#### `llm-memory export [--namespace X] [--history] [--format-version 1|2] [-o FILE]`

Writes a JSON export to stdout or `FILE` (created with mode 0600). `--history` includes memory
history; format 2 (default) carries uuids, links and origin, format 1 is readable by older
releases. Links pointing outside the exported selection are omitted with a note on stderr.

#### `llm-memory import [--dry-run] [--merge] [--no-content-match] <file|->`

Imports a JSON export from a file or stdin.

- Without `--merge`: adds memories, skipping exact duplicates.
- With `--merge`: merges a format 2 export by uuid — newest `updated_at` wins, links and history
  are added. `--no-content-match` disables pairing memories with identical content but different
  uuids.
- `--dry-run` checks and reports without writing.

#### `llm-memory backup [--keep N] [--verify] [--json] [<dest>]`

Creates a hot SQLite backup via `VACUUM INTO`. Without `<dest>`, writes
`<db>.backup-YYYYMMDD-HHMMSS.db` next to the database. `--verify` (default `true`) checks integrity
after creation; `--keep N` prunes older auto-named backups. Use `--verify=false` to skip
verification.

#### `llm-memory stats [--json]`

Shows database size, schema version, active/archived counts, and breakdowns by namespace, kind,
source and embeddings model.

#### `llm-memory reindex [--all]`

Computes missing embeddings for the configured model across all namespaces, including archived
memories. `--all` recomputes every embedding (after a model change). Requires semantic search to be
configured; progress is printed on stderr.

### Hygiene review

#### `llm-memory review [flags]`

Audits memory hygiene: duplicate pairs, stale handoffs and `task_state` memories, broken
dependencies, and the briefing character budget. With `--interactive`, triages actionable findings
(duplicates, stale items, broken dependencies) from stdin; `--interactive` and `--json` are
mutually exclusive.

| Flag | Role |
| --- | --- |
| `--namespace X` | Restrict the audit to one namespace |
| `--stale-days N` | Days without update before flagging handoffs/tasks (default `14`; `-1` disables) |
| `--min-similarity X` | Minimum semantic cosine similarity for duplicates (default `0.82`) |
| `--min-lexical X` | Minimum lexical similarity for duplicates (default `0.65`) |
| `--max-duplicates N` | Maximum duplicate pairs to report (default `25`) |
| `--max-chars N` | Briefing character budget to evaluate (default `6000`) |
| `--interactive` | Interactive triage of actionable findings |
| `--json` | JSON report |

### Client setup and hooks

#### `llm-memory setup [flags] <client>`

Previews (default), writes (`--write`) or removes (`--remove`) the MCP configuration and managed
instruction block for a client: `antigravity`, `claude-desktop`, `claude-code`, `codex`, `opencode`
or `vscode` (hooks: `antigravity`, `claude-code`, `codex`, `opencode`).

| Flag | Role |
| --- | --- |
| `--write` | Patch the client configuration file directly |
| `--remove` | Remove llm-memory from the client configuration (and instructions) |
| `--project` | Target project-local configuration and instructions |
| `--no-instructions` | Do not update or remove instruction files (`AGENTS.md`, `CLAUDE.md`, `GEMINI.md`) |
| `--config PATH` | Override the target config file path (with `--write` or `--remove`) |
| `--model2vec` | Include local Model2Vec embedding flags (downloads the model on `--write` unless `--no-download`) |
| `--no-download` | Skip the Model2Vec model download during `--write` |
| `--ollama` | Include local Ollama embedding defaults (`nomic-embed-text`) |
| `--hooks` | Configure client hooks instead of the MCP server |
| `--events LIST` | Comma-separated hook events with `--hooks`: `SessionStart`, `PreCompact`, `Stop` |

`--write` and `--remove` are mutually exclusive, as are `--ollama` and `--model2vec`.

#### `llm-memory hook [flags] <client>`

Runtime hook entry point (reads the client JSON payload on stdin and prints the client-specific
output on stdout), or installs/removes hooks when combined with `--write` / `--remove`.

| Flag | Role |
| --- | --- |
| `--event E` | Event being executed: `SessionStart` (default), `PreCompact`, `Stop` |
| `--events LIST` | Comma-separated events to install with `--write` |
| `--max-chars N` | Briefing character budget (default `6000`); preserved when installing with `--write` |
| `--focus Q` | Optional topic/query to prioritise; preserved when installing with `--write` |
| `--write` | Install hook(s) in the client configuration file |
| `--remove` | Remove llm-memory hooks from the client configuration file |
| `--project` | Target project-local hook configuration (with `--write` or `--remove`) |
| `--config PATH` | Override the target config file path (with `--write` or `--remove`) |

OpenCode installs `SessionStart` + `PreCompact` by default via a standalone v2 plugin; `Stop` is
not supported on OpenCode. During live hook execution, errors are logged to stderr and the exit
status stays `0`.

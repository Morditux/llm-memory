# Fyne desktop GUI — replica of the web explorer

Status: implemented (shipped in `v1.6.0` under `gui/`)

## 1. Goal

Provide a native desktop application (`llm-memory-gui`) offering **feature parity**
with the web explorer served by `llm-memory ui`
(`internal/ui/ui.go` + `internal/ui/static/index.html`), without degrading the
main binary (pure Go, `CGO_ENABLED=0`, cross-compiled for 4 platforms).

Out of scope for v1: features absent from the web UI (import/export, semantic
reindexing, handoff, etc.). They may come later.

## 2. Functional inventory to reproduce

| Web area | Feature | Current store call |
|---|---|---|
| Header | `+ New`, `Run GC`, stats (`N active · M archived · schema vX`) | `Create`, `ArchiveExpired`, `Stats` |
| Left column | Namespace list + active counter, "All namespaces" entry | `ListNamespaces` |
| Namespace panel | Description, rename, merge, archive all (except `global`) | `EnsureNamespace`, `RenameNamespace`, `MergeNamespace`, `ArchiveNamespace` |
| Filter bar | FTS/semantic search (200 ms debounce), tags, kind, active/archived/all | `Search` (Engine or Store), `List` |
| List | Cards: `#id`, kind, namespace, importance, archived, TTL, title, preview; pagination 50 | `List` (limit/offset) |
| Detail | Metadata, title, clickable tags (→ filter), content | `Get` |
| Detail — editing | namespace, kind, importance, title, tags, new TTL, clear TTL, content | `Update` |
| Detail — actions | Archive / Restore, Find Similar → Supersede | `Archive`, `Restore`, `FindSimilar` (+ semantic merge), `Supersede` |
| Links | Incoming/outgoing list, jump to #id, delete, add (relates_to / depends_on / supersedes) | `Links`, `AddLink`, `RemoveLink` |
| History | Snapshots, toggle line-by-line diff / raw | `History` + client-side LCS |
| Banner | Success message (auto-hides after 4 s) / error (persistent) | — |

## 3. Architecture decisions

### 3.1 Separate Go module: `gui/`

Fyne requires CGO (GLFW/OpenGL). To leave the main binary and the existing CI
untouched (`go vet ./...`, `go test -race ./...` on 3 OSes without GL headers):

```
gui/
  go.mod                 module github.com/Morditux/llm-memory/gui
                         require github.com/Morditux/llm-memory v0.0.0
                         replace github.com/Morditux/llm-memory => ../
  cmd/llm-memory-gui/    main.go
  internal/core/         state + controller, WITHOUT importing fyne (testable everywhere)
  internal/view/         Fyne widgets
  Icon.png, FyneApp.toml
```

- A nested module is automatically excluded from `./...` at the root: no
  impact on the current `make`, CI and release; the root `go.mod` stays free of Fyne dependencies.
- Go's `internal/` rule is based on the import path: `…/llm-memory/gui`
  can import `…/llm-memory/internal/store`.
- Rejected alternative: `gui` build tag in the root module (pollutes `go.mod`,
  makes `go vet ./...` fragile).

### 3.2 Data access: in-process, not over HTTP

The GUI opens the SQLite database directly as `cmdUI` does (WAL +
`busy_timeout(5000)` already configured in `internal/store/db.go`, so it can
coexist with the running MCP server). No HTTP server, no CSRF, no port.

Rejected alternative for v1: HTTP client to `llm-memory ui` (useful for a
remote database; can be added later behind a `Backend` interface, see 3.3).

### 3.3 Extraction of a shared service layer (prerequisite)

Today the UI's business logic is mixed into the HTTP handlers. Extract it
**into the root module**, with no behavior change:

1. `internal/explorer` (new) — Go API consumed by the web UI **and** the GUI:
   - `ParseExpiration(in, at string) (*time.Time, error)` (moved from `ui.go`)
   - `CreateRequest` → `store.NewMemory` (building the related/depends `LinkRef`s)
   - `Similar(ctx, id)`: FTS + semantic merge + filtering out the current id (`mergeSimilar`)
   - `Detail(ctx, id)`: memory + history + links
   - `Actor` constant = `"ui"` (or `"gui"`, see §7)
2. `internal/bootstrap` (new) — `OpenStore(ctx, flags)` and `NewEngine(...)`
   moved out of `cmd/llm-memory` so the GUI reuses exactly the same config
   resolution (`config.Register`, DB path, embeddings).
3. `internal/ui/ui.go` becomes a thin HTTP adapter over `explorer`; the existing
   tests (`ui_test.go`, `main_test.go`) must stay green without modification.
4. `LineDiff(old, new string) []DiffLine` ported from JS to Go in `explorer`
   (identical LCS, same guard `m*n > 250000` → everything removed/everything added).

On the GUI side, `core` depends on an interface:

```go
type Backend interface {
    Stats(ctx) (store.Stats, error)
    Namespaces(ctx) ([]store.Namespace, error)
    List(ctx, store.ListFilter) ([]store.Memory, error)
    Search(ctx, store.SearchQuery) ([]store.SearchResult, error)
    Detail(ctx, id) (explorer.Detail, error)
    Create / Update / Archive / Restore / Supersede / AddLink / RemoveLink
    SetNamespaceDescription / RenameNamespace / MergeNamespace / ArchiveNamespace
    GC(ctx) (int64, error)
}
```

implemented by `explorer` (and later, possibly, an HTTP client).

### 3.4 Fyne concurrency model

- Fyne ≥ 2.6: every widget mutation outside the UI thread goes through `fyne.Do`.
- Every `Backend` call runs in a goroutine with a cancellable `context`;
  the result is applied via `fyne.Do`.
- List/search requests: generation token (counter) to ignore stale
  responses when the user types fast (the web UI has this flaw; do not copy it).
- 200 ms debounce on search and tags via a reset `time.AfterFunc`.

## 4. Web screen → Fyne mapping

```
┌ Toolbar: [+ New] [Run GC] ─────────────── stats label ┐
├──────────┬───────────────────────────┬────────────────┤
│Namespaces│ status banner             │ Detail         │
│widget.   │ filters: Entry Entry      │ (Scroll)       │
│List      │   Select(kind) Select(arch)│               │
│──────────│ widget.List of cards      │                │
│ns panel  │ pager ← Page n →          │                │
└──────────┴───────────────────────────┴────────────────┘
 container.NewHSplit(left, NewHSplit(center, right)), offsets 0.18 / 0.55
```

| Web element | Fyne |
|---|---|
| Namespace list + badge | `widget.List`; item = `Label` + right-aligned counter; selection = filter |
| Namespace panel | `widget.Form` (description Entry + button); rename/merge: `Entry` + `Button`; merge target in a `widget.SelectEntry` fed by existing namespaces |
| Archive namespace | `dialog.NewConfirm` (**addition**: the web UI has no confirmation) |
| Filters | `widget.Entry` (placeholder), `widget.Select` kind (6 values + "All kinds"), `widget.Select` archived |
| Memory cards | `widget.List` with variable height (`SetItemHeight`); metadata line in `RichText` or `Label`s colored by importance (theme); preview truncated to 3 lines |
| Pager | 2 buttons + label, hidden in search mode |
| New | `dialog.NewCustomConfirm` containing the form (namespace pre-filled with current ns or `global`, kind, default importance 2, title, tags, TTL, multiline content) |
| Detail (read) | `Label` (wrapping) / `RichText`; tags = low-contrast `widget.Button` → applies the tag filter |
| Detail (edit) | container toggle (read ↔ form); "Clear expiration" checkbox if `expires_at` is set |
| Similar | collapsible section, cards with `% match` and a "Supersede #id" button (confirm) |
| Links | rows: kind badge/`←` direction, `#id` hyperlink (jump), `×` button if outgoing and ≠ supersedes; add row `Select` + numeric `Entry` + button |
| History | `widget.Accordion` per snapshot; diff rendered in `widget.TextGrid` with green/red background styles (monospace), or raw text; global toggle button |
| Banner | bar at the top of the center pane (`canvas.Rectangle` + `Label`), auto-hide after 4 s for success |
| Theme | custom dark theme reusing the CSS palette (`--bg #0f172a`, `--panel #1e293b`, `--accent #38bdf8`, `--green`, `--amber`, `--red`); optionally also respect the system light mode |

Keyboard shortcuts (native bonus): `Ctrl+N` new memory, `Ctrl+F` focus
search, `Ctrl+S` save while editing, `Esc` cancel editing, `F5` refresh.

## 5. Phased development plan

Each phase = one PR to `main`, with green CI verified using `gh run watch`.

### Phase 0 — Shared refactor (root module, no Fyne) · ~1–2 days
- Create `internal/explorer` and `internal/bootstrap` (§3.3), move the logic there.
- Make `internal/ui` an adapter; no JSON API changes.
- Port `LineDiff` to Go + table tests (empty, identical, add, remove, 250,000 guard).
- Unit tests for `explorer` (ParseExpiration, Similar with/without semantic engine, Create with links).
- ✅ Criterion: `make all` green, `ui_test.go` unchanged and green.

### Phase 1 — GUI skeleton · ~1 day
- `gui/` module, `fyne.io/fyne/v2` (latest stable 2.x), `cmd/llm-memory-gui`
  accepting the same config flags as `llm-memory ui` (via `config.Register`).
- Window 1400×850, 3-column layout, theme, icon (convert `assets/logo.jpg` to PNG).
- Toolbar + stats loaded at startup.
- `core.Controller` + fake in-memory `Backend` for tests.
- ✅ Criterion: the window opens on a real database and displays the stats.

### Phase 2 — Read-only navigation · ~2 days
- Namespace list, filters, debounced search, pagination.
- Card list, selection → detail panel (metadata, clickable tags, content).
- Links (read + jump), history with diff/raw toggle.
- ✅ Criterion: all web read flows reproduced.

### Phase 3 — Memory mutations · ~2 days
- Creation (dialog), editing, archive/restore, GC.
- Find Similar + Supersede, adding/removing links.
- Success/error banner; coordinated refresh (stats + namespaces + list + detail)
  equivalent to the JS `refresh(id)`.
- ✅ Criterion: each action produces the same history entry as on the web.

### Phase 4 — Namespace management · ~1 day
- Description, rename, merge, archive (with confirmation), `global` protected.
- After rename/merge, the selection follows the new name (web behavior).

### Phase 5 — Polish · ~1–2 days
- Keyboard shortcuts, remembering window size / splits / last namespace (`fyne.Preferences`).
- Optional periodic refresh (MCP writes concurrently): button + 30 s timer, can be disabled.
- Error handling: locked DB, unreachable embeddings engine → silent FTS fallback + indicator.
- Accessibility: theme font sizes, keyboard focus in lists.

### Phase 6 — Packaging, CI, docs · ~1–2 days
- CI job `gui` (ubuntu/macos/windows matrix): `cd gui && go vet ./... && go test ./...`;
  on Ubuntu install `libgl1-mesa-dev xorg-dev`.
- Release: `llm-memory-gui` binaries via `fyne package` (or `fyne-cross` for
  linux/arm64), `.tar.xz` / `.app` / `.exe` artifacts; do not modify the existing
  `make release` target, add `make gui` / `make gui-release`.
- `Makefile`: `gui`, `gui-test` targets.
- README: "Desktop GUI" section, screenshot, Fyne badge.
- ✅ Criterion: release workflow produces the 3 OSes, CI verified via `gh`.

Total estimate: ~9–12 days.

## 6. Testing strategy

| Layer | Tool | Content |
|---|---|---|
| `internal/explorer` (root) | `go test -race` | business logic, diff, expiration, similar |
| `gui/internal/core` | `go test`, fake Backend | state transitions: filter → query, pagination, stale generation ignored, refresh after mutation, selection after rename |
| `gui/internal/view` | `fyne.io/fyne/v2/test` (headless driver) | `test.NewApp`, `test.Type`, `test.Tap`: typing search → list, clicking tag → filter, editing → `Update` called with the right `Patch` |
| Integration | temporary SQLite store (`t.TempDir()`) | create → edit → history flows |
| Parity | manual checklist from §2 on a demo database (`examples/`) | before each release |

## 7. Open questions

1. **Actor** of modifications: reuse `"ui"` or introduce `"gui"` (better traceability
   in `updated_by` / history)? Recommendation: `"gui"`.
2. Should there be an **HTTP client** mode (driving a remote `llm-memory ui`
   instance) from v1? Recommendation: no, keep the `Backend` interface to add it later.
3. Distribution: separate `llm-memory-gui` binary (recommended) or a `llm-memory gui`
   subcommand in a distinct CGO binary?
4. Additional confirmations (archive memory, supersede) not present in the web UI:
   add them to the web UI too to keep parity?

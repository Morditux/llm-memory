package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/Morditux/llm-memory/internal/config"
	"github.com/Morditux/llm-memory/internal/model2vec"
	"github.com/Morditux/llm-memory/internal/semantic"
	"github.com/Morditux/llm-memory/internal/store"
)

type clientCheck struct {
	Client  string `json:"client"`
	Kind    string `json:"kind"` // "mcp" or "hook"
	Path    string `json:"path"`
	Command string `json:"command"`
	OK      bool   `json:"ok"`
	Warning string `json:"warning,omitempty"`
}

type doctorReport struct {
	OK                 bool          `json:"ok"`
	Binary             string        `json:"binary"`
	Database           string        `json:"database"`
	FileBytes          int64         `json:"file_bytes"`
	Permissions        string        `json:"permissions"`
	PermissionsWarn    string        `json:"permissions_warning,omitempty"`
	SchemaVersion      int           `json:"schema_version"`
	LatestSchema       int           `json:"latest_schema"`
	Integrity          string        `json:"integrity"`
	Active             int           `json:"active"`
	Archived           int           `json:"archived"`
	ExpiredPendingGC   int           `json:"expired_pending_gc"`
	Namespace          string        `json:"namespace"`
	Embeddings         string        `json:"embeddings"`
	EmbeddingsProvider string        `json:"embeddings_provider,omitempty"`
	EmbeddingsURL      string        `json:"embeddings_url,omitempty"`
	EmbeddingsModel    string        `json:"embeddings_model,omitempty"`
	MissingEmbeddings  int           `json:"missing_embeddings,omitempty"`
	Clients            []clientCheck `json:"clients,omitempty"`
	Warnings           []string      `json:"warnings,omitempty"`
}

func checkPrivatePerms(dbPath string) (summary, warning string) {
	if runtime.GOOS == "windows" {
		return "n/a (Windows)", ""
	}
	dir := filepath.Dir(dbPath)
	dirFI, dirErr := os.Stat(dir)
	fileFI, fileErr := os.Stat(dbPath)
	var parts []string
	var warns []string
	if dirErr == nil {
		m := dirFI.Mode().Perm()
		parts = append(parts, fmt.Sprintf("dir %04o", m))
		if m&0o077 != 0 {
			warns = append(warns, fmt.Sprintf("directory %s is group/world-accessible (%04o, expected 0700)", dir, m))
		}
	}
	if fileErr == nil {
		m := fileFI.Mode().Perm()
		parts = append(parts, fmt.Sprintf("file %04o", m))
		if m&0o077 != 0 {
			warns = append(warns, fmt.Sprintf("database %s is group/world-accessible (%04o, expected 0600)", dbPath, m))
		}
	}
	if len(parts) == 0 {
		return "unknown", ""
	}
	return strings.Join(parts, ", "), strings.Join(warns, "; ")
}

func (a app) cmdDoctor(ctx context.Context, args []string) error {
	fs := a.newFlagSet("doctor")
	flags := config.Register(fs)
	asJSON := fs.Bool("json", false, "output as JSON")
	if _, err := parse(fs, args, 0, 0); err != nil {
		return err
	}
	st, cfg, err := a.openStore(ctx, flags)
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()

	bin, err := os.Executable()
	if err != nil || bin == "" {
		bin = "llm-memory"
	}
	sv, err := st.SchemaVersion(ctx)
	if err != nil {
		return err
	}
	stats, err := st.Stats(ctx)
	if err != nil {
		return err
	}
	expired, err := st.CountExpired(ctx, time.Now().UTC())
	if err != nil {
		return err
	}

	permSummary, permWarn := checkPrivatePerms(cfg.DB)
	rep := doctorReport{
		OK:               true,
		Binary:           bin,
		Database:         cfg.DB,
		FileBytes:        stats.FileBytes,
		Permissions:      permSummary,
		PermissionsWarn:  permWarn,
		SchemaVersion:    sv,
		LatestSchema:     store.LatestSchemaVersion(),
		Integrity:        "ok (SQLite + FTS5)",
		Active:           stats.Active,
		Archived:         stats.Archived,
		ExpiredPendingGC: expired,
		Namespace:        cfg.Namespace,
		Embeddings:       "disabled (full-text search only)",
	}
	if permWarn != "" {
		rep.Warnings = append(rep.Warnings, permWarn)
	}
	if expired > 0 {
		rep.Warnings = append(rep.Warnings, fmt.Sprintf("%d expired memories pending gc (run `llm-memory gc`)", expired))
	}
	rep.Clients = checkClientConfigs(a.env)
	for _, c := range rep.Clients {
		if c.Warning != "" {
			rep.Warnings = append(rep.Warnings, c.Warning)
		}
	}

	var checkErr error
	if err := st.IntegrityCheck(ctx); err != nil {
		rep.OK = false
		rep.Integrity = fmt.Sprintf("error (%v)", err)
		checkErr = err
	}

	if cfg.Embed.Enabled() {
		rep.EmbeddingsProvider = cfg.Embed.Provider
		if rep.EmbeddingsProvider == "" {
			rep.EmbeddingsProvider = config.EmbedProviderHTTP
		}
		rep.EmbeddingsURL = cfg.Embed.URL
		rep.EmbeddingsModel = cfg.Embed.Model
		missing, mErr := st.CountMissingEmbeddings(ctx, cfg.Embed.Model)
		if mErr == nil {
			rep.MissingEmbeddings = missing
			if missing > 0 {
				rep.Warnings = append(rep.Warnings, fmt.Sprintf("%d memories missing embeddings (run `llm-memory reindex`)", missing))
			}
		}
		if cfg.Embed.Provider == config.EmbedProviderModel2Vec {
			emb, err := model2vec.NewEmbedder(model2vec.Options{
				Model:    cfg.Embed.Model,
				CacheDir: cfg.Embed.CacheDir,
			})
			if err != nil {
				rep.OK = false
				rep.Embeddings = fmt.Sprintf("error (%v)", err)
				if checkErr == nil {
					checkErr = err
				}
			} else if dir, ready, err := emb.CheckLocal(); err != nil {
				rep.OK = false
				rep.Embeddings = fmt.Sprintf("error (%v)", err)
				if checkErr == nil {
					checkErr = err
				}
			} else if !ready {
				rep.Embeddings = fmt.Sprintf("not cached (model2vec %s, dir %s)", cfg.Embed.Model, dir)
				rep.Warnings = append(rep.Warnings, fmt.Sprintf("model2vec model %q is not cached yet (run `llm-memory reindex`)", cfg.Embed.Model))
			} else if _, err := emb.Embed(ctx, []string{"healthcheck"}); err != nil {
				rep.OK = false
				rep.Embeddings = fmt.Sprintf("error (model2vec %s, %v)", cfg.Embed.Model, err)
				if checkErr == nil {
					checkErr = err
				}
			} else {
				rep.Embeddings = fmt.Sprintf("ok (model2vec, model %s)", cfg.Embed.Model)
			}
		} else {
			client, err := semantic.NewClient(semantic.ClientConfig{
				URL: cfg.Embed.URL, Model: cfg.Embed.Model, APIKey: cfg.Embed.APIKey, Timeout: cfg.Embed.Timeout,
			})
			if err != nil {
				rep.OK = false
				rep.Embeddings = fmt.Sprintf("error (%v)", err)
				if checkErr == nil {
					checkErr = err
				}
			} else if _, err := client.Embed(ctx, []string{"healthcheck"}); err != nil {
				rep.OK = false
				rep.Embeddings = fmt.Sprintf("unreachable (%s, %v)", cfg.Embed.URL, err)
				if checkErr == nil {
					checkErr = err
				}
			} else {
				rep.Embeddings = fmt.Sprintf("ok (%s, model %s)", cfg.Embed.URL, cfg.Embed.Model)
			}
		}
	}

	if *asJSON {
		if err := writeJSON(a.stdout, rep); err != nil {
			return err
		}
		return checkErr
	}

	fmt.Fprintf(a.stdout, "Binary:      %s\n", rep.Binary)
	fmt.Fprintf(a.stdout, "Database:    %s (%s)\n", rep.Database, humanBytes(rep.FileBytes))
	fmt.Fprintf(a.stdout, "Permissions: %s\n", rep.Permissions)
	fmt.Fprintf(a.stdout, "Schema:      v%d (latest v%d)\n", rep.SchemaVersion, rep.LatestSchema)
	fmt.Fprintf(a.stdout, "Integrity:   %s\n", rep.Integrity)
	fmt.Fprintf(a.stdout, "Memories:    %d active, %d archived (%d expired pending gc)\n", rep.Active, rep.Archived, rep.ExpiredPendingGC)
	fmt.Fprintf(a.stdout, "Namespace:   %s\n", rep.Namespace)
	if cfg.Embed.Enabled() {
		fmt.Fprintf(a.stdout, "Embeddings:  %s (%d missing)\n", rep.Embeddings, rep.MissingEmbeddings)
	} else {
		fmt.Fprintf(a.stdout, "Embeddings:  %s\n", rep.Embeddings)
	}
	for _, c := range rep.Clients {
		status := "ok"
		if !c.OK {
			status = "broken"
		}
		fmt.Fprintf(a.stdout, "Client:      %s (%s) -> %s [%s]\n", c.Client, c.Kind, c.Command, status)
	}
	for _, w := range rep.Warnings {
		fmt.Fprintf(a.stdout, "Warning:     %s\n", w)
	}
	return checkErr
}

func checkClientConfigs(env config.Env) []clientCheck {
	var checks []clientCheck
	for _, client := range []string{"antigravity", "claude-desktop", "claude-code", "codex", "opencode"} {
		path, err := clientConfigPath(client, false, env)
		if err != nil {
			continue
		}
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var cmd string
		if client == "codex" {
			cmd = extractCodexCommand(string(data))
		} else {
			cmd = extractJSONMCPCommand(client, data)
		}
		if cmd == "" {
			continue
		}
		checks = append(checks, verifyCommand(client, "mcp", path, cmd))
	}
	for _, client := range hookClients {
		path, err := hookConfigPath(client, false, env)
		if err != nil {
			continue
		}
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		if client == "opencode" {
			if bin := extractOpenCodePluginBinary(data); bin != "" {
				checks = append(checks, verifyCommand(client, "hook", path, bin))
			}
			continue
		}
		for _, cmdLine := range extractHookCommands(client, data) {
			bin := firstShellToken(cmdLine)
			checks = append(checks, verifyCommand(client, "hook", path, bin))
		}
	}
	return checks
}

func verifyCommand(client, kind, path, cmd string) clientCheck {
	chk := clientCheck{Client: client, Kind: kind, Path: path, Command: cmd, OK: true}
	if cmd == "" {
		chk.OK = false
		chk.Warning = fmt.Sprintf("%s %s config (%s) has empty command", client, kind, path)
		return chk
	}
	if strings.ContainsAny(cmd, `/\`) {
		fi, err := os.Stat(cmd)
		if err != nil || fi.IsDir() {
			chk.OK = false
			chk.Warning = fmt.Sprintf("%s %s config (%s) points to missing binary %q", client, kind, path, cmd)
		}
		return chk
	}
	if _, err := exec.LookPath(cmd); err != nil {
		chk.OK = false
		chk.Warning = fmt.Sprintf("%s %s config (%s): %q not found in PATH", client, kind, path, cmd)
	}
	return chk
}

func extractJSONMCPCommand(client string, data []byte) string {
	var root map[string]any
	if _, err := decodeJSONC(data, &root); err != nil || root == nil {
		return ""
	}
	if client == "opencode" {
		mcpObj, _ := root["mcp"].(map[string]any)
		if mcpObj == nil {
			return ""
		}
		var entry map[string]any
		if servers, ok := mcpObj["servers"].(map[string]any); ok {
			entry, _ = servers["llm-memory"].(map[string]any)
		}
		if entry == nil {
			// Legacy OpenCode v1 fallback.
			entry, _ = mcpObj["llm-memory"].(map[string]any)
		}
		return extractCommandFromMCPEntry(entry)
	}
	sec, _ := root["mcpServers"].(map[string]any)
	entry, _ := sec["llm-memory"].(map[string]any)
	return extractCommandFromMCPEntry(entry)
}

func extractCommandFromMCPEntry(entry map[string]any) string {
	if entry == nil {
		return ""
	}
	if s, ok := entry["command"].(string); ok {
		return s
	}
	if arr, ok := entry["command"].([]any); ok && len(arr) > 0 {
		s, _ := arr[0].(string)
		return s
	}
	return ""
}

func extractOpenCodePluginBinary(data []byte) string {
	for line := range strings.SplitSeq(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(line)
		if after, ok := strings.CutPrefix(trimmed, "const BIN = "); ok {
			var bin string
			if err := json.Unmarshal([]byte(strings.TrimSpace(after)), &bin); err == nil {
				return bin
			}
		}
	}
	return ""
}

func extractCodexCommand(content string) string {
	inSection := false
	for _, line := range strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "[") {
			inSection = trimmed == "[mcp_servers.llm-memory]"
			continue
		}
		if !inSection {
			continue
		}
		if k, v, ok := strings.Cut(trimmed, "="); ok && strings.TrimSpace(k) == "command" {
			val := strings.TrimSpace(v)
			if unq, err := strconv.Unquote(val); err == nil {
				return unq
			}
			return strings.Trim(val, `"'`)
		}
	}
	return ""
}

func extractHookCommands(client string, data []byte) []string {
	var root map[string]any
	if err := json.Unmarshal(data, &root); err != nil {
		return nil
	}
	var cmds []string
	if client == "antigravity" {
		entry, _ := root["llm-memory"].(map[string]any)
		for _, rawList := range entry {
			list, _ := rawList.([]any)
			for _, item := range list {
				if hm, ok := item.(map[string]any); ok {
					if c, _ := hm["command"].(string); isOurHook(c) {
						cmds = append(cmds, c)
					}
				}
			}
		}
		return cmds
	}
	hooks, _ := root["hooks"].(map[string]any)
	for _, rawGroups := range hooks {
		groups, _ := rawGroups.([]any)
		for _, g := range groups {
			gm, _ := g.(map[string]any)
			hs, _ := gm["hooks"].([]any)
			for _, h := range hs {
				if hm, ok := h.(map[string]any); ok {
					if c, _ := hm["command"].(string); isOurHook(c) {
						cmds = append(cmds, c)
					}
				}
			}
		}
	}
	return cmds
}

func firstShellToken(cmd string) string {
	s := strings.TrimSpace(cmd)
	if s == "" {
		return ""
	}
	if s[0] == '\'' {
		var b strings.Builder
		for i := 1; i < len(s); i++ {
			if s[i] == '\'' {
				if strings.HasPrefix(s[i:], `'\''`) {
					b.WriteByte('\'')
					i += 3
					continue
				}
				return b.String()
			}
			b.WriteByte(s[i])
		}
		return b.String()
	}
	if s[0] == '"' {
		var b strings.Builder
		for i := 1; i < len(s); i++ {
			if s[i] == '\\' && i+1 < len(s) {
				i++
				b.WriteByte(s[i])
				continue
			}
			if s[i] == '"' {
				return b.String()
			}
			b.WriteByte(s[i])
		}
		return b.String()
	}
	tok, _, _ := strings.Cut(s, " ")
	return tok
}

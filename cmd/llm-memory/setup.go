package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/Morditux/llm-memory/internal/config"
	"github.com/Morditux/llm-memory/internal/model2vec"
)

const (
	defaultOllamaURL   = "http://localhost:11434/v1/embeddings"
	defaultOllamaModel = "nomic-embed-text"
)

func formatTOMLStringArray(items []string) string {
	quoted := make([]string, len(items))
	for i, item := range items {
		quoted[i] = strconv.Quote(item)
	}
	return "[" + strings.Join(quoted, ", ") + "]"
}

func opencodeConfigPath(project bool, env config.Env) (string, error) {
	if project {
		wd, err := resolveWd(env)
		if err != nil {
			return "", err
		}
		for _, cand := range []string{
			filepath.Join(wd, "opencode.jsonc"),
			filepath.Join(wd, "opencode.json"),
			filepath.Join(wd, ".opencode", "opencode.jsonc"),
			filepath.Join(wd, ".opencode", "opencode.json"),
		} {
			if _, err := os.Stat(cand); err == nil {
				return cand, nil
			}
		}
		return filepath.Join(wd, "opencode.json"), nil
	}
	home, err := env.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home directory: %w", err)
	}
	xdgConfig := env.Getenv("XDG_CONFIG_HOME")
	if xdgConfig == "" {
		xdgConfig = filepath.Join(home, ".config")
	}
	dir := filepath.Join(xdgConfig, "opencode")
	for _, name := range []string{"opencode.jsonc", "opencode.json"} {
		cand := filepath.Join(dir, name)
		if _, err := os.Stat(cand); err == nil {
			return cand, nil
		}
	}
	return filepath.Join(dir, "opencode.json"), nil
}

func clientConfigPath(client string, project bool, env config.Env) (string, error) {
	if project {
		switch client {
		case "opencode":
			return opencodeConfigPath(true, env)
		case "vscode":
			wd, err := resolveWd(env)
			if err != nil {
				return "", err
			}
			return filepath.Join(wd, ".vscode", "mcp.json"), nil
		case "claude-code":
			wd, err := resolveWd(env)
			if err != nil {
				return "", err
			}
			return filepath.Join(wd, ".mcp.json"), nil
		case "codex":
			wd, err := resolveWd(env)
			if err != nil {
				return "", err
			}
			return filepath.Join(wd, ".codex", "config.toml"), nil
		case "antigravity", "claude-desktop":
			return "", fmt.Errorf("--project is not supported for %s MCP config; use --config to specify a custom path", client)
		default:
			return "", fmt.Errorf("unknown client %q", client)
		}
	}
	home, err := env.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home directory: %w", err)
	}
	xdgConfig := env.Getenv("XDG_CONFIG_HOME")
	if xdgConfig == "" {
		xdgConfig = filepath.Join(home, ".config")
	}
	switch client {
	case "antigravity":
		return filepath.Join(home, ".gemini", "config", "mcp_config.json"), nil
	case "claude-desktop":
		switch runtime.GOOS {
		case "darwin":
			return filepath.Join(home, "Library", "Application Support", "Claude", "claude_desktop_config.json"), nil
		case "windows":
			appData := env.Getenv("APPDATA")
			if appData == "" {
				appData = filepath.Join(home, "AppData", "Roaming")
			}
			return filepath.Join(appData, "Claude", "claude_desktop_config.json"), nil
		default:
			return filepath.Join(xdgConfig, "Claude", "claude_desktop_config.json"), nil
		}
	case "claude-code":
		return filepath.Join(home, ".claude.json"), nil
	case "codex":
		return filepath.Join(home, ".codex", "config.toml"), nil
	case "opencode":
		return opencodeConfigPath(false, env)
	case "vscode":
		return filepath.Join(".vscode", "mcp.json"), nil
	default:
		return "", fmt.Errorf("unknown client %q", client)
	}
}

func patchJSONConfig(path, sectionKey, serverName string, entry, defaults map[string]any) error {
	return patchJSONFileWithWarn(path, nil, func(root map[string]any) error {
		for k, v := range defaults {
			if _, ok := root[k]; !ok {
				root[k] = v
			}
		}
		var section map[string]any
		if raw, ok := root[sectionKey]; ok && raw != nil {
			m, ok := raw.(map[string]any)
			if !ok {
				return fmt.Errorf("%q is not a JSON object", sectionKey)
			}
			section = m
		} else {
			section = map[string]any{}
			root[sectionKey] = section
		}
		section[serverName] = entry
		return nil
	})
}

func patchOpenCodeMCP(path string, entry map[string]any, warn io.Writer) error {
	return patchJSONFileWithWarn(path, warn, func(root map[string]any) error {
		if _, ok := root["$schema"]; !ok {
			root["$schema"] = "https://opencode.ai/config.json"
		}
		var mcpObj map[string]any
		if raw, ok := root["mcp"]; ok && raw != nil {
			m, ok := raw.(map[string]any)
			if !ok {
				return errors.New(`"mcp" is not a JSON object`)
			}
			mcpObj = m
		} else {
			mcpObj = map[string]any{}
			root["mcp"] = mcpObj
		}
		var servers map[string]any
		if raw, ok := mcpObj["servers"]; ok && raw != nil {
			m, ok := raw.(map[string]any)
			if !ok {
				return errors.New(`"mcp.servers" is not a JSON object`)
			}
			servers = m
		} else {
			servers = map[string]any{}
			mcpObj["servers"] = servers
		}
		servers["llm-memory"] = entry
		// Clean up legacy OpenCode v1 mcp.llm-memory entry if present.
		delete(mcpObj, "llm-memory")
		return nil
	})
}

func removeOpenCodeMCP(path string, warn io.Writer) error {
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return patchJSONFileWithWarn(path, warn, func(root map[string]any) error {
		raw, ok := root["mcp"]
		if !ok || raw == nil {
			return nil
		}
		mcpObj, ok := raw.(map[string]any)
		if !ok {
			return errors.New(`"mcp" is not a JSON object`)
		}
		if rawServers, ok := mcpObj["servers"]; ok && rawServers != nil {
			servers, ok := rawServers.(map[string]any)
			if !ok {
				return errors.New(`"mcp.servers" is not a JSON object`)
			}
			delete(servers, "llm-memory")
		}
		delete(mcpObj, "llm-memory")
		return nil
	})
}

func patchCodexTOML(path, block string) error {
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("read %s: %w", path, err)
	}
	content := strings.ReplaceAll(string(data), "\r\n", "\n")
	var updated string
	if strings.TrimSpace(content) == "" {
		updated = block
	} else {
		lines := strings.Split(content, "\n")
		start := -1
		end := len(lines)
		for i, line := range lines {
			trimmed := strings.TrimSpace(line)
			if start == -1 {
				if trimmed == "[mcp_servers.llm-memory]" {
					start = i
				}
				continue
			}
			if strings.HasPrefix(trimmed, "[") {
				end = i
				break
			}
		}
		if start >= 0 {
			var rebuilt []string
			rebuilt = append(rebuilt, lines[:start]...)
			rebuilt = append(rebuilt, strings.TrimRight(block, "\n"))
			if end < len(lines) {
				if strings.TrimSpace(lines[end]) != "" {
					rebuilt = append(rebuilt, "")
				}
				rebuilt = append(rebuilt, lines[end:]...)
			}
			updated = strings.Join(rebuilt, "\n")
			if !strings.HasSuffix(updated, "\n") {
				updated += "\n"
			}
		} else {
			updated = strings.TrimRight(content, "\n") + "\n\n" + block
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("create directory for %s: %w", path, err)
	}
	if err := os.WriteFile(path, []byte(updated), 0o644); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	return nil
}

func removeJSONConfig(path, sectionKey, serverName string) error {
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return patchJSONFile(path, func(root map[string]any) error {
		raw, ok := root[sectionKey]
		if !ok || raw == nil {
			return nil
		}
		sec, ok := raw.(map[string]any)
		if !ok {
			return fmt.Errorf("%q is not a JSON object", sectionKey)
		}
		delete(sec, serverName)
		return nil
	})
}

func removeCodexTOML(path string) error {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read %s: %w", path, err)
	}
	content := strings.ReplaceAll(string(data), "\r\n", "\n")
	lines := strings.Split(content, "\n")
	start := -1
	end := len(lines)
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if start == -1 {
			if trimmed == "[mcp_servers.llm-memory]" {
				start = i
			}
			continue
		}
		if strings.HasPrefix(trimmed, "[") {
			end = i
			break
		}
	}
	if start == -1 {
		return nil
	}
	for end < len(lines) && strings.TrimSpace(lines[end]) == "" {
		end++
	}
	rebuilt := append([]string{}, lines[:start]...)
	rebuilt = append(rebuilt, lines[end:]...)
	updated := strings.TrimRight(strings.Join(rebuilt, "\n"), "\n")
	if updated != "" {
		updated += "\n"
	}
	return os.WriteFile(path, []byte(updated), 0o644)
}

func (a app) cmdSetup(ctx context.Context, args []string) error {
	fs := a.newFlagSet("setup")
	flags := config.Register(fs)
	ollama := fs.Bool("ollama", false, "include local Ollama embeddings defaults ("+defaultOllamaModel+")")
	m2v := fs.Bool("model2vec", false, "include local Model2Vec embeddings defaults ("+config.DefaultModel2VecModel+", no external server)")
	write := fs.Bool("write", false, "patch the client configuration file directly")
	remove := fs.Bool("remove", false, "remove llm-memory from the client configuration file")
	project := fs.Bool("project", false, "target project-local configuration and instructions instead of global")
	noInstructions := fs.Bool("no-instructions", false, "do not update or remove client instruction files (AGENTS.md, CLAUDE.md, GEMINI.md)")
	noDownload := fs.Bool("no-download", false, "do not download the Model2Vec model during --write")
	cfgPath := fs.String("config", "", "override target config file path (with --write or --remove)")
	hooks := fs.Bool("hooks", false, "configure client hooks (antigravity, claude-code, codex, opencode)")
	eventsFlag := fs.String("events", hookEventSessionStart, "comma-separated hook events with --hooks: "+strings.Join(hookEvents, ", "))
	pos, err := parse(fs, args, 1, 1)
	if err != nil {
		return err
	}
	if *write && *remove {
		fmt.Fprintln(a.stderr, "cannot combine --write and --remove")
		return errUsage
	}
	if *ollama && *m2v {
		fmt.Fprintln(a.stderr, "cannot combine --ollama and --model2vec")
		return errUsage
	}
	if *m2v {
		if isSet(fs, "embed-provider") && !strings.EqualFold(strings.TrimSpace(fs.Lookup("embed-provider").Value.String()), config.EmbedProviderModel2Vec) {
			fmt.Fprintln(a.stderr, "cannot combine --model2vec with --embed-provider")
			return errUsage
		}
		embedURL := strings.TrimSpace(a.env.Getenv(config.EnvEmbedURL))
		if isSet(fs, "embed-url") {
			embedURL = strings.TrimSpace(fs.Lookup("embed-url").Value.String())
		}
		if embedURL != "" {
			fmt.Fprintln(a.stderr, "cannot combine --model2vec with --embed-url")
			return errUsage
		}
		_ = fs.Set("embed-provider", config.EmbedProviderModel2Vec)
	}
	if *ollama {
		if isSet(fs, "embed-provider") && !strings.EqualFold(strings.TrimSpace(fs.Lookup("embed-provider").Value.String()), config.EmbedProviderHTTP) {
			fmt.Fprintln(a.stderr, "cannot combine --ollama with --embed-provider")
			return errUsage
		}
		_ = fs.Set("embed-provider", config.EmbedProviderHTTP)
		if !isSet(fs, "embed-url") && strings.TrimSpace(a.env.Getenv(config.EnvEmbedURL)) == "" {
			_ = fs.Set("embed-url", defaultOllamaURL)
		}
		if !isSet(fs, "embed-model") && strings.TrimSpace(a.env.Getenv(config.EnvEmbedModel)) == "" {
			_ = fs.Set("embed-model", defaultOllamaModel)
		}
	}
	cfg, err := flags.Resolve(a.env)
	if err != nil {
		return err
	}
	bin := executablePath()
	client := strings.ToLower(pos[0])
	if *hooks {
		if *remove {
			return a.removeHooks(client, *project, *cfgPath)
		}
		var events []string
		if client == "opencode" && !isSet(fs, "events") {
			events = append([]string(nil), opencodeHookEvents...)
		} else {
			events, err = parseHookEvents(*eventsFlag)
			if err != nil {
				fmt.Fprintln(a.stderr, err)
				return errUsage
			}
		}
		if err := validateHookEvents(client, events); err != nil {
			fmt.Fprintln(a.stderr, err)
			return errUsage
		}
		return a.setupHooks(client, bin, cfg.DB, hookNamespace(fs, a.env), events, *write, *project, *cfgPath)
	}
	if *remove {
		target := *cfgPath
		if target == "" {
			target, err = clientConfigPath(client, *project, a.env)
			if err != nil {
				if !*project {
					fmt.Fprintf(a.stderr, "unknown client %q (expected antigravity, claude-desktop, claude-code, codex, opencode or vscode)\n", pos[0])
				} else {
					fmt.Fprintln(a.stderr, err)
				}
				return errUsage
			}
		}
		switch client {
		case "antigravity", "claude-desktop", "claude-code":
			err = removeJSONConfig(target, "mcpServers", "llm-memory")
		case "vscode":
			err = removeJSONConfig(target, "servers", "llm-memory")
		case "opencode":
			err = removeOpenCodeMCP(target, a.stderr)
		case "codex":
			err = removeCodexTOML(target)
		default:
			fmt.Fprintf(a.stderr, "unknown client %q (expected antigravity, claude-desktop, claude-code, codex, opencode or vscode)\n", pos[0])
			return errUsage
		}
		if err != nil {
			return err
		}
		fmt.Fprintf(a.stdout, "Removed llm-memory from %s (%s)\n", target, client)
		if !*noInstructions {
			if instrPath, supported, ierr := instructionFilePath(client, *project, a.env); ierr != nil {
				return ierr
			} else if supported {
				removed, rerr := removeInstructionBlock(instrPath)
				if rerr != nil {
					return rerr
				}
				if removed {
					fmt.Fprintf(a.stdout, "Removed llm-memory instructions from %s (%s)\n", instrPath, client)
				}
			}
		}
		return nil
	}

	srvArgs := []string{"serve", "--db", cfg.DB}
	if cfg.Namespace != config.DefaultNamespace {
		srvArgs = append(srvArgs, "--namespace", cfg.Namespace)
	}
	if cfg.Embed.Enabled() {
		if cfg.Embed.Provider == config.EmbedProviderModel2Vec {
			srvArgs = append(srvArgs, "--embed-provider", config.EmbedProviderModel2Vec, "--embed-model", cfg.Embed.Model)
			if isSet(fs, "embed-cache-dir") || strings.TrimSpace(a.env.Getenv(config.EnvEmbedCacheDir)) != "" {
				srvArgs = append(srvArgs, "--embed-cache-dir", cfg.Embed.CacheDir)
			}
		} else {
			srvArgs = append(srvArgs, "--embed-url", cfg.Embed.URL, "--embed-model", cfg.Embed.Model)
		}
	}

	if *write {
		switch client {
		case "antigravity", "claude-desktop", "claude-code", "vscode", "opencode", "codex":
		default:
			fmt.Fprintf(a.stderr, "unknown client %q (expected antigravity, claude-desktop, claude-code, codex, opencode or vscode)\n", pos[0])
			return errUsage
		}
		target := *cfgPath
		if target == "" {
			target, err = clientConfigPath(client, *project, a.env)
			if err != nil {
				if !*project {
					fmt.Fprintf(a.stderr, "unknown client %q (expected antigravity, claude-desktop, claude-code, codex, opencode or vscode)\n", pos[0])
				} else {
					fmt.Fprintln(a.stderr, err)
				}
				return errUsage
			}
		}
		switch client {
		case "antigravity", "claude-desktop", "claude-code":
			entry := map[string]any{"command": bin, "args": srvArgs}
			if err := patchJSONConfig(target, "mcpServers", "llm-memory", entry, nil); err != nil {
				return err
			}
		case "vscode":
			entry := map[string]any{"type": "stdio", "command": bin, "args": srvArgs}
			if err := patchJSONConfig(target, "servers", "llm-memory", entry, nil); err != nil {
				return err
			}
		case "opencode":
			entry := map[string]any{"type": "local", "command": append([]string{bin}, srvArgs...)}
			if err := patchOpenCodeMCP(target, entry, a.stderr); err != nil {
				return err
			}
		case "codex":
			block := fmt.Sprintf("[mcp_servers.llm-memory]\ncommand = %s\nargs = %s\n",
				strconv.Quote(bin), formatTOMLStringArray(srvArgs))
			if err := patchCodexTOML(target, block); err != nil {
				return err
			}
		}
		fmt.Fprintf(a.stdout, "Updated %s (%s)\n", target, client)
		if !*noInstructions {
			if instrPath, supported, ierr := instructionFilePath(client, *project, a.env); ierr != nil {
				return ierr
			} else if supported {
				if uerr := upsertInstructionBlock(instrPath); uerr != nil {
					return uerr
				}
				fmt.Fprintf(a.stdout, "Updated %s (%s instructions)\n", instrPath, client)
			}
		}
		if cfg.Embed.Provider == config.EmbedProviderModel2Vec && !*noDownload {
			logger := slog.New(slog.NewTextHandler(a.stderr, &slog.HandlerOptions{Level: cfg.LogLevel}))
			emb, err := model2vec.NewEmbedder(model2vec.Options{
				Model:    cfg.Embed.Model,
				CacheDir: cfg.Embed.CacheDir,
				BaseURL:  strings.TrimSpace(a.env.Getenv("HF_ENDPOINT")),
				Logger:   logger,
			})
			if err != nil {
				return fmt.Errorf("config written to %s, but prepare model2vec model %q failed: %w", target, cfg.Embed.Model, err)
			}
			modelDir, modelDownloaded, err := emb.Ensure(ctx)
			if err != nil {
				return fmt.Errorf("config written to %s, but prepare model2vec model %q failed: %w", target, cfg.Embed.Model, err)
			}
			if modelDownloaded {
				fmt.Fprintf(a.stdout, "Downloaded Model2Vec model %s to %s\n", cfg.Embed.Model, modelDir)
			} else {
				fmt.Fprintf(a.stdout, "Model2Vec model %s ready at %s\n", cfg.Embed.Model, modelDir)
			}
		}
		return nil
	}

	switch client {
	case "antigravity", "claude-desktop":
		out := map[string]any{
			"mcpServers": map[string]any{
				"llm-memory": map[string]any{
					"command": bin,
					"args":    srvArgs,
				},
			},
		}
		return writeJSON(a.stdout, out)
	case "vscode":
		out := map[string]any{
			"servers": map[string]any{
				"llm-memory": map[string]any{
					"type":    "stdio",
					"command": bin,
					"args":    srvArgs,
				},
			},
		}
		return writeJSON(a.stdout, out)
	case "claude-code":
		fmt.Fprintf(a.stdout, "claude mcp add --scope user llm-memory -- %s %s\n", bin, strings.Join(srvArgs, " "))
		return nil
	case "codex":
		fmt.Fprintf(a.stdout, "[mcp_servers.llm-memory]\ncommand = %s\nargs = %s\n",
			strconv.Quote(bin), formatTOMLStringArray(srvArgs))
		return nil
	case "opencode":
		cmd := append([]string{bin}, srvArgs...)
		out := map[string]any{
			"$schema": "https://opencode.ai/config.json",
			"mcp": map[string]any{
				"servers": map[string]any{
					"llm-memory": map[string]any{
						"type":    "local",
						"command": cmd,
					},
				},
			},
		}
		return writeJSON(a.stdout, out)
	default:
		fmt.Fprintf(a.stderr, "unknown client %q (expected antigravity, claude-desktop, claude-code, codex, opencode or vscode)\n", pos[0])
		return errUsage
	}
}

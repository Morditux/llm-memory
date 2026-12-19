package main

import (
	"context"
	"fmt"
	"strings"
)

func (a app) cmdCompletion(_ context.Context, args []string) error {
	fs := a.newFlagSet("completion")
	pos, err := parse(fs, args, 1, 1)
	if err != nil {
		return err
	}
	shell := strings.ToLower(pos[0])
	switch shell {
	case "bash":
		_, err = fmt.Fprint(a.stdout, bashCompletion)
		return err
	case "zsh":
		_, err = fmt.Fprint(a.stdout, zshCompletion)
		return err
	case "fish":
		_, err = fmt.Fprint(a.stdout, fishCompletion)
		return err
	default:
		fmt.Fprintf(a.stderr, "unsupported shell %q (expected bash, zsh or fish)\n", pos[0])
		return errUsage
	}
}

const bashCompletion = `_llm_memory() {
  local cur prev cmds
  COMPREPLY=()
  cur="${COMP_WORDS[COMP_CWORD]}"
  prev="${COMP_WORDS[COMP_CWORD-1]}"
  cmds="serve context hook remember update forget handoff list show search restore purge export import stats reindex namespace gc doctor review backup setup ui completion version help"
  if [[ ${COMP_CWORD} -eq 1 ]]; then
    COMPREPLY=( $(compgen -W "${cmds}" -- "${cur}") )
    return 0
  fi
  case "${COMP_WORDS[1]}" in
    namespace)
      if [[ ${COMP_CWORD} -eq 2 ]]; then
        COMPREPLY=( $(compgen -W "list rename merge archive" -- "${cur}") )
      fi
      ;;
    setup)
      COMPREPLY=( $(compgen -W "antigravity claude-desktop claude-code codex opencode vscode --hooks --write --remove --project --no-instructions --no-download --model2vec --ollama --events --config" -- "${cur}") )
      ;;
    hook)
      COMPREPLY=( $(compgen -W "antigravity claude-code codex opencode --event --events --write --remove --project --max-chars --focus --config" -- "${cur}") )
      ;;
    completion)
      COMPREPLY=( $(compgen -W "bash zsh fish" -- "${cur}") )
      ;;
    *)
      if [[ "${cur}" == -* ]]; then
        COMPREPLY=( $(compgen -W "--db --namespace --source --log-level --json --help" -- "${cur}") )
      fi
      ;;
  esac
}
complete -F _llm_memory llm-memory
`

const zshCompletion = `#compdef llm-memory

_llm-memory() {
  local -a commands
  commands=(
    'serve:start the MCP server (stdio or Streamable HTTP)'
    'context:print the briefing get_context would return'
    'hook:lifecycle hook entry point'
    'remember:create a memory'
    'update:modify an active memory'
    'forget:archive one or more memories'
    'handoff:write a handoff for the next assistant'
    'list:list memories'
    'show:full content, links and history of a memory'
    'search:full-text / semantic search'
    'restore:un-archive a memory'
    'purge:permanently delete archived memories'
    'export:JSON export'
    'import:import a JSON export'
    'stats:database statistics'
    'reindex:compute embeddings'
    'namespace:manage namespaces'
    'gc:archive expired memories'
    'doctor:check database integrity, permissions, embeddings and clients'
    'review:audit memory hygiene (duplicates, stale items, broken dependencies, budget)'
    'backup:hot SQLite backup'
    'setup:configure MCP clients or hooks'
    'ui:start local web explorer'
    'completion:print shell completion script'
    'version:version and schema version'
    'help:show usage'
  )
  if (( CURRENT == 2 )); then
    _describe 'command' commands
    return
  fi
  case "${words[2]}" in
    namespace)
      _values 'subcommand' list rename merge archive
      ;;
    setup)
      _values 'client' antigravity claude-desktop claude-code codex opencode vscode
      ;;
    hook)
      _values 'client' antigravity claude-code codex opencode
      ;;
    completion)
      _values 'shell' bash zsh fish
      ;;
  esac
}

_llm-memory "$@"
`

const fishCompletion = `set -l cmds serve context hook remember update forget handoff list show search restore purge export import stats reindex namespace gc doctor review backup setup ui completion version help
complete -c llm-memory -f
complete -c llm-memory -n "not __fish_seen_subcommand_from $cmds" -a "$cmds"
complete -c llm-memory -n "__fish_seen_subcommand_from namespace" -a "list rename merge archive"
complete -c llm-memory -n "__fish_seen_subcommand_from setup" -a "antigravity claude-desktop claude-code codex opencode vscode"
complete -c llm-memory -n "__fish_seen_subcommand_from hook" -a "antigravity claude-code codex opencode"
complete -c llm-memory -n "__fish_seen_subcommand_from completion" -a "bash zsh fish"
`

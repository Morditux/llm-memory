package config

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"strings"

	"github.com/Morditux/llm-memory/internal/gitrepo"
)

const EnvGitRoot = "LLM_MEMORY_GIT_ROOT"

func projectDir(env Env) string {
	if root := env.Getenv(EnvGitRoot); root != "" && root != "-" {
		return root
	}
	wd := env.Getwd
	if wd == nil {
		wd = os.Getwd
	}
	dir, err := wd()
	if err != nil {
		return ""
	}
	return dir
}

// GitProject binds an explicit root to the selected namespace. Otherwise
// only the locally detected project may read Git metadata.
func (cfg Config) GitProject(env Env) gitrepo.Project {
	if env.Getenv(EnvGitRoot) == "-" {
		return gitrepo.Project{}
	}
	dir := projectDir(env)
	if dir == "" {
		return gitrepo.Project{}
	}
	ns := cfg.Namespace
	if env.Getenv(EnvGitRoot) == "" && !cfg.BranchScoped {
		ns = DetectNamespace(dir)
	}
	return gitrepo.Project{Dir: dir, Namespace: ns}
}

func branchNamespace(env Env) (string, error) {
	p := gitrepo.Project{Dir: projectDir(env)}
	if env.Getenv(EnvGitRoot) == "-" || p.Dir == "" {
		return "", fmt.Errorf("auto-branch requires a Git working directory")
	}
	base := DetectNamespace(p.Dir)
	branch := p.Branch(context.Background())
	if branch == "" || base == "" || base == DefaultNamespace {
		return "", fmt.Errorf("auto-branch requires a named Git branch and a project namespace")
	}
	// Keep slash/case variants and long names distinct after normalization.
	digest := sha256.Sum256([]byte(base + "\x00" + branch))
	label := sanitizeNamespace(branch)
	if label == "" {
		label = "branch"
	}
	return fmt.Sprintf("%s-%s-%x", strings.TrimRight(base[:min(len(base), 30)], "-"), strings.TrimRight(label[:min(len(label), 20)], "-"), digest[:6]), nil
}

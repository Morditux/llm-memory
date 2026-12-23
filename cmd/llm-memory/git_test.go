package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestGitContextAndBranches(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("requires git")
	}
	root := t.TempDir()
	db := filepath.Join(root, "test.db")
	dir := filepath.Join(root, "demo")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "user.name=Test", "-c", "user.email=test@example.com", "-c", "commit.gpgsign=false", "-c", "core.hooksPath=" + filepath.Join(root, "hooks")}, args...)...)
		for _, v := range os.Environ() {
			if !strings.HasPrefix(strings.ToUpper(v), "GIT_") {
				cmd.Env = append(cmd.Env, v)
			}
		}
		data, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %s (%v)", args, data, err)
		}
		return strings.TrimSpace(string(data))
	}
	git("init", "-b", "main")
	runCLI := func(cmd, ns string, args ...string) string {
		t.Helper()
		return cliOK(t, append([]string{cmd, "--namespace", ns, "--db", db}, args...)...)
	}
	// An unborn branch must not prevent a handoff.
	runCLI("handoff", "auto", "empty repo")
	git("commit", "--allow-empty", "-m", "first")
	head := git("rev-parse", "HEAD")
	if out := runCLI("handoff", "auto", "--json", "working"); !strings.Contains(out, "git-commit:"+head) {
		t.Fatal(out)
	}
	if out := runCLI("context", "auto"); !strings.Contains(out, "(unchanged)") {
		t.Fatal(out)
	}
	if out := runCLI("handoff", "other", "--json", "different project"); strings.Contains(out, head) {
		t.Fatal(out)
	}
	runCLI("remember", "auto", "--kind", "decision", "--git-commit", "HEAD", "--git-file", "src/File A.go", "--git-file", "notes.md", "decision text")
	if out := runCLI("search", "auto", "--git-file", "src/File A.go", "--git-commit", head); !strings.Contains(out, "decision text") {
		t.Fatal(out)
	}
	if out := runCLI("search", "auto", "--git-file", "src/file A.go"); strings.Contains(out, "decision text") {
		t.Fatal(out)
	}
	runCLI("handoff", "auto-branch", "main only")
	git("commit", "--allow-empty", "-m", "second")
	if out := runCLI("context", "auto"); !strings.Contains(out, "1 new, 0 no longer reachable") {
		t.Fatal(out)
	}
	git("checkout", "-b", "feature/One", head)
	if out := runCLI("context", "auto-branch"); strings.Contains(out, "main only") {
		t.Fatal(out)
	}
	runCLI("handoff", "auto-branch", "feature only")
	git("commit", "--allow-empty", "-m", "side")
	runCLI("handoff", "auto", "side handoff")
	git("checkout", "main")
	if out := runCLI("context", "auto"); !strings.Contains(out, "1 new, 1 no longer reachable") {
		t.Fatal(out)
	}
	if out := runCLI("context", "auto-branch"); !strings.Contains(out, "main only") || strings.Contains(out, "feature only") {
		t.Fatal(out)
	}
	git("checkout", "--detach", head)
	if r := cli(t, "", "context", "--db", db, "--namespace", "auto-branch"); r.err == nil {
		t.Fatal("detached auto-branch must fail")
	}
}

// Package gitrepo reads local Git metadata. The working directory is supplied
// by the host, never by MCP tool arguments or a stored memory.
package gitrepo

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Project binds one working directory to one project namespace.
type Project struct {
	Dir       string
	Namespace string
}

const CommitPrefix = "git-commit:"

var objectID = regexp.MustCompile("^(?:[0-9a-f]{40}|[0-9a-f]{64})$")

func (p Project) run(ctx context.Context, args ...string) string {
	if p.Dir == "" {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = p.Dir
	// Do not let inherited Git environment redirect a hook to another
	// repository. A partial clone must never fetch missing objects here.
	for _, env := range os.Environ() {
		if !strings.HasPrefix(strings.ToUpper(env), "GIT_") {
			cmd.Env = append(cmd.Env, env)
		}
	}
	cmd.Env = append(cmd.Env, "GIT_NO_LAZY_FETCH=1", "GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0", "GIT_ALLOW_PROTOCOL=")
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func (p Project) Branch(ctx context.Context) string {
	return p.run(ctx, "symbolic-ref", "--quiet", "--short", "HEAD")
}

func (p Project) Head(ctx context.Context, ns string) string {
	if ns != p.Namespace || ns == "" || ns == "global" {
		return ""
	}
	id := p.run(ctx, "rev-parse", "--verify", "HEAD^{commit}")
	if !objectID.MatchString(id) {
		return ""
	}
	return id
}

func (p Project) HandoffTags(ctx context.Context, ns string) []string {
	if head := p.Head(ctx, ns); head != "" {
		return []string{CommitPrefix + head}
	}
	return nil
}

// References accepts only full object IDs or HEAD. No user-supplied
// revision expression or path is passed to Git.
func (p Project) References(ctx context.Context, ns, revision string, files []string) ([]string, error) {
	var tags []string
	if len(files) > 32 {
		return nil, fmt.Errorf("at most 32 git files per memory")
	}
	if strings.EqualFold(revision, "HEAD") {
		revision = p.Head(ctx, ns)
		if revision == "" {
			return nil, fmt.Errorf("git HEAD unavailable for namespace %q", ns)
		}
	}
	if revision != "" {
		revision = strings.ToLower(revision)
		if !objectID.MatchString(revision) {
			return nil, fmt.Errorf("git commit must be HEAD or a full hexadecimal object ID")
		}
		tags = append(tags, CommitPrefix+revision)
	}
	for _, file := range files {
		if file == "." || !fs.ValidPath(file) || !filepath.IsLocal(file) || strings.ContainsAny(file, "\\:\x00\r\n") || len(file) > 512 {
			return nil, fmt.Errorf("git files must be repository-relative slash paths of at most 512 bytes")
		}
		// Store exact byte case despite normal tag lowercasing and splitting.
		var b strings.Builder
		b.WriteString("git-file:")
		for i := range len(file) {
			c := file[i]
			if c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || strings.ContainsRune("/._-", rune(c)) {
				b.WriteByte(c)
			} else {
				fmt.Fprintf(&b, "%%%02x", c)
			}
		}
		tags = append(tags, b.String())
	}
	return tags, nil
}

// Difference reports changes in reachability, including rewinds and
// diverged histories. Commit messages are never injected into the briefing.
func (p Project) Difference(ctx context.Context, ns string, tags []string) (string, bool) {
	for _, tag := range tags {
		old, ok := strings.CutPrefix(tag, CommitPrefix)
		if !ok || !objectID.MatchString(old) {
			continue
		}
		head := p.Head(ctx, ns)
		if head == "" {
			return "", false
		}
		label := fmt.Sprintf("Git HEAD %s", head[:12])
		if head == old {
			return label + " (unchanged)", false
		}
		label = fmt.Sprintf("Git %s → %s", old[:12], head[:12])
		counts := strings.Fields(p.run(ctx, "rev-list", "--left-right", "--count", old+"..."+head, "--"))
		if len(counts) != 2 {
			return label + " (history unavailable)", true
		}
		lost, err1 := strconv.Atoi(counts[0])
		added, err2 := strconv.Atoi(counts[1])
		if err1 != nil || err2 != nil {
			return label + " (history unavailable)", true
		}
		return fmt.Sprintf("%s (%d new, %d no longer reachable)", label, added, lost), true
	}
	return "", false
}

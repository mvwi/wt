package cmd

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mvwi/wt/internal/git"
)

// A rebase detaches HEAD until it ends. The prompt must still show the PR of
// the branch being rebased.
func TestPromptKeepsPRMidRebase(t *testing.T) {
	main, run := guardRepo(t)
	path := filepath.Join(filepath.Dir(main), "wt-repo-a")
	run(main, "worktree", "add", "-q", "-b", "me/a", path, "main")
	run(path, "commit", "-q", "--allow-empty", "-m", "work")

	cache, err := prCachePath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(cache), 0o755); err != nil {
		t.Fatal(err)
	}
	data := fmt.Sprintf(`{%q:{"me/a":{"number":12,"ci":"pass"}}}`, main)
	if err := os.WriteFile(cache, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}

	t.Chdir(path)
	if got := promptSegment(); !strings.Contains(got, "#12") {
		t.Fatalf("prompt before the rebase = %q, want #12", got)
	}
	// The exec step fails, so the rebase stops with HEAD detached.
	_, _ = git.RunIn(path, "-c", "user.name=t", "-c", "user.email=t@t", "rebase", "-x", "false", "HEAD~1")
	if on, _ := git.RebaseStateIn(path); !on {
		t.Fatal("setup: no rebase under way")
	}
	if got := promptSegment(); !strings.Contains(got, "#12") {
		t.Errorf("prompt mid-rebase = %q, want #12", got)
	}
}

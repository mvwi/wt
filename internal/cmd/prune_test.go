package cmd

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/mvwi/wt/internal/git"
	"github.com/mvwi/wt/internal/ui"
)

// pruneRepo is guardRepo with local_base on, so a branch landed on local main
// is stale without GitHub, and a `gh` on PATH that finds no PRs. It answers
// -y to prompts. landed adds a worktree whose one commit is on main.
func pruneRepo(t *testing.T) (main string, run func(dir string, args ...string), landed func(name string) string) {
	t.Helper()
	main, run = guardRepo(t)
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte("#!/bin/sh\necho '[]'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	if err := os.WriteFile(filepath.Join(main, ".wt.toml"), []byte("local_base = true\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	oldYes, oldDry := ui.YesFlag, pruneDryRun
	ui.YesFlag = true
	t.Cleanup(func() { ui.YesFlag, pruneDryRun = oldYes, oldDry })

	landed = func(name string) string {
		t.Helper()
		path := filepath.Join(filepath.Dir(main), "wt-repo-"+name)
		run(main, "worktree", "add", "-q", "-b", "me/"+name, path, "main")
		run(path, "commit", "-q", "--allow-empty", "-m", name)
		run(main, "merge", "-q", "--no-ff", "-m", "land "+name, "me/"+name)
		return path
	}
	return main, run, landed
}

// The shell's cwd can reach a worktree through a symlink (/tmp on macOS).
// prune must still see it as the current worktree and leave it alone.
func TestPruneKeepsCurrentWorktreeThroughSymlink(t *testing.T) {
	main, _, landed := pruneRepo(t)
	a, b := landed("a"), landed("b")

	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(filepath.Dir(main), link); err != nil {
		t.Fatal(err)
	}
	t.Chdir(filepath.Join(link, filepath.Base(a)))

	if err := runPrune(pruneCmd, nil); err != nil {
		t.Fatal(err)
	}
	if !isDir(a) || !git.BranchExists("me/a") {
		t.Error("prune removed the worktree it was run from")
	}
	if isDir(b) {
		t.Error("prune kept a stale worktree that is not the current one")
	}
}

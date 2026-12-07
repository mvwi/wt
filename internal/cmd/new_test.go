package cmd

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/mvwi/wt/internal/config"
	"github.com/mvwi/wt/internal/git"
)

// newRepo makes a repo with one commit, chdirs into it and returns a context
// for it. run runs git in the repo.
func newRepo(t *testing.T) (ctx *cmdContext, run func(args ...string)) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	main := filepath.Join(root, "repo")
	mkdir(t, main)
	run = func(args ...string) {
		t.Helper()
		if _, err := git.RunIn(main, append([]string{"-c", "user.name=t", "-c", "user.email=t@t"}, args...)...); err != nil {
			t.Fatal(err)
		}
	}
	run("init", "-q", "-b", "main")
	run("commit", "-q", "--allow-empty", "-m", "init")
	t.Chdir(main)
	local := true
	return &cmdContext{
		Config:       &config.Config{BaseBranch: "main", Remote: "origin", LocalBase: &local},
		RepoName:     "repo",
		MainWorktree: main,
		ParentDir:    root,
		Username:     "me",
	}, run
}

// A create that fails after git made the branch must not leave the branch:
// the next `wt new` would refuse with "branch already exists".
func TestNewFailureLeavesNoBranch(t *testing.T) {
	ctx, _ := newRepo(t)
	path := ctx.worktreePath("feat")
	mkdir(t, filepath.Dir(path))
	writeFile(t, path, "a file where the worktree should go")

	if err := newFromBase(ctx, "feat"); err == nil {
		t.Fatal("newFromBase succeeded over an existing file")
	}
	if git.BranchExists("me/feat") {
		t.Error("the failed create left branch me/feat behind")
	}

	// With the file gone the same name works.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := newFromBase(ctx, "feat"); err != nil {
		t.Fatalf("retry failed: %v", err)
	}
}

// `wt pull upstream/x` must start from upstream/x, not origin/upstream/x.
func TestCreateFromOtherRemote(t *testing.T) {
	ctx, run := newRepo(t)
	run("update-ref", "refs/remotes/upstream/topic", "HEAD")

	if err := createWorktreeFromRemote(ctx, "topic", "upstream/topic", 0); err != nil {
		t.Fatal(err)
	}
	if got := worktreeForBranch("topic"); got != ctx.worktreePath("topic") {
		t.Errorf("branch topic is checked out at %q, want %q", got, ctx.worktreePath("topic"))
	}
}

package cmd

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mvwi/wt/internal/config"
	"github.com/mvwi/wt/internal/git"
	"github.com/mvwi/wt/internal/ui"
)

// close, prune and the dashboard all remove worktrees through closeWorktree,
// so hooks and the branch delete must happen there.
func TestCloseWorktree(t *testing.T) {
	main, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) {
		t.Helper()
		if _, err := git.RunIn(main, append([]string{"-c", "user.name=t", "-c", "user.email=t@t"}, args...)...); err != nil {
			t.Fatal(err)
		}
	}
	run("init", "-q", "-b", "main")
	run("commit", "-q", "--allow-empty", "-m", "init")
	t.Chdir(main)

	add := func(name string) string {
		path := filepath.Join(filepath.Dir(main), "wt-"+filepath.Base(main), name)
		run("worktree", "add", "-q", "-b", "me/"+name, path)
		return path
	}
	ctx := &cmdContext{
		Config:       &config.Config{BaseBranch: "main", Remote: "origin"},
		RepoName:     filepath.Base(main),
		MainWorktree: main,
		ParentDir:    filepath.Dir(main),
	}
	ctx.Config.Hooks.PreClose = []string{`echo "$WT_NAME" > "$WT_MAIN/pre"`}
	ctx.Config.Hooks.PostClose = []string{`pwd > post`}

	path := add("a")
	// discard: this repo has no origin/main, so every commit counts as unsaved.
	deleted, err := closeWorktree(ctx, path, "me/a", true, true)
	if err != nil || !deleted {
		t.Fatalf("closeWorktree = %v, %v; want true, nil", deleted, err)
	}
	if isDir(path) || git.BranchExists("me/a") {
		t.Error("worktree or branch is still there")
	}
	if got, _ := os.ReadFile(filepath.Join(main, "pre")); string(got) != "a\n" {
		t.Errorf("pre_close hook saw WT_NAME %q, want a", got)
	}
	if got, _ := os.ReadFile(filepath.Join(main, "post")); string(got) != main+"\n" {
		t.Errorf("post_close hook ran in %q, want the main worktree", got)
	}

	// A failing pre_close hook stops the close.
	path = add("b")
	ctx.Config.Hooks.PreClose = []string{"exit 1"}
	if _, err := closeWorktree(ctx, path, "me/b", false, true); err == nil {
		t.Error("failing pre_close hook returned nil")
	}
	if !isDir(path) || !git.BranchExists("me/b") {
		t.Error("worktree was removed although pre_close failed")
	}
}

// guardRepo makes a clone of a bare "remote" with one commit on main, so
// origin/main exists. It sets HOME so no global config or hooks apply.
func guardRepo(t *testing.T) (main string, run func(dir string, args ...string)) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", root)
	run = func(dir string, args ...string) {
		t.Helper()
		if _, err := git.RunIn(dir, append([]string{"-c", "user.name=t", "-c", "user.email=t@t"}, args...)...); err != nil {
			t.Fatal(err)
		}
	}
	remote := filepath.Join(root, "remote.git")
	main = filepath.Join(root, "repo")
	run(root, "init", "-q", "--bare", "-b", "main", remote)
	run(root, "clone", "-q", remote, main)
	run(main, "config", "user.name", "t")
	run(main, "commit", "-q", "--allow-empty", "-m", "init")
	run(main, "push", "-q", "origin", "main")
	t.Chdir(main)
	return main, run
}

// close -y must refuse a branch whose commits exist nowhere else, even when
// the branch has no upstream to count against.
func TestCloseRefusesUnsavedCommits(t *testing.T) {
	main, run := guardRepo(t)
	oldYes := ui.YesFlag
	ui.YesFlag = true
	t.Cleanup(func() { ui.YesFlag = oldYes })

	path := filepath.Join(filepath.Dir(main), "wt-repo-a")
	run(main, "worktree", "add", "-q", "-b", "me/a", path, "main") // local start point: no upstream
	run(path, "commit", "-q", "--allow-empty", "-m", "work")

	if err := runClose(closeCmd, []string{"a"}); !errors.Is(err, ui.ErrNeedsForce) {
		t.Fatalf("close -y with an unsaved commit = %v, want ErrNeedsForce", err)
	}
	if !isDir(path) || !git.BranchExists("me/a") {
		t.Fatal("close removed work it was told not to discard")
	}

	// Once the commit is on origin/main, nothing is lost and close goes ahead.
	run(path, "push", "-q", "origin", "HEAD:main")
	if err := runClose(closeCmd, []string{"a"}); err != nil {
		t.Fatalf("close -y of a merged branch = %v, want nil", err)
	}
	if isDir(path) || git.BranchExists("me/a") {
		t.Error("merged worktree or branch is still there")
	}
}

// With local_base on, the trunk is local main: close keeps unlanded work,
// lets landed work go though it was never pushed, prune counts a landed
// branch as stale, and submit won't push while main holds unpushed commits.
func TestLocalBase(t *testing.T) {
	main, run := guardRepo(t)
	if err := os.WriteFile(filepath.Join(main, ".wt.toml"), []byte("local_base = true\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run(main, "commit", "-q", "--allow-empty", "-m", "landed, not pushed")
	oldYes := ui.YesFlag
	ui.YesFlag = true
	t.Cleanup(func() { ui.YesFlag = oldYes })

	ctx, err := newContext()
	if err != nil {
		t.Fatal(err)
	}
	if got := ctx.baseRef(); got != "main" {
		t.Errorf("baseRef = %q, want main", got)
	}
	if n, ok := ctx.baseUnpushed(); !ok || n != 1 {
		t.Errorf("baseUnpushed = %d, %v; want 1, true", n, ok)
	}

	path := filepath.Join(filepath.Dir(main), "wt-repo-a")
	run(main, "worktree", "add", "-q", "-b", "me/a", path, ctx.baseRef())
	run(path, "commit", "-q", "--allow-empty", "-m", "work")

	t.Chdir(path)
	if err := runSubmit(submitCmd, nil); err == nil || !strings.Contains(err.Error(), "1 unpushed commit") {
		t.Errorf("submit with unpushed main = %v, want a refusal", err)
	}
	t.Chdir(main)

	if err := runClose(closeCmd, []string{"a"}); !errors.Is(err, ui.ErrNeedsForce) {
		t.Fatalf("close -y with an unlanded commit = %v, want ErrNeedsForce", err)
	}
	if !git.BranchExists("me/a") {
		t.Fatal("close deleted an unlanded branch")
	}

	run(main, "merge", "-q", "--ff-only", "me/a")
	reasons, err := mergedReasons(ctx, []string{"me/a"})
	if err != nil || reasons["me/a"] != "merged into main" {
		t.Errorf("mergedReasons = %v, %v; want me/a merged into main", reasons, err)
	}
	if err := runClose(closeCmd, []string{"a"}); err != nil {
		t.Fatalf("close -y of a landed branch = %v, want nil", err)
	}
	if git.BranchExists("me/a") {
		t.Error("landed branch is still there")
	}
}

// The base branch can be checked out in a linked worktree. Closing that
// worktree must leave the branch: with local_base it is the trunk, and its
// commits may exist nowhere else.
func TestCloseKeepsBaseBranch(t *testing.T) {
	main, run := guardRepo(t)
	if err := os.WriteFile(filepath.Join(main, ".wt.toml"), []byte("local_base = true\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	oldYes := ui.YesFlag
	ui.YesFlag = true
	t.Cleanup(func() { ui.YesFlag = oldYes })

	run(main, "checkout", "-q", "-b", "parked")
	path := filepath.Join(filepath.Dir(main), "wt-repo", "trunk")
	run(main, "worktree", "add", "-q", path, "main")
	run(path, "commit", "-q", "--allow-empty", "-m", "trunk work, never pushed")

	if err := runClose(closeCmd, []string{"trunk"}); err != nil {
		t.Fatalf("close = %v, want nil", err)
	}
	if isDir(path) {
		t.Error("worktree is still there")
	}
	if !git.BranchExists("main") {
		t.Error("close deleted the base branch")
	}
}

// midRebase makes a worktree for me/a that is stopped in a conflicted rebase
// onto origin/main, and returns its path.
func midRebase(t *testing.T, main string, run func(dir string, args ...string)) string {
	t.Helper()
	path := filepath.Join(filepath.Dir(main), "wt-repo", "a")
	run(main, "worktree", "add", "-q", "-b", "me/a", path, "main")
	for dir, text := range map[string]string{path: "mine", main: "theirs"} {
		if err := os.WriteFile(filepath.Join(dir, "f"), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		run(dir, "add", "f")
		run(dir, "commit", "-q", "-m", text)
	}
	run(main, "push", "-q", "origin", "main")
	_ = git.RebaseIn(path, "origin/main")
	if rebasing, branch := git.RebaseStateIn(path); !rebasing || branch != "me/a" {
		t.Fatalf("RebaseStateIn = %v, %q; want a rebase of me/a", rebasing, branch)
	}
	return path
}

// A mid-rebase worktree's branch still points at the pre-rebase commits, so
// whoever removes the worktree, the branch stays.
func TestCloseWorktreeKeepsMidRebaseBranch(t *testing.T) {
	main, run := guardRepo(t)
	path := midRebase(t, main, run)
	ctx, err := newContext()
	if err != nil {
		t.Fatal(err)
	}
	// discard: the stopped rebase leaves conflicts in the tree.
	deleted, err := closeWorktree(ctx, path, "me/a", true, true)
	if err != nil || deleted {
		t.Fatalf("closeWorktree = %v, %v; want false, nil", deleted, err)
	}
	if isDir(path) || !git.BranchExists("me/a") {
		t.Error("want the worktree gone and the branch kept")
	}
}

// A guard that cannot read the worktree must not take it for clean: -y is
// refused, and only --force goes ahead.
func TestCloseRefusesWhatItCannotCheck(t *testing.T) {
	main, run := guardRepo(t)
	oldYes := ui.YesFlag
	ui.YesFlag = true
	t.Cleanup(func() { ui.YesFlag = oldYes })

	path := filepath.Join(filepath.Dir(main), "wt-repo", "a")
	run(main, "worktree", "add", "-q", "-b", "me/a", path, "origin/main")
	if err := os.WriteFile(filepath.Join(path, "work"), []byte("staged"), 0o644); err != nil {
		t.Fatal(err)
	}
	run(path, "add", "work")
	index, err := git.RunIn(path, "rev-parse", "--path-format=absolute", "--git-path", "index")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(index, []byte("garbage"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := runClose(closeCmd, []string{"a"}); !errors.Is(err, ui.ErrNeedsForce) {
		t.Fatalf("close -y with an unreadable index = %v, want ErrNeedsForce", err)
	}
	if !isDir(path) {
		t.Fatal("close removed a worktree it could not check")
	}

	closeForceFlag = true
	t.Cleanup(func() { closeForceFlag = false })
	if err := runClose(closeCmd, []string{"a"}); err != nil {
		t.Fatalf("close --force = %v, want nil", err)
	}
	if isDir(path) {
		t.Error("worktree is still there after --force")
	}
}

// close names the branch under rebase, not "HEAD", keeps it, and reports a
// detached worktree as having no branch.
func TestCloseNamesTheBranch(t *testing.T) {
	main, run := guardRepo(t)
	path := midRebase(t, main, run)
	detached := filepath.Join(filepath.Dir(main), "wt-repo", "d")
	run(main, "worktree", "add", "-q", "--detach", detached, "origin/main")

	closeForceFlag = true // the stopped rebase leaves conflicts in the tree
	t.Cleanup(func() { closeForceFlag = false })

	for name, want := range map[string]string{"a": "Branch: me/a\n", "d": "Branch: none (detached HEAD)\n"} {
		// Read stdout from a file: a pipe could fill up and block.
		old := os.Stdout
		f, err := os.Create(filepath.Join(t.TempDir(), "out"))
		if err != nil {
			t.Fatal(err)
		}
		os.Stdout = f
		err = runClose(closeCmd, []string{name})
		os.Stdout = old
		_ = f.Close()
		if err != nil {
			t.Fatalf("close %s = %v, want nil", name, err)
		}
		if out, _ := os.ReadFile(f.Name()); !strings.Contains(string(out), want) {
			t.Errorf("close %s printed %q, want it to hold %q", name, out, want)
		}
	}
	if isDir(path) || !git.BranchExists("me/a") {
		t.Error("want the mid-rebase worktree gone and its branch kept")
	}
}

// The guards run before the pre_close hooks, and an agent can commit in the
// worktree meanwhile. Work that shows up after the guards must survive a
// close that was never told to discard anything.
func TestCloseKeepsWorkThatArrivesLate(t *testing.T) {
	main, run := guardRepo(t)
	oldYes := ui.YesFlag
	ui.YesFlag = true
	t.Cleanup(func() { ui.YesFlag = oldYes })

	// The hook stands in for the agent: one commit, then (2nd run) a stray file.
	hook := `git -c user.name=t -c user.email=t@t commit -q --allow-empty -m late; test ! -e "$WT_MAIN/dirty" || touch stray`
	cfg := filepath.Join(filepath.Dir(main), ".config", "wt", "config.toml")
	if err := os.MkdirAll(filepath.Dir(cfg), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg, []byte("[hooks]\npre_close = ['''"+hook+"''']\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// A tree that turned dirty: git refuses, nothing is removed.
	path := filepath.Join(filepath.Dir(main), "wt-repo", "a")
	run(main, "worktree", "add", "-q", "-b", "me/a", path, "origin/main")
	if err := os.WriteFile(filepath.Join(main, "dirty"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := runClose(closeCmd, []string{"a"}); err == nil {
		t.Error("close of a worktree that turned dirty = nil, want an error")
	}
	if !isDir(path) || !git.BranchExists("me/a") {
		t.Fatal("close removed a worktree that turned dirty after the guard")
	}

	// A late commit in a clean tree: the worktree goes, the branch stays.
	for _, f := range []string{filepath.Join(main, "dirty"), filepath.Join(path, "stray")} {
		if err := os.Remove(f); err != nil {
			t.Fatal(err)
		}
	}
	run(path, "reset", "-q", "--hard", "origin/main")
	if err := runClose(closeCmd, []string{"a"}); err != nil {
		t.Fatalf("close = %v, want nil", err)
	}
	if isDir(path) || !git.BranchExists("me/a") {
		t.Error("want the worktree gone and the branch with the late commit kept")
	}
}

// Closing by name the worktree you stand in, reached through a symlink, must
// still send the shell to the main worktree: the directory is gone.
func TestCloseCdHintThroughSymlink(t *testing.T) {
	main, run := guardRepo(t)
	oldYes := ui.YesFlag
	ui.YesFlag = true
	t.Cleanup(func() { ui.YesFlag = oldYes })

	path := filepath.Join(filepath.Dir(main), "wt-repo", "a")
	run(main, "worktree", "add", "-q", "-b", "me/a", path, "origin/main")
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(filepath.Dir(main), link); err != nil {
		t.Fatal(err)
	}
	cdFile := filepath.Join(t.TempDir(), "cd")
	t.Setenv("WT_CD_FILE", cdFile)
	// os.Getwd trusts $PWD when it names the current directory.
	t.Chdir(path)
	t.Setenv("PWD", filepath.Join(link, "wt-repo", "a"))

	if err := runClose(closeCmd, []string{"a"}); err != nil {
		t.Fatalf("close = %v, want nil", err)
	}
	if got, _ := os.ReadFile(cdFile); string(got) != main {
		t.Errorf("cd hint = %q, want %q", got, main)
	}
}

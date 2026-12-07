package cmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mvwi/wt/internal/git"
	"github.com/mvwi/wt/internal/github"
	"github.com/mvwi/wt/internal/ui"
)

// renameRepo is guardRepo plus a worktree, wt-repo/feat on branch t/feat,
// with one commit pushed to origin. The test runs inside it, under --yes.
func renameRepo(t *testing.T) (root, feat string, run func(dir string, args ...string)) {
	t.Helper()
	main, run := guardRepo(t)
	root = filepath.Dir(main)
	feat = filepath.Join(root, "wt-repo", "feat")
	run(main, "worktree", "add", "-q", "-b", "t/feat", feat, "main")
	run(feat, "commit", "-q", "--allow-empty", "-m", "work")
	run(feat, "push", "-q", "-u", "origin", "t/feat")
	t.Chdir(feat)
	t.Setenv("WT_CD_FILE", filepath.Join(root, "cd"))
	renameGH(t, root)
	oldYes, oldLocal := ui.YesFlag, renameLocalOnly
	ui.YesFlag, renameLocalOnly = true, false
	t.Cleanup(func() { ui.YesFlag, renameLocalOnly = oldYes, oldLocal })
	return root, feat, run
}

// renameGH stands in for `gh`, so no test reaches the real one. It logs each
// call to root/gh.log, fails any call whose arguments contain $FAKE_GH_FAIL,
// and reports one open PR when $FAKE_GH_PR is set.
func renameGH(t *testing.T, root string) {
	t.Helper()
	dir := filepath.Join(root, "bin")
	script := `#!/bin/sh
echo "$*" >> "` + root + `/gh.log"
[ -n "$FAKE_GH_FAIL" ] && case "$*" in *"$FAKE_GH_FAIL"*) echo "gh exploded" >&2; exit 1;; esac
case "$1 $2" in
"pr list") [ -n "$FAKE_GH_PR" ] && echo '[{"number":7,"title":"T","body":"B","baseRefName":"main"}]' || echo '[]';;
"pr create") echo "https://example.invalid/pr/8";;
esac
`
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// A rebase detaches HEAD, so there is no branch to rename: say so up front.
func TestRenameRefusesMidRebase(t *testing.T) {
	root, feat, run := renameRepo(t)
	main := filepath.Join(root, "repo")
	writeFiles(t, feat, map[string]string{"f": "feat\n"})
	run(feat, "add", "f")
	run(feat, "commit", "-q", "-m", "feat f")
	writeFiles(t, main, map[string]string{"f": "main\n"})
	run(main, "add", "f")
	run(main, "commit", "-q", "-m", "main f")
	if _, err := git.RunIn(feat, "-c", "user.name=t", "-c", "user.email=t@t", "rebase", "main"); err == nil {
		t.Fatal("rebase did not stop on the conflict")
	}

	err := runRename(renameCmd, []string{"new"})
	if err == nil || !strings.Contains(err.Error(), "middle of a rebase") {
		t.Fatalf("rename mid-rebase = %v, want a refusal that names the rebase", err)
	}
	if !isDir(feat) || !git.BranchExists("t/feat") {
		t.Error("the refused rename changed something")
	}
}

// A name git rejects is refused with the name in the message, not with a
// collision error about some other path.
func TestRenameRefusesInvalidName(t *testing.T) {
	_, feat, _ := renameRepo(t)
	for _, name := range []string{"", "a b", "../x"} {
		err := runRename(renameCmd, []string{name})
		if err == nil || !strings.Contains(err.Error(), "invalid name") {
			t.Errorf("rename %q = %v, want an invalid name error", name, err)
		}
	}
	if !isDir(feat) || !git.BranchExists("t/feat") {
		t.Error("a refused rename changed something")
	}
}

// remoteBranches lists the branches of the bare remote, space separated.
func remoteBranches(t *testing.T, root string) string {
	t.Helper()
	out, err := git.RunIn(filepath.Join(root, "remote.git"), "branch", "--format=%(refname:short)")
	if err != nil {
		t.Fatal(err)
	}
	return strings.Join(strings.Fields(out), " ")
}

// The plain case: branch, directory, remote branch and upstream all move.
func TestRenameMovesBranchDirectoryAndRemote(t *testing.T) {
	root, feat, _ := renameRepo(t)
	newPath := filepath.Join(root, "wt-repo", "new")

	if err := runRename(renameCmd, []string{"new"}); err != nil {
		t.Fatal(err)
	}
	if isDir(feat) || !isDir(newPath) {
		t.Error("the directory did not move")
	}
	if git.BranchExists("t/feat") || !git.BranchExists("t/new") {
		t.Error("the branch was not renamed")
	}
	if got := remoteBranches(t, root); got != "main t/new" {
		t.Errorf("remote branches = %q, want %q", got, "main t/new")
	}
	if up, _ := git.RunIn(newPath, "rev-parse", "--abbrev-ref", "@{upstream}"); up != "origin/t/new" {
		t.Errorf("upstream = %q, want origin/t/new", up)
	}
	if got := readFile(t, filepath.Join(root, "cd")); got != newPath {
		t.Errorf("cd target = %q, want %q", got, newPath)
	}
}

// When only the directory is off, the remote branch already has the right
// name: it must stay, and its PR with it.
func TestRenameDirectoryOnlyKeepsRemoteBranch(t *testing.T) {
	root, feat, run := renameRepo(t)
	odd := filepath.Join(root, "wt-repo", "odd")
	run(filepath.Join(root, "repo"), "worktree", "move", feat, odd)
	t.Chdir(odd)

	if err := runRename(renameCmd, []string{"feat"}); err != nil {
		t.Fatal(err)
	}
	if !isDir(feat) {
		t.Error("the directory did not move")
	}
	if got := remoteBranches(t, root); got != "main t/feat" {
		t.Errorf("remote branches = %q, want %q", got, "main t/feat")
	}
}

// Renaming deletes the old remote branch, so commits pushed there by someone
// else since the last fetch would go with it.
func TestRenameRefusesWhenRemoteHasNewCommits(t *testing.T) {
	root, feat, run := renameRepo(t)
	other := filepath.Join(root, "other")
	run(root, "clone", "-q", "-b", "t/feat", filepath.Join(root, "remote.git"), other)
	run(other, "commit", "-q", "--allow-empty", "-m", "theirs")
	run(other, "push", "-q", "origin", "t/feat")

	err := runRename(renameCmd, []string{"new"})
	if err == nil || !strings.Contains(err.Error(), "Pull them first") {
		t.Fatalf("rename over unseen remote commits = %v, want a refusal", err)
	}
	if !isDir(feat) || !git.BranchExists("t/feat") {
		t.Error("the refused rename changed something locally")
	}
	if got := remoteBranches(t, root); got != "main t/feat" {
		t.Errorf("remote branches = %q, want %q", got, "main t/feat")
	}
}

// A remote branch that already has the new name belongs to something else.
func TestRenameRefusesExistingRemoteBranch(t *testing.T) {
	root, feat, run := renameRepo(t)
	run(filepath.Join(root, "repo"), "push", "-q", "origin", "main:refs/heads/t/new")

	err := runRename(renameCmd, []string{"new"})
	if err == nil || !strings.Contains(err.Error(), "remote branch already exists") {
		t.Fatalf("rename onto an existing remote branch = %v, want a refusal", err)
	}
	if !isDir(feat) || !git.BranchExists("t/feat") {
		t.Error("the refused rename changed something locally")
	}
}

// remoteHook installs a pre-receive hook in the bare remote. The script reads
// "old new ref" lines and rejects the push by exiting non-zero.
func remoteHook(t *testing.T, root, script string) {
	t.Helper()
	hook := filepath.Join(root, "remote.git", "hooks", "pre-receive")
	if err := os.MkdirAll(filepath.Dir(hook), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hook, []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

// needGH skips a test of the PR steps when wt would not call gh at all.
func needGH(t *testing.T) {
	t.Helper()
	if !github.IsAvailable() {
		t.Skip("no gh on PATH when the test binary started")
	}
}

// A rejected push leaves the remote as it was; the command must not report success.
func TestRenameFailsWhenPushFails(t *testing.T) {
	root, _, _ := renameRepo(t)
	remoteHook(t, root, "exit 1")

	err := runRename(renameCmd, []string{"new"})
	if err == nil || !strings.Contains(err.Error(), "could not push") {
		t.Fatalf("rename with a rejected push = %v, want an error", err)
	}
	if !git.BranchExists("t/new") || !isDir(filepath.Join(root, "wt-repo", "new")) {
		t.Error("the local rename was rolled back")
	}
	if got := remoteBranches(t, root); got != "main t/feat" {
		t.Errorf("remote branches = %q, want %q", got, "main t/feat")
	}
}

func TestRenameFailsWhenRemoteDeleteFails(t *testing.T) {
	root, _, _ := renameRepo(t)
	remoteHook(t, root, `while read old new ref; do case $new in *[!0]*) ;; *) exit 1;; esac; done`)

	err := runRename(renameCmd, []string{"new"})
	if err == nil || !strings.Contains(err.Error(), "could not delete") {
		t.Fatalf("rename with a rejected delete = %v, want an error", err)
	}
	if got := remoteBranches(t, root); got != "main t/feat t/new" {
		t.Errorf("remote branches = %q, want %q", got, "main t/feat t/new")
	}
}

// Deleting the old remote branch closes its PR. If the PR lookup failed we
// can't recreate it, so the old branch stays.
func TestRenameKeepsOldRemoteWhenPRLookupFails(t *testing.T) {
	root, _, _ := renameRepo(t)
	needGH(t)
	t.Setenv("FAKE_GH_FAIL", "pr list")

	err := runRename(renameCmd, []string{"new"})
	if err == nil || !strings.Contains(err.Error(), "kept origin/t/feat") {
		t.Fatalf("rename with a failed PR lookup = %v, want an error", err)
	}
	if got := remoteBranches(t, root); got != "main t/feat t/new" {
		t.Errorf("remote branches = %q, want %q", got, "main t/feat t/new")
	}
}

func TestRenameFailsWhenPRRecreateFails(t *testing.T) {
	root, _, _ := renameRepo(t)
	needGH(t)
	t.Setenv("FAKE_GH_PR", "1")
	t.Setenv("FAKE_GH_FAIL", "pr create")

	err := runRename(renameCmd, []string{"new"})
	if err == nil || !strings.Contains(err.Error(), "could not recreate PR #7") {
		t.Fatalf("rename with a failed PR create = %v, want an error", err)
	}
	if got := remoteBranches(t, root); got != "main t/new" {
		t.Errorf("remote branches = %q, want %q", got, "main t/new")
	}
	if log := readFile(t, filepath.Join(root, "gh.log")); !strings.Contains(log, "pr create --head t/new --base main") {
		t.Errorf("gh calls = %q, want a pr create for t/new", log)
	}
}

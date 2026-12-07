package cmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mvwi/wt/internal/git"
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

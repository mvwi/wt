package cmd

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mvwi/wt/internal/git"
)

// submitRepo is guardRepo plus a worktree on me/feat, one commit ahead of
// main and pushed with its upstream set. The test runs inside that worktree,
// with gh off PATH.
func submitRepo(t *testing.T) (main, feat, remote string, run func(dir string, args ...string)) {
	t.Helper()
	main, run = guardRepo(t)
	// git, and the `true` that rebase --continue uses as its editor.
	bin := t.TempDir()
	for _, tool := range []string{"git", "true"} {
		path, err := exec.LookPath(tool)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(path, filepath.Join(bin, tool)); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin)
	oldContinue, oldAbort := submitContinueFlag, submitAbortFlag
	t.Cleanup(func() { submitContinueFlag, submitAbortFlag = oldContinue, oldAbort })

	run(main, "config", "user.email", "t@t")
	remote = filepath.Join(filepath.Dir(main), "remote.git")
	feat = filepath.Join(filepath.Dir(main), "wt-repo-feat")
	run(main, "worktree", "add", "-q", "-b", "me/feat", feat, "main")
	writeFiles(t, feat, map[string]string{"g.txt": "feat\n"})
	run(feat, "add", "-A")
	run(feat, "commit", "-q", "-m", "feat")
	run(feat, "push", "-q", "-u", "origin", "me/feat")
	t.Chdir(feat)
	return main, feat, remote, run
}

// commitFile writes one file in dir and commits it.
func commitFile(t *testing.T, run func(dir string, args ...string), dir, name, content string) {
	t.Helper()
	writeFiles(t, dir, map[string]string{name: content})
	run(dir, "add", "-A")
	run(dir, "commit", "-q", "-m", name)
}

func revParse(t *testing.T, dir, ref string) string {
	t.Helper()
	out, err := git.RunIn(dir, "rev-parse", ref)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// Git detaches HEAD while a rebase is paused. submit --continue must still
// push the branch that was being rebased, with the lease, not "HEAD".
func TestSubmitContinuePushesRebasedBranch(t *testing.T) {
	main, feat, remote, run := submitRepo(t)
	commitFile(t, run, main, "g.txt", "main\n")
	run(main, "push", "-q", "origin", "main")

	if err := runSubmit(submitCmd, nil); err == nil {
		t.Fatal("submit over a conflict returned nil, want an error")
	}
	if got, want := revParse(t, remote, "me/feat"), revParse(t, feat, "me/feat"); got != want {
		t.Fatalf("a paused rebase pushed: remote me/feat = %s, want %s", got, want)
	}

	writeFiles(t, feat, map[string]string{"g.txt": "both\n"})
	run(feat, "add", "g.txt")
	submitContinueFlag = true
	if err := runSubmit(submitCmd, nil); err != nil {
		t.Fatalf("submit --continue: %v", err)
	}
	if got, want := revParse(t, remote, "me/feat"), revParse(t, feat, "HEAD"); got != want {
		t.Errorf("remote me/feat = %s, want the rebased %s", got, want)
	}
	if out, _ := git.RunIn(remote, "branch", "--list", "HEAD"); strings.TrimSpace(out) != "" {
		t.Errorf("remote got a branch named HEAD")
	}
}

// submit pushes the current branch only, whatever push.default says: with
// "matching", a bare `git push --force-with-lease` forces every branch.
func TestSubmitPushesOnlyCurrentBranch(t *testing.T) {
	main, feat, remote, run := submitRepo(t)
	other := filepath.Join(filepath.Dir(main), "wt-repo-other")
	run(main, "worktree", "add", "-q", "-b", "me/other", other, "main")
	commitFile(t, run, other, "o.txt", "other\n")
	run(other, "push", "-q", "-u", "origin", "me/other")
	pushed := revParse(t, remote, "me/other")
	run(other, "commit", "-q", "--amend", "-m", "not ready")
	run(main, "config", "push.default", "matching")
	commitFile(t, run, feat, "g.txt", "feat 2\n")

	if err := runSubmit(submitCmd, nil); err != nil {
		t.Fatalf("submit: %v", err)
	}
	if got, want := revParse(t, remote, "me/feat"), revParse(t, feat, "HEAD"); got != want {
		t.Errorf("remote me/feat = %s, want %s", got, want)
	}
	if got := revParse(t, remote, "me/other"); got != pushed {
		t.Errorf("submit force-pushed me/other: remote = %s, want %s", got, pushed)
	}
}

// A remote branch deleted since the last fetch (after a merge, say) leaves a
// stale tracking ref, so the lease fails. Nothing is there to overwrite:
// submit pushes the branch again.
func TestSubmitRemoteBranchDeleted(t *testing.T) {
	_, feat, remote, run := submitRepo(t)
	run(remote, "branch", "-q", "-D", "me/feat")
	commitFile(t, run, feat, "g.txt", "feat 2\n")

	if err := runSubmit(submitCmd, nil); err != nil {
		t.Fatalf("submit: %v", err)
	}
	if got, want := revParse(t, remote, "me/feat"), revParse(t, feat, "HEAD"); got != want {
		t.Errorf("remote me/feat = %s, want %s", got, want)
	}
}

// A fetch moves the tracking ref, and the lease is checked against that ref.
// So after any fetch the lease alone lets submit overwrite a teammate's
// commits that were never in this branch. submit must refuse instead, and
// push once the branch holds them.
func TestSubmitKeepsFetchedRemoteCommits(t *testing.T) {
	main, feat, remote, run := submitRepo(t)
	mate := filepath.Join(filepath.Dir(main), "mate")
	run(filepath.Dir(main), "clone", "-q", remote, mate)
	run(mate, "checkout", "-q", "me/feat")
	commitFile(t, run, mate, "mate.txt", "mate\n")
	run(mate, "push", "-q", "origin", "me/feat")
	theirs := revParse(t, remote, "me/feat")

	run(feat, "fetch", "-q", "origin")
	commitFile(t, run, feat, "g.txt", "feat 2\n")
	if err := runSubmit(submitCmd, nil); err == nil {
		t.Error("submit over a teammate's commits returned nil, want an error")
	}
	if got := revParse(t, remote, "me/feat"); got != theirs {
		t.Fatalf("submit overwrote the teammate's commit: remote me/feat = %s, want %s", got, theirs)
	}

	run(feat, "rebase", "-q", "origin/me/feat")
	if err := runSubmit(submitCmd, nil); err != nil {
		t.Fatalf("submit with the teammate's commit in the branch: %v", err)
	}
	if got, want := revParse(t, remote, "me/feat"), revParse(t, feat, "HEAD"); got != want {
		t.Errorf("remote me/feat = %s, want %s", got, want)
	}
}

// A detached HEAD has no branch to push. Submit must stop before the rebase
// moves commits that no branch holds.
func TestSubmitRefusesDetachedHead(t *testing.T) {
	main, feat, _, run := submitRepo(t)
	commitFile(t, run, main, "m.txt", "main\n")
	run(main, "push", "-q", "origin", "main")
	run(feat, "checkout", "-q", "--detach")
	before := revParse(t, feat, "HEAD")
	if err := runSubmit(submitCmd, nil); err == nil {
		t.Error("submit on a detached HEAD returned nil, want an error")
	}
	if got := revParse(t, feat, "HEAD"); got != before {
		t.Errorf("submit rebased a detached HEAD: %s, was %s", got, before)
	}
}

// --force is how an agent, with no terminal to ask in, replaces remote
// commits on purpose.
func TestSubmitForceOverwritesRemoteCommits(t *testing.T) {
	main, feat, remote, run := submitRepo(t)
	mate := filepath.Join(filepath.Dir(main), "mate")
	run(filepath.Dir(main), "clone", "-q", remote, mate)
	run(mate, "checkout", "-q", "me/feat")
	commitFile(t, run, mate, "mate.txt", "mate\n")
	run(mate, "push", "-q", "origin", "me/feat")

	commitFile(t, run, feat, "g.txt", "feat 2\n")
	submitForceFlag = true
	t.Cleanup(func() { submitForceFlag = false })
	if err := runSubmit(submitCmd, nil); err != nil {
		t.Fatalf("submit --force: %v", err)
	}
	if got, want := revParse(t, remote, "me/feat"), revParse(t, feat, "HEAD"); got != want {
		t.Errorf("remote me/feat = %s, want the local branch %s", got, want)
	}
}

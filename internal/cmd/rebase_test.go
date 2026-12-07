package cmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mvwi/wt/internal/git"
)

// rebaseRepo is guardRepo plus two worktrees, a and b, branched from a commit
// holding f.txt. The test runs inside a. advance pushes a commit to the
// remote's main that rewrites f.txt's middle line and adds main.txt.
func rebaseRepo(t *testing.T) (a, b string, run func(dir string, args ...string), advance func()) {
	t.Helper()
	main, run := guardRepo(t)
	run(main, "config", "user.email", "t@t")
	writeFiles(t, main, map[string]string{"f.txt": "a\nb\nc\nd\ne\n", "other.txt": "x\n"})
	run(main, "add", "-A")
	run(main, "commit", "-q", "-m", "files")
	run(main, "push", "-q", "origin", "main")
	a = filepath.Join(filepath.Dir(main), "wt-repo-a")
	b = filepath.Join(filepath.Dir(main), "wt-repo-b")
	run(main, "worktree", "add", "-q", "-b", "me/a", a, "main")
	run(main, "worktree", "add", "-q", "-b", "me/b", b, "main")
	advance = func() {
		t.Helper()
		writeFiles(t, main, map[string]string{"f.txt": "a\nMAIN\nc\nd\ne\n", "main.txt": "m\n"})
		run(main, "add", "-A")
		run(main, "commit", "-q", "-m", "main change")
		run(main, "push", "-q", "origin", "main")
	}
	t.Chdir(a)
	return a, b, run, advance
}

// pauseOnConflict commits an edit to f.txt in a that conflicts with advance,
// leaves wip.txt uncommitted, and runs the rebase, which must stop.
func pauseOnConflict(t *testing.T, a string, run func(dir string, args ...string), advance func()) {
	t.Helper()
	advance()
	writeFiles(t, a, map[string]string{"f.txt": "a\nFEAT\nc\n"})
	run(a, "commit", "-q", "-am", "feat")
	writeFiles(t, a, map[string]string{"wip.txt": "mine\n"})
	if err := runRebaseWith(rebaseOpts{}); err == nil {
		t.Fatal("rebase over a conflict returned nil")
	}
	if busy, _ := git.RebaseStateIn(a); !busy {
		t.Fatal("rebase did not pause on the conflict")
	}
}

// stashInB leaves a stash made in worktree b on top of the shared stash list.
func stashInB(t *testing.T, b string, run func(dir string, args ...string)) {
	t.Helper()
	writeFiles(t, b, map[string]string{"b-wip.txt": "theirs\n"})
	run(b, "stash", "push", "-q", "-u", "-m", "b's own stash")
}

// The stash list is shared by all worktrees. A stash made elsewhere while the
// rebase was paused must stay put, and wt's own must come back.
func TestRebaseContinueRestoresItsOwnStash(t *testing.T) {
	a, b, run, advance := rebaseRepo(t)
	pauseOnConflict(t, a, run, advance)
	stashInB(t, b, run)

	writeFiles(t, a, map[string]string{"f.txt": "a\nMAIN\nFEAT\nc\n"})
	run(a, "add", "f.txt")
	if err := runRebaseWith(rebaseOpts{continueRebase: true}); err != nil {
		t.Fatalf("rebase --continue = %v", err)
	}
	if got := status(t, a); got != "?? wip.txt" {
		t.Fatalf("status after --continue = %q, want only wip.txt back", got)
	}
	if out, _ := git.RunIn(a, "stash", "list"); stashCount(t, a) != 1 || !strings.Contains(out, "b's own stash") {
		t.Fatalf("stash list = %q, want only b's stash left", out)
	}
}

func TestRebaseAbortRestoresItsOwnStash(t *testing.T) {
	a, b, run, advance := rebaseRepo(t)
	pauseOnConflict(t, a, run, advance)
	stashInB(t, b, run)

	if err := runRebaseWith(rebaseOpts{abort: true}); err != nil {
		t.Fatalf("rebase --abort = %v", err)
	}
	if got := status(t, a); got != "?? wip.txt" {
		t.Fatalf("status after --abort = %q, want only wip.txt back", got)
	}
	if stashCount(t, a) != 1 {
		t.Fatal("--abort did not leave exactly b's stash")
	}
}

// The user ended the rebase and popped the stash by hand; the state file is
// stale. --abort must not pop whatever is on top now.
func TestRebaseAbortWithStaleStateTouchesNoStash(t *testing.T) {
	a, b, run, advance := rebaseRepo(t)
	pauseOnConflict(t, a, run, advance)
	run(a, "rebase", "--abort")
	run(a, "stash", "pop", "-q")
	stashInB(t, b, run)

	if err := runRebaseWith(rebaseOpts{abort: true}); err != nil {
		t.Fatalf("rebase --abort = %v", err)
	}
	if got := status(t, a); got != "?? wip.txt" {
		t.Fatalf("status = %q, want only wip.txt", got)
	}
	if stashCount(t, a) != 1 {
		t.Fatal("--abort took b's stash")
	}
}

// A state file from an older wt says only "stashed": wt can't tell which
// stash that was, so it must not pop one.
func TestRebaseAbortWithOldStateFileTouchesNoStash(t *testing.T) {
	a, b, run, advance := rebaseRepo(t)
	pauseOnConflict(t, a, run, advance)
	_, preRef := parseRebaseState()
	if err := git.SaveStateFile(stateFileName, "stashed:"+preRef); err != nil {
		t.Fatal(err)
	}
	stashInB(t, b, run)

	if err := runRebaseWith(rebaseOpts{abort: true}); err != nil {
		t.Fatalf("rebase --abort = %v", err)
	}
	if got := status(t, a); got != "" {
		t.Fatalf("status = %q, want a clean tree", got)
	}
	if stashCount(t, a) != 2 {
		t.Fatal("--abort popped a stash it could not identify")
	}
}

// What was staged before the rebase is staged after it.
func TestRebaseKeepsStagedChangesStaged(t *testing.T) {
	a, _, run, advance := rebaseRepo(t)
	advance()
	writeFiles(t, a, map[string]string{"other.txt": "x\nstaged\n"})
	run(a, "add", "other.txt")
	writeFiles(t, a, map[string]string{"other.txt": "x\nstaged\nunstaged\n"})

	if err := runRebaseWith(rebaseOpts{}); err != nil {
		t.Fatalf("rebase = %v", err)
	}
	if got := status(t, a); got != "MM other.txt" {
		t.Fatalf("status after rebase = %q, want MM other.txt", got)
	}
}

// When the rebase changed the lines that were staged, the index can't be put
// back as it was; the changes still come back, unstaged.
func TestRebaseRestoresChangesWhenIndexWontReapply(t *testing.T) {
	a, _, run, advance := rebaseRepo(t)
	advance()
	writeFiles(t, a, map[string]string{"f.txt": "a\nb\nc\nSTAGED\ne\n"})
	run(a, "add", "f.txt")
	writeFiles(t, a, map[string]string{"f.txt": "a\nb\nc\nSTAGED\ne\nunstaged\n"})

	if err := runRebaseWith(rebaseOpts{}); err != nil {
		t.Fatalf("rebase = %v", err)
	}
	if got := readFile(t, filepath.Join(a, "f.txt")); got != "a\nMAIN\nc\nSTAGED\ne\nunstaged\n" {
		t.Fatalf("f.txt = %q", got)
	}
	if got := status(t, a); got != " M f.txt" || stashCount(t, a) != 0 {
		t.Fatalf("status = %q with %d stash(es), want  M f.txt and none", got, stashCount(t, a))
	}
}

// The rebase brought in main.txt, so the stashed untracked main.txt can't
// come back. That must not read as success, and the stash must survive.
func TestRebaseFailsWhenStashWontRestore(t *testing.T) {
	a, _, _, advance := rebaseRepo(t)
	advance()
	writeFiles(t, a, map[string]string{"main.txt": "mine\n"})

	if err := runRebaseWith(rebaseOpts{}); err == nil {
		t.Fatal("rebase returned nil though the stash was not restored")
	}
	if stashCount(t, a) != 1 {
		t.Fatal("the stash holding the user's changes is gone")
	}
	if git.StateFileExists(stateFileName) {
		t.Fatal("state file left behind after the rebase finished")
	}
}

// A rebase that fails without stopping on a conflict leaves nothing to
// --continue: the stash must come back and the state file must go.
func TestRebaseThatCannotStartRestoresStash(t *testing.T) {
	for name, breakIt := range map[string]func(t *testing.T, main string){
		"base ref does not resolve": func(t *testing.T, main string) {
			writeFiles(t, main, map[string]string{".wt.toml": "base_branch = \"nope\"\nlocal_base = true\n"})
		},
		"pre-rebase hook refuses": func(t *testing.T, main string) {
			hook := filepath.Join(main, ".git", "hooks", "pre-rebase")
			if err := os.WriteFile(hook, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			a, _, _, advance := rebaseRepo(t)
			advance()
			breakIt(t, filepath.Join(filepath.Dir(a), "repo"))
			writeFiles(t, a, map[string]string{"wip.txt": "mine\n"})

			if err := runRebaseWith(rebaseOpts{}); err == nil {
				t.Fatal("rebase returned nil")
			}
			if got := status(t, a); got != "?? wip.txt" || stashCount(t, a) != 0 {
				t.Fatalf("status = %q with %d stash(es), want wip.txt back and no stash", got, stashCount(t, a))
			}
			if git.StateFileExists(stateFileName) {
				t.Fatal("state file left behind with no rebase under way")
			}
		})
	}
}

func headOf(t *testing.T, dir string) string {
	t.Helper()
	head, err := git.RevParseHeadIn(dir)
	if err != nil {
		t.Fatal(err)
	}
	return head
}

// A detached HEAD has no branch to rebase: moving it would leave its commits
// reachable from nothing.
func TestRebaseLeavesDetachedHeadAlone(t *testing.T) {
	a, b, run, advance := rebaseRepo(t)
	run(a, "checkout", "-q", "--detach")
	run(a, "commit", "-q", "--allow-empty", "-m", "detached work")
	advance()
	before := headOf(t, a)

	if err := runRebaseWith(rebaseOpts{}); err == nil {
		t.Fatal("rebase of a detached HEAD returned nil")
	}
	if headOf(t, a) != before {
		t.Fatal("rebase moved a detached HEAD")
	}

	if err := runRebaseWith(rebaseOpts{all: true}); err != nil {
		t.Fatalf("rebase --all = %v", err)
	}
	if headOf(t, a) != before {
		t.Fatal("rebase --all moved a detached HEAD")
	}
	if !fileExists(filepath.Join(b, "main.txt")) {
		t.Fatal("rebase --all did not rebase the other worktree")
	}
}

// A merge that is resolved but not committed lives in MERGE_HEAD. A rebase
// (or the stash before it) drops that, and the merge comes back as a plain
// commit or not at all.
func TestRebaseRefusesWorktreeMidMerge(t *testing.T) {
	a, b, run, advance := rebaseRepo(t)
	run(b, "commit", "-q", "--allow-empty", "-m", "b work")
	run(a, "merge", "-q", "--no-commit", "--no-ff", "me/b")
	advance()
	midMerge := func() bool {
		return git.RunSilentIn(a, "rev-parse", "--verify", "--quiet", "MERGE_HEAD") == nil
	}

	if err := runRebaseWith(rebaseOpts{}); err == nil {
		t.Fatal("rebase of a worktree in mid-merge returned nil")
	}
	if !midMerge() {
		t.Fatal("rebase threw away the merge in progress")
	}

	if err := runRebaseWith(rebaseOpts{all: true}); err != nil {
		t.Fatalf("rebase --all = %v", err)
	}
	if !midMerge() {
		t.Fatal("rebase --all threw away the merge in progress")
	}
}

// A rebase started with plain git has no wt state file. `wt rebase` sends
// the user to --continue, so --continue must take it.
func TestRebaseContinueTakesRebaseStartedByGit(t *testing.T) {
	a, _, run, advance := rebaseRepo(t)
	advance()
	writeFiles(t, a, map[string]string{"f.txt": "a\nFEAT\nc\nd\ne\n"})
	run(a, "commit", "-q", "-am", "feat")
	run(a, "fetch", "-q", "origin", "main")
	_ = git.RunSilentIn(a, "rebase", "origin/main") // stops on the conflict
	if busy, _ := git.RebaseStateIn(a); !busy {
		t.Fatal("git rebase did not pause on the conflict")
	}

	writeFiles(t, a, map[string]string{"f.txt": "a\nMAIN\nFEAT\nc\nd\ne\n"})
	run(a, "add", "f.txt")
	if err := runRebaseWith(rebaseOpts{continueRebase: true}); err != nil {
		t.Fatalf("rebase --continue = %v", err)
	}
	if busy, _ := git.RebaseStateIn(a); busy {
		t.Fatal("rebase still under way after --continue")
	}
}

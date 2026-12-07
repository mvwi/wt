package cmd

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mvwi/wt/internal/git"
	"github.com/mvwi/wt/internal/ui"
)

// moveRepo is guardRepo plus two worktrees, src and dst, that share a commit
// holding f.txt, run.sh and gone.txt. The test runs inside src.
func moveRepo(t *testing.T) (src, dst string, run func(dir string, args ...string)) {
	t.Helper()
	main, run := guardRepo(t)
	run(main, "config", "user.email", "t@t")
	writeFiles(t, main, map[string]string{"f.txt": "a\nb\nc\n", "run.sh": "#!/bin/sh\n", "gone.txt": "x\n"})
	run(main, "add", "-A")
	run(main, "commit", "-q", "-m", "files")
	src = filepath.Join(filepath.Dir(main), "wt-repo-src")
	dst = filepath.Join(filepath.Dir(main), "wt-repo-dst")
	run(main, "worktree", "add", "-q", "-b", "me/src", src, "main")
	run(main, "worktree", "add", "-q", "-b", "me/dst", dst, "main")
	t.Chdir(src)
	oldForce := moveForceFlag
	t.Cleanup(func() { moveForceFlag = oldForce })
	return src, dst, run
}

func writeFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// status is a worktree's `git status --short`, one entry per line, sorted by git.
func status(t *testing.T, dir string) string {
	t.Helper()
	out, err := git.StatusShortIn(dir)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func stashCount(t *testing.T, dir string) int {
	t.Helper()
	out, err := git.RunIn(dir, "stash", "list")
	if err != nil {
		t.Fatal(err)
	}
	if out == "" {
		return 0
	}
	return len(strings.Split(out, "\n"))
}

// Every kind of change arrives as it was: edits, new files, deletions, a
// mode-only change, and symlinks, dangling or not.
func TestMoveCarriesEveryKindOfChange(t *testing.T) {
	src, dst, run := moveRepo(t)
	if err := os.MkdirAll(filepath.Join(src, "new dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFiles(t, src, map[string]string{"f.txt": "a\nb\nc\nedit\n", "new dir/new.txt": "new\n"})
	if err := os.Chmod(filepath.Join(src, "run.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	run(src, "rm", "-q", "gone.txt")
	if err := os.Symlink("f.txt", filepath.Join(src, "good-link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("nowhere", filepath.Join(src, "broken-link")); err != nil {
		t.Fatal(err)
	}

	if err := runMove(moveCmd, []string{"dst"}); err != nil {
		t.Fatalf("move = %v", err)
	}
	if got := status(t, src); got != "" {
		t.Errorf("source still has changes:\n%s", got)
	}
	if n := stashCount(t, src); n != 0 {
		t.Errorf("%d stash(es) left behind", n)
	}
	if got := readFile(t, filepath.Join(dst, "f.txt")); got != "a\nb\nc\nedit\n" {
		t.Errorf("f.txt = %q", got)
	}
	if got := readFile(t, filepath.Join(dst, "new dir", "new.txt")); got != "new\n" {
		t.Errorf("new.txt = %q", got)
	}
	if fileExists(filepath.Join(dst, "gone.txt")) {
		t.Error("deleted file is still in the target")
	}
	if info, err := os.Stat(filepath.Join(dst, "run.sh")); err != nil || info.Mode()&0o100 == 0 {
		t.Errorf("run.sh lost its exec bit: %v %v", info, err)
	}
	for link, want := range map[string]string{"good-link": "f.txt", "broken-link": "nowhere"} {
		if got, err := os.Readlink(filepath.Join(dst, link)); err != nil || got != want {
			t.Errorf("%s: got %q %v, want a symlink to %q", link, got, err, want)
		}
	}
}

// The target's own commits to a moved file are kept: a change elsewhere in
// the file merges, and a clashing one leaves conflict markers and the stash.
func TestMoveMergesIntoTargetCommits(t *testing.T) {
	src, dst, run := moveRepo(t)
	writeFiles(t, dst, map[string]string{"f.txt": "a\nb\nc\nDST\n"})
	run(dst, "commit", "-q", "-am", "dst work")

	writeFiles(t, src, map[string]string{"f.txt": "TOP\na\nb\nc\n"})
	if err := runMove(moveCmd, []string{"dst"}); err != nil {
		t.Fatalf("move of a mergeable change = %v", err)
	}
	if got := readFile(t, filepath.Join(dst, "f.txt")); got != "TOP\na\nb\nc\nDST\n" {
		t.Fatalf("merged f.txt = %q", got)
	}
	run(dst, "commit", "-q", "-am", "merged")

	writeFiles(t, src, map[string]string{"f.txt": "a\nb\nc\nSRC\n", "extra.txt": "x\n"})
	if err := runMove(moveCmd, []string{"dst"}); err == nil {
		t.Fatal("move of a clashing change returned nil")
	}
	if got := readFile(t, filepath.Join(dst, "f.txt")); !strings.Contains(got, "<<<<<<<") || !strings.Contains(got, "DST") || !strings.Contains(got, "SRC") {
		t.Errorf("want both sides in conflict markers, got %q", got)
	}
	if !fileExists(filepath.Join(dst, "extra.txt")) {
		t.Error("the new file did not arrive with the conflicted one")
	}
	if n := stashCount(t, src); n != 1 {
		t.Errorf("%d stashes after a conflicted move, want the backup", n)
	}
	// A second move into the unresolved target is refused and changes nothing.
	writeFiles(t, src, map[string]string{"later.txt": "x\n"})
	if err := runMove(moveCmd, []string{"dst"}); err == nil {
		t.Fatal("move into a conflicted target returned nil")
	}
	if got := status(t, src); got != "?? later.txt" {
		t.Errorf("source after a refused move:\n%s", got)
	}
}

// The target's uncommitted work in the same files needs --force, and a
// refused move changes neither side.
func TestMoveGuardsTargetChanges(t *testing.T) {
	src, dst, _ := moveRepo(t)
	oldYes := ui.YesFlag
	ui.YesFlag = true
	t.Cleanup(func() { ui.YesFlag = oldYes })

	writeFiles(t, src, map[string]string{"f.txt": "src edit\n", "new.txt": "src new\n"})
	writeFiles(t, dst, map[string]string{"f.txt": "dst edit\n", "new.txt": "dst new\n"})

	if err := runMove(moveCmd, []string{"dst"}); !errors.Is(err, ui.ErrNeedsForce) {
		t.Fatalf("move -y over the target's changes = %v, want ErrNeedsForce", err)
	}
	if readFile(t, filepath.Join(dst, "f.txt")) != "dst edit\n" || readFile(t, filepath.Join(dst, "new.txt")) != "dst new\n" {
		t.Fatal("refused move changed the target")
	}
	if got := status(t, src); got != " M f.txt\n?? new.txt" || stashCount(t, src) != 0 {
		t.Fatalf("refused move changed the source:\n%s", got)
	}

	moveForceFlag = true
	if err := runMove(moveCmd, []string{"dst"}); err != nil {
		t.Fatalf("move --force = %v", err)
	}
	if readFile(t, filepath.Join(dst, "f.txt")) != "src edit\n" || readFile(t, filepath.Join(dst, "new.txt")) != "src new\n" {
		t.Error("--force did not overwrite the target's changes")
	}
	if got := status(t, src); got != "" || stashCount(t, src) != 0 {
		t.Errorf("source after a forced move:\n%s", got)
	}
}

// A move out of a half-done merge is refused and leaves the merge alone.
func TestMoveRefusesMidMerge(t *testing.T) {
	src, dst, run := moveRepo(t)
	writeFiles(t, dst, map[string]string{"f.txt": "dst\n"})
	run(dst, "commit", "-q", "-am", "dst work")
	writeFiles(t, src, map[string]string{"f.txt": "src\n"})
	run(src, "commit", "-q", "-am", "src work")
	if _, err := git.RunIn(src, "merge", "me/dst"); err == nil {
		t.Fatal("merge should have stopped on a conflict")
	}
	before := status(t, src)

	if err := runMove(moveCmd, []string{"dst"}); err == nil {
		t.Fatal("move out of a conflicted merge returned nil")
	}
	if got := status(t, src); got != before {
		t.Errorf("source changed:\n%s\nwant:\n%s", got, before)
	}
	if git.RunSilentIn(src, "rev-parse", "--verify", "--quiet", "MERGE_HEAD") != nil {
		t.Error("the merge is no longer in progress")
	}
	if got := status(t, dst); got != "" {
		t.Errorf("target changed:\n%s", got)
	}
}

// Git won't stash a nested repository: it stays in the source, the rest moves.
func TestMoveLeavesNestedRepo(t *testing.T) {
	src, dst, run := moveRepo(t)
	nested := filepath.Join(src, "vendor", "lib")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	run(nested, "init", "-q")
	writeFiles(t, nested, map[string]string{"x.txt": "x\n"})

	if err := runMove(moveCmd, []string{"dst"}); err == nil {
		t.Fatal("move of only a nested repo returned nil")
	}
	if !fileExists(filepath.Join(nested, "x.txt")) || stashCount(t, src) != 0 {
		t.Fatal("nested repo was touched, or a stash was left")
	}

	writeFiles(t, src, map[string]string{"f.txt": "edit\n"})
	if err := runMove(moveCmd, []string{"dst"}); err != nil {
		t.Fatalf("move = %v", err)
	}
	if !fileExists(filepath.Join(nested, "x.txt")) || readFile(t, filepath.Join(dst, "f.txt")) != "edit\n" {
		t.Error("want the nested repo left in the source and the edit moved")
	}
}

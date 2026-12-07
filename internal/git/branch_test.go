package git

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestFormatRelativeAge(t *testing.T) {
	tests := []struct {
		name string
		d    time.Duration
		want string
	}{
		{"zero", 0, "0s"},
		{"negative clamps to zero", -5 * time.Second, "0s"},
		{"seconds", 42 * time.Second, "42s"},
		{"minutes", 5 * time.Minute, "5m"},
		{"hours", 3 * time.Hour, "3h"},
		{"days", 5 * 24 * time.Hour, "5d"},
		{"two weeks switches to weeks", 14 * 24 * time.Hour, "2w"},
		{"months", 90 * 24 * time.Hour, "3mo"},
		{"years", 2 * 365 * 24 * time.Hour, "2y"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := formatRelativeAge(tt.d)
			if got != tt.want {
				t.Errorf("formatRelativeAge(%v) = %q, want %q", tt.d, got, tt.want)
			}
		})
	}
}

func TestParseReflogTime(t *testing.T) {
	tests := []struct {
		name   string
		line   string
		wantTs int64
		wantOk bool
	}{
		{
			name:   "creation entry without reason",
			line:   "0000000000000000000000000000000000000000 29abadac3894da3ff8b3fa1c95631fc3832a2896 Michael Williams <m@example.com> 1778679002 -0300",
			wantTs: 1778679002,
			wantOk: true,
		},
		{
			name:   "entry with tab-separated reason",
			line:   "abc def Name <n@example.com> 1700000000 +0000\tcommit: hello",
			wantTs: 1700000000,
			wantOk: true,
		},
		{
			name:   "malformed line",
			line:   "garbage",
			wantOk: false,
		},
		{
			name:   "non-numeric timestamp",
			line:   "abc def Name <n@example.com> notanumber +0000",
			wantOk: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := parseReflogTime(tt.line)
			if ok != tt.wantOk {
				t.Fatalf("parseReflogTime(%q) ok = %v, want %v", tt.line, ok, tt.wantOk)
			}
			if ok && got.Unix() != tt.wantTs {
				t.Errorf("parseReflogTime(%q) ts = %d, want %d", tt.line, got.Unix(), tt.wantTs)
			}
		})
	}
}

func TestBranchStats(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	run := func(args ...string) {
		t.Helper()
		if _, err := RunIn(dir, append([]string{"-c", "user.name=t", "-c", "user.email=t@t"}, args...)...); err != nil {
			t.Fatal(err)
		}
	}
	run("init", "-q", "-b", "main")
	run("commit", "-q", "--allow-empty", "-m", "init")
	run("checkout", "-q", "-b", "me/feat")
	run("commit", "-q", "--allow-empty", "-m", "a")
	run("commit", "-q", "--allow-empty", "-m", "b")
	run("checkout", "-q", "main")
	run("commit", "-q", "--allow-empty", "-m", "main moves")
	run("branch", "fresh")

	stats, err := BranchStats("main", []string{"me/feat", "fresh", "gone"})
	if err != nil {
		// %(ahead-behind) needs git 2.41; callers fall back per worktree.
		t.Skipf("git too old for %%(ahead-behind): %v", err)
	}
	if got := stats["me/feat"].AheadBehind; got != (AheadBehind{Ahead: 2, Behind: 1}) {
		t.Errorf("me/feat: got %+v, want ahead 2 behind 1", got)
	}
	if got := stats["fresh"].AheadBehind; got != (AheadBehind{}) {
		t.Errorf("fresh: got %+v, want 0/0", got)
	}
	if _, ok := stats["gone"]; ok {
		t.Error("a branch that doesn't exist should be left out")
	}
	if age := time.Since(stats["me/feat"].CommitTime); age < 0 || age > time.Minute {
		t.Errorf("me/feat commit time is %v ago, want just now", age)
	}

	// Must agree with the per-worktree call it replaces.
	run("checkout", "-q", "me/feat")
	want, err := GetAheadBehindIn(dir, "main")
	if err != nil {
		t.Fatal(err)
	}
	if got := stats["me/feat"].AheadBehind; got != want {
		t.Errorf("batch %+v disagrees with GetAheadBehindIn %+v", got, want)
	}

	if _, err := BranchStats("no-such-base", []string{"me/feat"}); err == nil {
		t.Error("a base that doesn't resolve should be an error, so callers fall back")
	}
}

// conflictedRebase leaves the repo at dir stopped on a conflict while
// rebasing branch "feat" onto main.
func conflictedRebase(t *testing.T, dir string) {
	t.Helper()
	run := func(args ...string) {
		t.Helper()
		if _, err := RunIn(dir, append([]string{"-c", "user.name=t", "-c", "user.email=t@t"}, args...)...); err != nil {
			t.Fatal(err)
		}
	}
	write := func(s string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "f"), []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	run("init", "-q", "-b", "main")
	write("a\n")
	run("add", "f")
	run("commit", "-q", "-m", "a")
	run("checkout", "-q", "-b", "feat")
	write("b\n")
	run("commit", "-q", "-am", "b")
	run("checkout", "-q", "main")
	write("c\n")
	run("commit", "-q", "-am", "c")
	run("checkout", "-q", "feat")
	if _, err := RunIn(dir, "-c", "user.name=t", "-c", "user.email=t@t", "rebase", "main"); err == nil {
		t.Fatal("rebase should have stopped on a conflict")
	}
}

func TestRebaseStateIn(t *testing.T) {
	dir := t.TempDir()
	if _, err := RunIn(dir, "init", "-q", "-b", "main"); err != nil {
		t.Fatal(err)
	}
	if in, branch := RebaseStateIn(dir); in || branch != "" {
		t.Errorf("no rebase: got %v %q", in, branch)
	}

	dir = t.TempDir()
	conflictedRebase(t, dir)
	// Git itself no longer knows the branch here.
	if b, _ := CurrentBranchIn(dir); b != "HEAD" {
		t.Fatalf("mid-rebase rev-parse gave %q; the premise of this test is gone", b)
	}
	if in, branch := RebaseStateIn(dir); !in || branch != "feat" {
		t.Errorf("mid-rebase: got %v %q, want true feat", in, branch)
	}

	RebaseAbortIn(dir)
	if in, _ := RebaseStateIn(dir); in {
		t.Error("still in progress after abort")
	}

	// Rebasing a detached HEAD: in progress, but no branch to name.
	if _, err := RunIn(dir, "checkout", "-q", "--detach"); err != nil {
		t.Fatal(err)
	}
	if _, err := RunIn(dir, "-c", "user.name=t", "-c", "user.email=t@t", "rebase", "main"); err == nil {
		t.Fatal("rebase should have stopped on a conflict")
	}
	if in, branch := RebaseStateIn(dir); !in || branch != "" {
		t.Errorf("detached rebase: got %v %q, want true and no branch", in, branch)
	}
}

func TestBranchIn(t *testing.T) {
	dir := t.TempDir()
	conflictedRebase(t, dir)
	if b, err := BranchIn(dir); err != nil || b != "feat" {
		t.Errorf("mid-rebase: got %q, %v; want the branch being rebased", b, err)
	}
	RebaseAbortIn(dir)
	if b, err := BranchIn(dir); err != nil || b != "feat" {
		t.Errorf("on a branch: got %q, %v", b, err)
	}
	if _, err := RunIn(dir, "checkout", "-q", "--detach"); err != nil {
		t.Fatal(err)
	}
	if b, err := BranchIn(dir); err == nil {
		t.Errorf("detached HEAD: got %q and no error", b)
	}
}

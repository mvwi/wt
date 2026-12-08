package cmd

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/mvwi/wt/internal/config"
	"github.com/mvwi/wt/internal/git"
	"github.com/mvwi/wt/internal/github"
)

// The dashboard refreshes git state every tick, but PR data only as often as
// the branch count allows, so GitHub quota per hour stays flat.
func TestDashPRsRefreshScalesWithBranches(t *testing.T) {
	var calls [][]string
	var fail error
	p := &dashPRs{fetch: func(branches []string) (open, merged, closed []github.PR, err error) {
		calls = append(calls, branches)
		for _, b := range branches {
			open = append(open, github.PR{Number: len(calls), HeadRefName: b})
		}
		return open, nil, nil, fail
	}}
	tick := func() { p.fetchedAt = p.fetchedAt.Add(-dashPRInterval) }

	t.Run("small workspace fetches on every tick", func(t *testing.T) {
		small := []string{"me/a", "me/b"}
		for range 3 {
			p.get(small)
			tick()
		}
		if len(calls) != 3 {
			t.Errorf("got %d fetches in 3 ticks, want 3", len(calls))
		}
		if p.age() != 0 {
			t.Errorf("age = %v, want 0 while PRs refresh with the table", p.age())
		}
	})

	many := make([]string, 200)
	for i := range many {
		many[i] = fmt.Sprintf("me/feature-branch-%03d", i)
	}
	interval := prRefreshInterval(many)
	if interval <= 5*dashPRInterval || interval > dashPRMaxInterval {
		t.Fatalf("interval for 200 branches = %v, want well above one tick and capped", interval)
	}

	t.Run("large workspace waits out its interval", func(t *testing.T) {
		calls = nil
		p.get(many) // due: the last fetch was a tick ago and covered other branches
		for range 5 {
			tick()
			p.get(many)
		}
		if len(calls) != 1 {
			t.Fatalf("got %d fetches in 5 ticks, want 1", len(calls))
		}
		if p.age() < 5*dashPRInterval {
			t.Errorf("age = %v, want at least 5 ticks", p.age())
		}

		p.fetchedAt = time.Now().Add(-interval)
		open, _, _ := p.get(many)
		if len(calls) != 2 || len(calls[1]) != len(many) {
			t.Fatalf("after the interval: got %d fetches, want a second full one", len(calls))
		}
		if pr := github.FindPRForBranch(open, many[0]); pr == nil || pr.Number != 2 {
			t.Errorf("data was not replaced by the second fetch: %+v", pr)
		}
	})

	t.Run("a new branch is looked up alone, at once", func(t *testing.T) {
		calls = nil
		held, _, _ := p.get(many)
		open, _, _ := p.get(append(many, "me/new"))
		if len(calls) != 1 || len(calls[0]) != 1 || calls[0][0] != "me/new" {
			t.Fatalf("got fetches %v, want one for me/new only", calls)
		}
		if github.FindPRForBranch(open, "me/new") == nil || github.FindPRForBranch(open, many[7]) == nil {
			t.Error("new branch's PR was not merged into the held data")
		}
		if len(held) != len(many) {
			t.Error("slice handed out earlier was modified")
		}
		p.get(append(many, "me/new"))
		if len(calls) != 1 {
			t.Error("the new branch was fetched again before the interval")
		}
	})

	t.Run("a failed refresh keeps the last good data", func(t *testing.T) {
		calls, fail = nil, errors.New("rate limited")
		p.fetchedAt = time.Now().Add(-interval)
		open, _, _ := p.get(many)
		if len(calls) != 1 {
			t.Fatalf("got %d fetches, want 1", len(calls))
		}
		if pr := github.FindPRForBranch(open, many[0]); pr == nil || pr.Number != 2 {
			t.Errorf("got %+v, want the PR from the last good fetch", pr)
		}
		p.get(many)
		if len(calls) != 1 {
			t.Error("a failed refresh must wait out the interval too, not retry every tick")
		}
	})
}

// Rebasing a worktree that is already mid-rebase fails, and the abort that
// follows a failed rebase used to throw the user's own rebase away.
func TestDashRebaseLeavesARebaseInProgressAlone(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) error {
		_, err := git.RunIn(dir, append([]string{"-c", "user.name=t", "-c", "user.email=t@t"}, args...)...)
		return err
	}
	must := func(args ...string) {
		t.Helper()
		if err := run(args...); err != nil {
			t.Fatal(err)
		}
	}
	must("init", "-q", "-b", "main")
	must("commit", "-q", "--allow-empty", "-m", "init")
	must("checkout", "-q", "-b", "feat")
	must("commit", "-q", "--allow-empty", "-m", "work")
	must("checkout", "-q", "main")
	must("commit", "-q", "--allow-empty", "-m", "main moves")
	must("checkout", "-q", "feat")
	// Stops after the first commit with a clean tree, like an `edit` step.
	if run("rebase", "--exec", "false", "main") == nil {
		t.Fatal("rebase should have stopped")
	}
	// The base moves again, so the worktree reads as behind.
	must("update-ref", "refs/heads/main", must2(t, dir, "commit-tree", "-p", "main", "-m", "main moves again", "main^{tree}"))

	localBase := true
	ctx := &cmdContext{Config: &config.Config{BaseBranch: "main", Remote: "origin", LocalBase: &localBase}}
	if _, err := dashRebase(ctx, dir, "feat"); err == nil {
		t.Error("dashRebase should refuse a worktree that is mid-rebase")
	}
	if inProgress, branch := git.RebaseStateIn(dir); !inProgress || branch != "feat" {
		t.Errorf("the rebase in progress was disturbed: in progress %v, branch %q", inProgress, branch)
	}
}

func must2(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := git.RunIn(dir, append([]string{"-c", "user.name=t", "-c", "user.email=t@t"}, args...)...)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// The dashboard fast-forwards a base worktree only when that is all it does:
// clean, strictly behind, nothing under way.
func TestAutoFastForwardBases(t *testing.T) {
	main, run := guardRepo(t)
	other := filepath.Join(filepath.Dir(main), "other")
	run(filepath.Dir(main), "clone", "-q", filepath.Join(filepath.Dir(main), "remote.git"), other)
	run(other, "commit", "-q", "--allow-empty", "-m", "upstream")
	run(other, "push", "-q", "origin", "main")
	run(main, "fetch", "-q", "origin")
	remoteHead := headOf(t, other)

	ctx, err := newContext()
	if err != nil {
		t.Fatal(err)
	}

	writeFiles(t, main, map[string]string{"wip.txt": "x\n"})
	before := headOf(t, main)
	autoFastForwardBases(ctx)
	if headOf(t, main) != before {
		t.Fatal("fast-forwarded a dirty base worktree")
	}

	if err := os.Remove(filepath.Join(main, "wip.txt")); err != nil {
		t.Fatal(err)
	}
	autoFastForwardBases(ctx)
	if headOf(t, main) != remoteHead {
		t.Fatal("clean base worktree behind its remote was not fast-forwarded")
	}

	// Diverged: a local commit and a new remote one. Leave it alone.
	run(main, "commit", "-q", "--allow-empty", "-m", "local")
	run(other, "commit", "-q", "--allow-empty", "-m", "upstream 2")
	run(other, "push", "-q", "origin", "main")
	run(main, "fetch", "-q", "origin")
	before = headOf(t, main)
	autoFastForwardBases(ctx)
	if headOf(t, main) != before {
		t.Fatal("moved a base worktree with commits of its own")
	}
}

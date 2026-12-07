package cmd

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/mvwi/wt/internal/config"
	"github.com/mvwi/wt/internal/git"
)

func TestListLegendShowsOnlyUsedGlyphs(t *testing.T) {
	tests := []struct {
		table, want string
	}{
		{"  feat ⇡2 —\n", "⇡ ahead of base"},
		{"  feat ✓ #12 ○ ✗ 2/36\n", "✓ ok  ✗ fail/changes  ○ none yet"},
		{"  feat — —\n", ""},
	}
	for _, tt := range tests {
		if got := listLegend(tt.table); got != tt.want {
			t.Errorf("listLegend(%q) = %q, want %q", tt.table, got, tt.want)
		}
	}
}

func TestShortName(t *testing.T) {
	flat := "repo-"
	tests := []struct {
		name   string
		prefix *string
		path   string
		want   string
	}{
		{"nested", nil, "/src/wt-repo/feat/foo", "feat/foo"},
		{"nested flat name", nil, "/src/wt-repo/foo", "foo"},
		{"flat prefix", &flat, "/src/repo-feat/foo", "feat/foo"},
		{"main worktree", nil, "/src/repo", "repo"},
		{"outside parent", nil, "/elsewhere/x/foo", "foo"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := &cmdContext{
				Config:    &config.Config{WorktreePrefix: tt.prefix},
				RepoName:  "repo",
				ParentDir: "/src",
			}
			if got := ctx.shortName(tt.path); got != tt.want {
				t.Errorf("shortName(%q) = %q, want %q", tt.path, got, tt.want)
			}
		})
	}
}

// The gather runs on a worker pool with ahead/behind batched into one git
// call. Rows must stay in worktree order and match what each worktree would
// report on its own, including a detached one the batch can't describe.
func TestCollectWorktreeInfos(t *testing.T) {
	main, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	runIn := func(dir string, args ...string) {
		t.Helper()
		if _, err := git.RunIn(dir, append([]string{"-c", "user.name=t", "-c", "user.email=t@t"}, args...)...); err != nil {
			t.Fatal(err)
		}
	}
	runIn(main, "init", "-q", "-b", "main")
	runIn(main, "commit", "-q", "--allow-empty", "-m", "init")
	t.Chdir(main)

	const n = 12 // more worktrees than workers
	paths := make([]string, n)
	for i := range n {
		paths[i] = filepath.Join(filepath.Dir(main), fmt.Sprintf("wt-%02d", i))
		runIn(main, "worktree", "add", "-q", "-b", fmt.Sprintf("me/f%02d", i), paths[i])
		for range i {
			runIn(paths[i], "commit", "-q", "--allow-empty", "-m", "work")
		}
	}
	runIn(main, "commit", "-q", "--allow-empty", "-m", "main moves")
	for _, name := range []string{"a.txt", "b.txt"} {
		if err := os.WriteFile(filepath.Join(paths[3], name), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	runIn(paths[5], "checkout", "-q", "--detach")
	runIn(paths[5], "commit", "-q", "--allow-empty", "-m", "detached work")

	// Worktree 8 stops mid-rebase: one commit of its own, then a second that
	// conflicts with main. Git reports it detached until the rebase ends.
	writeFile := func(path, content string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(filepath.Join(main, "clash"), "main\n")
	runIn(main, "add", "clash")
	runIn(main, "commit", "-q", "-m", "main adds clash")
	runIn(main, "branch", "-f", "onto", "main")
	runIn(main, "reset", "-q", "--hard", "HEAD~1")
	writeFile(filepath.Join(paths[8], "clash"), "feature\n")
	runIn(paths[8], "add", "clash")
	runIn(paths[8], "commit", "-q", "-m", "feature adds clash")
	if _, err := git.RunIn(paths[8], "-c", "user.name=t", "-c", "user.email=t@t", "rebase", "onto"); err == nil {
		t.Fatal("rebase should have stopped on a conflict")
	}

	localBase := true
	ctx := &cmdContext{
		Config:       &config.Config{BaseBranch: "main", Remote: "origin", LocalBase: &localBase},
		RepoName:     filepath.Base(main),
		MainWorktree: main,
		ParentDir:    filepath.Dir(main),
	}
	worktrees, err := git.ListWorktrees()
	if err != nil {
		t.Fatal(err)
	}

	check := func(t *testing.T, wantBehind int) {
		infos, branches := collectWorktreeInfos(ctx, paths[2], worktrees)
		if len(infos) != n+1 || len(branches) != n {
			t.Fatalf("got %d infos and %d feature branches, want %d and %d", len(infos), len(branches), n+1, n)
		}
		if infos[0].Path != main || infos[0].Age != "" || infos[0].Ahead != 0 {
			t.Errorf("base row: got %+v", infos[0])
		}
		for i := range n {
			info := infos[i+1]
			wantBranch := fmt.Sprintf("me/f%02d", i)
			wantAhead := i
			if i == 5 {
				wantBranch, wantAhead = "HEAD", 6
			}
			if info.Rebasing != (i == 8) {
				t.Errorf("row %d: Rebasing = %v", i, info.Rebasing)
			}
			if i == 8 {
				// Keeps its branch; its counts are whatever the half-done
				// rebase has reached, so they are not checked here.
				if info.Branch != wantBranch || branches[i] != wantBranch {
					t.Errorf("mid-rebase row: got branch %s, want %s", info.Branch, wantBranch)
				}
				continue
			}
			if wantBehind == 0 {
				wantAhead = 0 // no base to measure against
			}
			if info.Path != paths[i] || info.Branch != wantBranch || branches[i] != wantBranch {
				t.Errorf("row %d: got path %s branch %s (feature branch %s)", i, info.Path, info.Branch, branches[i])
			}
			if info.Ahead != wantAhead || info.Behind != wantBehind {
				t.Errorf("row %d: got ahead %d behind %d, want %d and %d", i, info.Ahead, info.Behind, wantAhead, wantBehind)
			}
			if info.Age == "" {
				t.Errorf("row %d: no commit age", i)
			}
			if wantDirty := map[int]int{3: 2}[i]; info.DirtyCount != wantDirty {
				t.Errorf("row %d: got %d dirty, want %d", i, info.DirtyCount, wantDirty)
			}
			if info.IsCurrent != (i == 2) {
				t.Errorf("row %d: IsCurrent = %v", i, info.IsCurrent)
			}
		}
	}

	t.Run("batched", func(t *testing.T) { check(t, 1) })

	// A slow batch call in a repo with no commit-graph switches later calls
	// to the per-worktree path; with a graph, slowness changes nothing.
	t.Run("slow batch", func(t *testing.T) {
		old := slowBatch
		slowBatch = 0
		t.Cleanup(func() { slowBatch = old; batchTooSlow.Store(false) })

		runIn(main, "commit-graph", "write", "--reachable")
		check(t, 1)
		if !git.HasCommitGraph() || batchTooSlow.Load() {
			t.Fatalf("with a commit-graph: HasCommitGraph=%v batchTooSlow=%v", git.HasCommitGraph(), batchTooSlow.Load())
		}
		if err := os.RemoveAll(filepath.Join(main, ".git", "objects", "info")); err != nil {
			t.Fatal(err)
		}
		check(t, 1)
		if !batchTooSlow.Load() {
			t.Fatal("a slow batch with no commit-graph should set batchTooSlow")
		}
		check(t, 1) // now from the per-worktree calls
	})

	// origin/main doesn't exist here, so the batch call fails and every row
	// falls back to asking its own worktree, as it did before the batch.
	t.Run("base does not resolve", func(t *testing.T) {
		ctx.Config.LocalBase = nil
		check(t, 0)
	})
}

func TestPRBranchesDropsDetachedHead(t *testing.T) {
	in := []string{"me/a", "HEAD", "me/b"}
	got := prBranches(in)
	if len(got) != 2 || got[0] != "me/a" || got[1] != "me/b" {
		t.Errorf("got %v, want the two real branches", got)
	}
	if in[1] != "HEAD" {
		t.Error("the caller's slice was modified")
	}
}

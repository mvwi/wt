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

	// origin/main doesn't exist here, so the batch call fails and every row
	// falls back to asking its own worktree, as it did before the batch.
	t.Run("base does not resolve", func(t *testing.T) {
		ctx.Config.LocalBase = nil
		check(t, 0)
	})
}

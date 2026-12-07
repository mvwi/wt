package cmd

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/mvwi/wt/internal/config"
	"github.com/mvwi/wt/internal/git"
)

func testContext(t *testing.T) *cmdContext {
	return &cmdContext{
		Config:       &config.Config{BaseBranch: "main", Remote: "origin"},
		RepoName:     "repo",
		MainWorktree: "/src/repo",
		ParentDir:    "/src",
		Username:     "me",
	}
}

func TestMatchWorktrees(t *testing.T) {
	wts := []git.Worktree{
		{Path: "/src/repo", Branch: "main"},
		{Path: "/src/wt-repo/api-auth", Branch: "me/api-auth"},
		{Path: "/src/wt-repo/api-authz", Branch: "me/api-authz"},
		{Path: "/src/wt-repo/ui-auth", Branch: "me/ui-auth"},
		{Path: "/src/wt-repo/sidebar", Branch: "me/sidebar"},
		{Path: "/src/wt-repo/feat/login", Branch: "me/feat/login"},
	}
	tests := []struct {
		name      string
		want      []string
		wantFuzzy bool
	}{
		{"main", []string{"/src/repo"}, false},
		{"repo", []string{"/src/repo"}, false},
		{"me/sidebar", []string{"/src/wt-repo/sidebar"}, false},
		{"auth", []string{"/src/wt-repo/api-auth", "/src/wt-repo/ui-auth"}, false},
		{"authz", []string{"/src/wt-repo/api-authz"}, false},
		{"sidebar", []string{"/src/wt-repo/sidebar"}, false},
		{"feat/login", []string{"/src/wt-repo/feat/login"}, false},
		{"login", []string{"/src/wt-repo/feat/login"}, false},
		// "feat" is a directory on disk but not a worktree: never an exact match.
		{"feat", []string{"/src/wt-repo/feat/login"}, true},
		{"side", []string{"/src/wt-repo/sidebar"}, true},
		{"api", []string{"/src/wt-repo/api-auth", "/src/wt-repo/api-authz"}, true},
		{"nope", nil, true},
	}
	ctx := testContext(t)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, fuzzy := matchWorktrees(ctx, wts, tt.name)
			var paths []string
			for _, m := range got {
				paths = append(paths, m.Path)
			}
			if !slices.Equal(paths, tt.want) || (len(got) > 0 && fuzzy != tt.wantFuzzy) {
				t.Errorf("matchWorktrees(%q) = %v, fuzzy=%v; want %v, fuzzy=%v", tt.name, paths, fuzzy, tt.want, tt.wantFuzzy)
			}
		})
	}
}

func TestResolveWorktreeAmbiguousErrors(t *testing.T) {
	// go test's stdin is not a terminal, so no fzf: expect an error listing both.
	wts := []git.Worktree{
		{Path: "/src/wt-repo/api-auth", Branch: "me/api-auth"},
		{Path: "/src/wt-repo/ui-auth", Branch: "me/ui-auth"},
	}
	got, _, err := resolveWorktree(testContext(t), wts, "auth")
	if err == nil || got != "" {
		t.Fatalf("resolveWorktree = %q, %v; want an error", got, err)
	}
}

func TestValidateName(t *testing.T) {
	ctx := testContext(t)
	for _, tt := range []struct {
		name string
		ok   bool
	}{
		{"sidebar", true},
		{"fix-123", true},
		{"main", false},
		{"master", false},
		{"repo", false},
		{"has space", false},
		{"-x", false},
		{"bad..dots", false},
		{"ends.lock", false},
	} {
		if err := validateName(ctx, tt.name); (err == nil) != tt.ok {
			t.Errorf("validateName(%q) = %v, want ok=%v", tt.name, err, tt.ok)
		}
	}
}

// With no name and no terminal there is nobody to drive the picker: switch
// must fail at once, not start fzf and wait.
func TestSwitchNoNameNoTerminalErrors(t *testing.T) {
	main, _ := guardRepo(t)
	bin := t.TempDir()
	// A stand-in fzf that picks the main worktree, so an unfixed switch returns nil.
	fzf := "#!/bin/sh\nprintf '  x|main|%s\\n' \"$PICK\"\n"
	if err := os.WriteFile(filepath.Join(bin, "fzf"), []byte(fzf), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("PICK", main)
	t.Setenv("WT_CD_FILE", filepath.Join(t.TempDir(), "cd"))

	ctx, err := newContext()
	if err != nil {
		t.Fatal(err)
	}
	// go test's stdin is not a terminal.
	if err := switchInteractive(ctx, []git.Worktree{{Path: main, Branch: "main"}}, main); err == nil {
		t.Fatal("switch with no name and no terminal = nil, want an error")
	}
}

// Switching to the worktree you are already in must leave "wt switch -"
// pointing at the one you came from.
func TestSwitchToSelfKeepsPrevious(t *testing.T) {
	main, run := guardRepo(t)
	a := filepath.Join(filepath.Dir(main), "wt-repo-a")
	run(main, "worktree", "add", "-q", "-b", "me/a", a, "main")
	t.Setenv("WT_CD_FILE", filepath.Join(t.TempDir(), "cd"))
	ctx, err := newContext()
	if err != nil {
		t.Fatal(err)
	}

	if err := finishSwitch(ctx, a, main); err != nil { // a → main
		t.Fatal(err)
	}
	if err := finishSwitch(ctx, main, main); err != nil { // main → main
		t.Fatal(err)
	}
	prev, err := prevWorktreePath()
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(prev); string(got) != a {
		t.Errorf("previous worktree = %q, want %q", got, a)
	}
}

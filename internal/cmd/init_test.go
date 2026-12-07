package cmd

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/mvwi/wt/internal/git"
)

func TestDetectInit(t *testing.T) {
	t.Run("detects pnpm and env files", func(t *testing.T) {
		dir := t.TempDir()
		touch(t, dir, "pnpm-lock.yaml")
		touch(t, dir, ".env")
		touch(t, dir, ".env.development")

		copyFiles, commands := detectInit(dir)

		if len(copyFiles) != 2 || copyFiles[0] != ".env" || copyFiles[1] != ".env.development" {
			t.Errorf("copyFiles = %v, want [.env .env.development]", copyFiles)
		}
		if len(commands) != 1 || commands[0] != "pnpm install --frozen-lockfile" {
			t.Errorf("commands = %v, want [pnpm install --frozen-lockfile]", commands)
		}
	})

	t.Run("detects yarn", func(t *testing.T) {
		dir := t.TempDir()
		touch(t, dir, "yarn.lock")

		_, commands := detectInit(dir)

		if len(commands) != 1 || commands[0] != "yarn install --frozen-lockfile" {
			t.Errorf("commands = %v, want [yarn install --frozen-lockfile]", commands)
		}
	})

	t.Run("detects go module", func(t *testing.T) {
		dir := t.TempDir()
		touch(t, dir, "go.sum")

		_, commands := detectInit(dir)

		if len(commands) != 1 || commands[0] != "go mod download" {
			t.Errorf("commands = %v, want [go mod download]", commands)
		}
	})

	t.Run("first lockfile wins", func(t *testing.T) {
		dir := t.TempDir()
		touch(t, dir, "pnpm-lock.yaml")
		touch(t, dir, "package-lock.json")

		_, commands := detectInit(dir)

		if len(commands) != 1 || commands[0] != "pnpm install --frozen-lockfile" {
			t.Errorf("commands = %v, want [pnpm install --frozen-lockfile] (first lockfile should win)", commands)
		}
	})

	t.Run("nothing detected in empty dir", func(t *testing.T) {
		dir := t.TempDir()

		copyFiles, commands := detectInit(dir)

		if len(copyFiles) != 0 {
			t.Errorf("copyFiles = %v, want empty", copyFiles)
		}
		if len(commands) != 0 {
			t.Errorf("commands = %v, want empty", commands)
		}
	})

	t.Run("only env files no lockfile", func(t *testing.T) {
		dir := t.TempDir()
		touch(t, dir, ".env")
		touch(t, dir, ".env.test")

		copyFiles, commands := detectInit(dir)

		if len(copyFiles) != 2 {
			t.Errorf("copyFiles = %v, want [.env .env.test]", copyFiles)
		}
		if len(commands) != 0 {
			t.Errorf("commands = %v, want empty", commands)
		}
	})

	t.Run("detects .claude directory", func(t *testing.T) {
		dir := t.TempDir()
		mkdir(t, dir, ".claude")

		copyFiles, _ := detectInit(dir)

		if !slices.Contains(copyFiles, ".claude") {
			t.Errorf("copyFiles = %v, want to contain .claude", copyFiles)
		}
	})

	t.Run("detects .cursorrules file", func(t *testing.T) {
		dir := t.TempDir()
		touch(t, dir, ".cursorrules")

		copyFiles, _ := detectInit(dir)

		if !slices.Contains(copyFiles, ".cursorrules") {
			t.Errorf("copyFiles = %v, want to contain .cursorrules", copyFiles)
		}
	})

	t.Run("detects .cursor/rules directory", func(t *testing.T) {
		dir := t.TempDir()
		mkdir(t, dir, ".cursor")
		mkdir(t, dir, ".cursor/rules")

		copyFiles, _ := detectInit(dir)

		if !slices.Contains(copyFiles, ".cursor/rules") {
			t.Errorf("copyFiles = %v, want to contain .cursor/rules", copyFiles)
		}
	})

	t.Run("detects prisma schema at root", func(t *testing.T) {
		dir := t.TempDir()
		touch(t, dir, "pnpm-lock.yaml")
		mkdir(t, dir, "prisma")
		touch(t, dir, "prisma/schema.prisma")

		_, commands := detectInit(dir)

		if !slices.Contains(commands, "pnpm exec prisma generate --schema prisma/schema.prisma") {
			t.Errorf("commands = %v, want to contain 'pnpm exec prisma generate --schema prisma/schema.prisma'", commands)
		}
	})

	t.Run("detects prisma schema in nested package", func(t *testing.T) {
		dir := t.TempDir()
		touch(t, dir, "pnpm-lock.yaml")
		mkdir(t, dir, "packages/db/prisma")
		touch(t, dir, "packages/db/prisma/schema.prisma")

		_, commands := detectInit(dir)

		if !slices.Contains(commands, "pnpm exec prisma generate --schema packages/db/prisma/schema.prisma") {
			t.Errorf("commands = %v, want to contain 'pnpm exec prisma generate --schema packages/db/prisma/schema.prisma'", commands)
		}
	})

	t.Run("no prisma without JS package manager", func(t *testing.T) {
		dir := t.TempDir()
		touch(t, dir, "go.sum")
		mkdir(t, dir, "prisma")
		touch(t, dir, "prisma/schema.prisma")

		_, commands := detectInit(dir)

		if slices.Contains(commands, "prisma generate") {
			t.Errorf("commands = %v, should not contain prisma generate without JS package manager", commands)
		}
	})

	t.Run("prisma skips node_modules", func(t *testing.T) {
		dir := t.TempDir()
		touch(t, dir, "pnpm-lock.yaml")
		mkdir(t, dir, "node_modules/.prisma")
		touch(t, dir, "node_modules/.prisma/schema.prisma")

		_, commands := detectInit(dir)

		if slices.Contains(commands, "pnpm exec prisma generate") {
			t.Errorf("commands = %v, should not detect prisma inside node_modules", commands)
		}
	})

	t.Run("absent AI configs not detected", func(t *testing.T) {
		dir := t.TempDir()
		touch(t, dir, ".env")

		copyFiles, _ := detectInit(dir)

		for _, f := range copyFiles {
			if f == ".claude" || f == ".cursorrules" || f == ".cursor/rules" {
				t.Errorf("copyFiles = %v, should not contain AI configs when absent", copyFiles)
			}
		}
	})
}

func TestCopyDirRecursive(t *testing.T) {
	t.Run("copies nested files preserving structure", func(t *testing.T) {
		src := t.TempDir()
		dst := filepath.Join(t.TempDir(), "dest")

		// Create nested structure
		mkdir(t, src, "sub")
		mkdir(t, src, "sub/deep")
		writeFile(t, filepath.Join(src, "root.txt"), "root")
		writeFile(t, filepath.Join(src, "sub", "mid.txt"), "mid")
		writeFile(t, filepath.Join(src, "sub", "deep", "leaf.txt"), "leaf")

		if err := copyDirRecursive(src, dst); err != nil {
			t.Fatalf("copyDirRecursive failed: %v", err)
		}

		// Verify all files exist with correct content
		for _, tc := range []struct {
			path    string
			content string
		}{
			{"root.txt", "root"},
			{"sub/mid.txt", "mid"},
			{"sub/deep/leaf.txt", "leaf"},
		} {
			data, err := os.ReadFile(filepath.Join(dst, tc.path))
			if err != nil {
				t.Errorf("missing %s: %v", tc.path, err)
				continue
			}
			if string(data) != tc.content {
				t.Errorf("%s = %q, want %q", tc.path, data, tc.content)
			}
		}
	})

	t.Run("preserves file permissions", func(t *testing.T) {
		src := t.TempDir()
		dst := filepath.Join(t.TempDir(), "dest")

		if err := os.WriteFile(filepath.Join(src, "exec.sh"), []byte("#!/bin/sh"), 0755); err != nil {
			t.Fatal(err)
		}

		if err := copyDirRecursive(src, dst); err != nil {
			t.Fatalf("copyDirRecursive failed: %v", err)
		}

		info, err := os.Stat(filepath.Join(dst, "exec.sh"))
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm()&0111 == 0 {
			t.Errorf("exec.sh lost execute permission: %v", info.Mode())
		}
	})
}

func touch(t *testing.T, dir, name string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), nil, 0644); err != nil {
		t.Fatal(err)
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
}

func mkdir(t *testing.T, parts ...string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(parts...), 0755); err != nil {
		t.Fatal(err)
	}
}

// initRepo is newRepo plus a linked worktree and a .env in the main worktree.
func initRepo(t *testing.T) (ctx *cmdContext, wt string) {
	t.Helper()
	ctx, run := newRepo(t)
	t.Setenv("HOME", t.TempDir()) // runInit loads the global config
	t.Setenv("XDG_CONFIG_HOME", "")
	wt = ctx.worktreePath("w")
	run("worktree", "add", "-q", "-b", "me/w", wt)
	writeFile(t, filepath.Join(ctx.MainWorktree, ".env"), "SECRET=1\n")
	return ctx, wt
}

// `wt init` from a subdirectory sets up the worktree, not the subdirectory.
func TestInitFromSubdirectory(t *testing.T) {
	_, wt := initRepo(t)
	mkdir(t, wt, "sub")
	t.Chdir(filepath.Join(wt, "sub"))

	if err := runInit(nil, nil); err != nil {
		t.Fatal(err)
	}
	if !fileExists(filepath.Join(wt, ".env")) {
		t.Error(".env is missing from the worktree root")
	}
	if fileExists(filepath.Join(wt, "sub", ".env")) {
		t.Error(".env was copied into the subdirectory")
	}
}

// A dangling symlink where a copied file should go counts as "already
// exists": copying through it would write outside the worktree.
func TestInitDoesNotWriteThroughSymlink(t *testing.T) {
	ctx, wt := initRepo(t)
	outside := filepath.Join(t.TempDir(), "outside")
	if err := os.Symlink(outside, filepath.Join(wt, ".env")); err != nil {
		t.Fatal(err)
	}

	if err := runInitIn(wt, ctx); err != nil {
		t.Fatal(err)
	}
	if fileExists(outside) {
		t.Errorf("init wrote through the symlink to %s", outside)
	}
}

// Symlinks inside a copied directory stay symlinks, and the copy goes on.
func TestCopyDirRecursiveKeepsSymlinks(t *testing.T) {
	src, dst := filepath.Join(t.TempDir(), "src"), filepath.Join(t.TempDir(), "dst")
	mkdir(t, src, "real")
	writeFile(t, filepath.Join(src, "a"), "a")
	writeFile(t, filepath.Join(src, "zz"), "z")
	links := map[string]string{"dirlink": "real", "filelink": "a"}
	for link, to := range links {
		if err := os.Symlink(to, filepath.Join(src, link)); err != nil {
			t.Fatal(err)
		}
	}

	if err := copyDirRecursive(src, dst); err != nil {
		t.Fatalf("copyDirRecursive: %v", err)
	}
	for link, to := range links {
		if got, err := os.Readlink(filepath.Join(dst, link)); err != nil || got != to {
			t.Errorf("%s = link to %q (%v), want link to %q", link, got, err, to)
		}
	}
	if !fileExists(filepath.Join(dst, "zz")) {
		t.Error("files after a symlink were not copied")
	}
}

// A checkout nested in a copied directory (.claude/worktrees/<agent>) is left
// out: its .git file would make the copy a second working dir of that worktree.
func TestCopyDirRecursiveSkipsCheckouts(t *testing.T) {
	src, dst := filepath.Join(t.TempDir(), "src"), filepath.Join(t.TempDir(), "dst")
	mkdir(t, src, "worktrees", "agent")
	writeFile(t, filepath.Join(src, "settings.json"), "{}")
	writeFile(t, filepath.Join(src, "worktrees", "agent", ".git"), "gitdir: /somewhere")
	writeFile(t, filepath.Join(src, "worktrees", "agent", "code"), "x")

	if err := copyDirRecursive(src, dst); err != nil {
		t.Fatalf("copyDirRecursive: %v", err)
	}
	if !fileExists(filepath.Join(dst, "settings.json")) {
		t.Error("settings.json was not copied")
	}
	if fileExists(filepath.Join(dst, "worktrees", "agent")) {
		t.Error("a nested checkout was copied")
	}
}

// A linked worktree inside the main checkout (.claude/worktrees/<agent>) is
// a worktree, not "the main repo". The main checkout's own subdirectories
// still are.
func TestInitInNestedWorktree(t *testing.T) {
	ctx, _ := initRepo(t)
	nested := filepath.Join(ctx.MainWorktree, "nested", "wt")
	if _, err := git.Run("worktree", "add", "-q", "-b", "me/nested", nested); err != nil {
		t.Fatal(err)
	}
	t.Chdir(nested)
	if err := runInit(nil, nil); err != nil {
		t.Fatalf("init in a nested worktree: %v", err)
	}
	if !fileExists(filepath.Join(nested, ".env")) {
		t.Error(".env was not copied into the nested worktree")
	}

	t.Chdir(filepath.Join(ctx.MainWorktree, "nested"))
	if err := runInit(nil, nil); err == nil {
		t.Error("init ran in a subdirectory of the main checkout")
	}
}

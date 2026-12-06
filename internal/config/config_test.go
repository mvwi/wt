package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMergeConfig(t *testing.T) {
	t.Run("overrides non-zero string fields", func(t *testing.T) {
		dst := &Config{BaseBranch: "main", Remote: "origin"}
		src := &Config{BaseBranch: "staging"}
		mergeConfig(dst, src)

		if dst.BaseBranch != "staging" {
			t.Errorf("BaseBranch = %q, want %q", dst.BaseBranch, "staging")
		}
		if dst.Remote != "origin" {
			t.Errorf("Remote = %q, want %q (should not be overwritten by zero value)", dst.Remote, "origin")
		}
	})

	t.Run("zero values do not override", func(t *testing.T) {
		fix := "fix"
		wtPrefix := "wt-"
		dst := &Config{
			BaseBranch:     "develop",
			Remote:         "upstream",
			BranchPrefix:   &fix,
			WorktreePrefix: &wtPrefix,
			StaleThreshold: 14,
			Init: InitConfig{
				CopyFiles: []string{".env"},
				Commands:  []string{"make build"},
			},
		}
		src := &Config{} // all zero/nil values
		mergeConfig(dst, src)

		if dst.BaseBranch != "develop" {
			t.Errorf("BaseBranch was overwritten by zero value")
		}
		if dst.StaleThreshold != 14 {
			t.Errorf("StaleThreshold was overwritten by zero value")
		}
		if len(dst.Init.CopyFiles) != 1 || dst.Init.CopyFiles[0] != ".env" {
			t.Errorf("CopyFiles was overwritten by zero value")
		}
	})

	t.Run("explicit empty string overrides non-empty", func(t *testing.T) {
		fix := "fix"
		empty := ""
		dst := &Config{BranchPrefix: &fix}
		src := &Config{BranchPrefix: &empty}
		mergeConfig(dst, src)

		if dst.BranchPrefix == nil || *dst.BranchPrefix != "" {
			t.Errorf("BranchPrefix should be explicitly empty, got %v", dst.BranchPrefix)
		}
	})

	t.Run("slices replace entirely", func(t *testing.T) {
		dst := &Config{Init: InitConfig{CopyFiles: []string{".env", ".env.local"}}}
		src := &Config{Init: InitConfig{CopyFiles: []string{".env.production"}}}
		mergeConfig(dst, src)

		if len(dst.Init.CopyFiles) != 1 || dst.Init.CopyFiles[0] != ".env.production" {
			t.Errorf("CopyFiles = %v, want [.env.production]", dst.Init.CopyFiles)
		}
	})
}

func TestLoad(t *testing.T) {
	t.Run("defaults when no config files exist", func(t *testing.T) {
		dir := t.TempDir()
		cfg, err := Load(dir, "myrepo")
		if err != nil {
			t.Fatal(err)
		}

		if cfg.BaseBranch != "main" {
			t.Errorf("BaseBranch = %q, want %q", cfg.BaseBranch, "main")
		}
		if cfg.Remote != "origin" {
			t.Errorf("Remote = %q, want %q", cfg.Remote, "origin")
		}
	})

	t.Run("repo-local .wt.toml overrides defaults", func(t *testing.T) {
		dir := t.TempDir()
		err := os.WriteFile(filepath.Join(dir, ".wt.toml"), []byte(`
base_branch = "staging"
branch_prefix = "fix"
`), 0644)
		if err != nil {
			t.Fatal(err)
		}

		cfg, err := Load(dir, "myrepo")
		if err != nil {
			t.Fatal(err)
		}

		if cfg.BaseBranch != "staging" {
			t.Errorf("BaseBranch = %q, want %q", cfg.BaseBranch, "staging")
		}
		if cfg.BranchPrefix == nil || *cfg.BranchPrefix != "fix" {
			t.Errorf("BranchPrefix = %v, want %q", cfg.BranchPrefix, "fix")
		}
		if cfg.Remote != "origin" {
			t.Errorf("Remote = %q, want %q (default should survive)", cfg.Remote, "origin")
		}
	})

	t.Run("malformed toml returns error", func(t *testing.T) {
		dir := t.TempDir()
		err := os.WriteFile(filepath.Join(dir, ".wt.toml"), []byte(`not valid toml ===`), 0644)
		if err != nil {
			t.Fatal(err)
		}

		_, err = Load(dir, "myrepo")
		if err == nil {
			t.Error("expected error for malformed TOML, got nil")
		}
	})

	t.Run("init section loads correctly", func(t *testing.T) {
		dir := t.TempDir()
		err := os.WriteFile(filepath.Join(dir, ".wt.toml"), []byte(`
[init]
copy_files = [".env", ".env.local"]
commands = ["pnpm install", "npx prisma generate"]
`), 0644)
		if err != nil {
			t.Fatal(err)
		}

		cfg, err := Load(dir, "myrepo")
		if err != nil {
			t.Fatal(err)
		}

		if len(cfg.Init.CopyFiles) != 2 || cfg.Init.CopyFiles[0] != ".env" {
			t.Errorf("CopyFiles = %v, want [.env .env.local]", cfg.Init.CopyFiles)
		}
		if len(cfg.Init.Commands) != 2 || cfg.Init.Commands[0] != "pnpm install" {
			t.Errorf("Commands = %v, want [pnpm install, npx prisma generate]", cfg.Init.Commands)
		}
	})
}

func TestLoadHooksAndEnv(t *testing.T) {
	dir := t.TempDir()
	err := os.WriteFile(filepath.Join(dir, ".wt.toml"), []byte(`
port_base = 4000

[init]
clone_dirs = ["node_modules"]
env = { PORT = "{port}", COMPOSE_PROJECT_NAME = "{repo}-{name}" }
env_file = ".env.local"

[hooks]
post_new = ["echo new"]
pre_close = ["docker compose down"]
post_close = ["echo bye"]
`), 0644)
	if err != nil {
		t.Fatal(err)
	}

	cfg, err := Load(dir, "myrepo")
	if err != nil {
		t.Fatal(err)
	}

	if cfg.EffectivePortBase() != 4000 {
		t.Errorf("PortBase = %d, want 4000", cfg.EffectivePortBase())
	}
	if len(cfg.Init.CloneDirs) != 1 || cfg.Init.CloneDirs[0] != "node_modules" {
		t.Errorf("CloneDirs = %v", cfg.Init.CloneDirs)
	}
	if cfg.Init.Env["PORT"] != "{port}" || cfg.Init.Env["COMPOSE_PROJECT_NAME"] != "{repo}-{name}" {
		t.Errorf("Env = %v", cfg.Init.Env)
	}
	if cfg.EffectiveEnvFile() != ".env.local" {
		t.Errorf("EnvFile = %q", cfg.EffectiveEnvFile())
	}
	// A repo's .wt.toml must not set hooks: they run without being asked for.
	if len(cfg.Hooks.PostNew)+len(cfg.Hooks.PreClose)+len(cfg.Hooks.PostClose) != 0 || !cfg.RepoHooksIgnored {
		t.Errorf("repo hooks should be ignored: Hooks = %+v, ignored = %v", cfg.Hooks, cfg.RepoHooksIgnored)
	}

	empty := &Config{}
	if empty.EffectivePortBase() != 3000 || empty.EffectiveEnvFile() != ".env" {
		t.Errorf("defaults: port base %d, env file %q", empty.EffectivePortBase(), empty.EffectiveEnvFile())
	}
}

func TestLoadHooksFromGlobalConfig(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if err := os.MkdirAll(filepath.Join(home, ".config", "wt"), 0755); err != nil {
		t.Fatal(err)
	}
	err := os.WriteFile(filepath.Join(home, ".config", "wt", "config.toml"), []byte(`
[hooks]
post_new = ["echo all"]

[repos.myrepo.hooks]
pre_close = ["docker compose down"]
`), 0644)
	if err != nil {
		t.Fatal(err)
	}

	cfg, err := Load(t.TempDir(), "myrepo")
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Hooks.PostNew) != 1 || len(cfg.Hooks.PreClose) != 1 || cfg.RepoHooksIgnored {
		t.Errorf("Hooks = %+v, ignored = %v", cfg.Hooks, cfg.RepoHooksIgnored)
	}
}

func TestEffectiveWorktreeDir(t *testing.T) {
	tests := []struct {
		name     string
		prefix   *string
		repoName string
		input    string
		want     string
	}{
		{"default pattern", nil, "myrepo", "feat", "wt-myrepo/feat"},
		{"explicit prefix", new("wt-"), "myrepo", "feat", "wt-feat"},
		{"explicit empty prefix", new(""), "myrepo", "feat", "feat"},
		{"empty repo name", nil, "", "feat", "wt-/feat"},
		{"empty worktree name", nil, "myrepo", "", "wt-myrepo"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := &Config{WorktreePrefix: tt.prefix}
			got := cfg.EffectiveWorktreeDir(tt.repoName, tt.input)
			if got != tt.want {
				t.Errorf("EffectiveWorktreeDir(%q, %q) = %q, want %q", tt.repoName, tt.input, got, tt.want)
			}
		})
	}
}

func TestEffectiveBranchName(t *testing.T) {
	tests := []struct {
		name        string
		prefix      *string
		gitUsername string
		input       string
		want        string
	}{
		{"with config prefix", new("michael"), "ignored", "sidebar", "michael/sidebar"},
		{"falls back to git username", nil, "jane", "sidebar", "jane/sidebar"},
		{"no prefix at all", nil, "", "sidebar", "sidebar"},
		{"explicit empty disables prefix", new(""), "jane", "sidebar", "sidebar"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := &Config{BranchPrefix: tt.prefix}
			got := cfg.EffectiveBranchName(tt.input, tt.gitUsername)
			if got != tt.want {
				t.Errorf("EffectiveBranchName(%q, %q) = %q, want %q", tt.input, tt.gitUsername, got, tt.want)
			}
		})
	}
}

// local_base is off by default, can be turned on globally, and a repo's
// .wt.toml can turn it back off.
func TestLoadLocalBase(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	repo := t.TempDir()
	write := func(path, s string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	load := func() bool {
		t.Helper()
		cfg, err := Load(repo, "acq")
		if err != nil {
			t.Fatal(err)
		}
		return cfg.IsLocalBase()
	}

	if load() {
		t.Error("local_base on by default")
	}
	write(filepath.Join(home, ".config", "wt", "config.toml"), "[repos.acq]\nlocal_base = true\n")
	if !load() {
		t.Error("global [repos.acq] local_base = true did not turn it on")
	}
	write(filepath.Join(repo, ".wt.toml"), "local_base = false\n")
	if load() {
		t.Error(".wt.toml local_base = false did not turn it off")
	}
}

// A repo's .wt.toml must not slip options into git: remote = "--upload-pack=cmd"
// would run cmd on the next fetch.
func TestLoadRejectsOptionLikeValues(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for _, line := range []string{
		`remote = "--upload-pack=touch pwned;"`,
		`base_branch = "-x"`,
		`branch_prefix = "--force"`,
		`worktree_prefix = "-c"`,
		`base_branch = "+x:main"`,
		`base_branch = "refs/heads/main"`,
		`remote = "https://evil.example/repo"`,
		`remote = "origin:x"`,
		`branch_prefix = "a..b"`,
	} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, ".wt.toml"), []byte(line+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(dir, "repo"); err == nil {
			t.Errorf("Load accepted %s", line)
		}
	}
}

func TestLoadAcceptsUsualValues(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	toml := "remote = \"upstream\"\nbase_branch = \"release/2.x\"\nbranch_prefix = \"\"\n"
	if err := os.WriteFile(filepath.Join(dir, ".wt.toml"), []byte(toml), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(dir, "repo"); err != nil {
		t.Errorf("Load = %v", err)
	}
}

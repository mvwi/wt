package cmd

import (
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/mvwi/wt/internal/git"
	"github.com/mvwi/wt/internal/ui"
	"github.com/spf13/cobra"
)

var initCmd = &cobra.Command{
	Use:     "init",
	GroupID: groupWorkflow,
	Short:   "Initialize worktree (copy files, run commands)",
	Long: `Initialize a worktree for development.

When [init] is configured in .wt.toml, runs exactly those steps:

  copy_files — files copied from the main worktree (if missing)
  commands   — shell commands run sequentially

These add to the configured or detected steps:

  clone_dirs — dirs cloned copy-on-write from the main worktree (if missing)
  env        — KEY = "template" lines written into .env (or env_file);
               templates may use {index} {port} {name} {branch} {repo}

Commands see WT_NAME, WT_PATH, WT_BRANCH, WT_MAIN, WT_REPO, WT_INDEX and WT_PORT.

When no [init] section exists, auto-detects common patterns:

  • Copies .env files found in the main worktree
  • Copies AI config (.claude, .cursorrules, .cursor/rules)
  • Detects package manager from lockfile and runs install
  • Detects Prisma schema and runs prisma generate

Example config (overrides auto-detection):

  [init]
  copy_files = [".env", ".env.local"]
  commands = ["pnpm install", "npx prisma generate"]`,
	Example: `  wt init                 Initialize current worktree
  wt new feature --init   Create worktree + initialize in one step`,
	RunE: runInit,
}

func init() {
	rootCmd.AddCommand(initCmd)
}

func runInit(cmd *cobra.Command, args []string) error {
	ctx, err := newContext()
	if err != nil {
		return err
	}

	// The worktree root, not cwd: the user may be in a subdirectory.
	root, err := git.TopLevel()
	if err != nil {
		return err
	}
	return runInitIn(root, ctx)
}

// initStep records the outcome of a single initialization step.
type initStep struct {
	label  string // e.g. "copy .env" or "pnpm install"
	status string // "ok", "skip", "fail"
	detail string // reason for skip/fail, empty on success
}

func runInitIn(dir string, ctx *cmdContext) error {
	// Check if we're in the main repo
	// dir is a worktree root, so a worktree nested in the main checkout passes.
	if dir == ctx.MainWorktree {
		return fmt.Errorf("you're in the main repo\n   Switch to a worktree first: wt switch <name>")
	}

	cfg := ctx.Config.Init
	copyFiles := cfg.CopyFiles
	commands := cfg.Commands
	configured := len(copyFiles) > 0 || len(commands) > 0

	// Auto-detect when no [init] steps are configured. clone_dirs and env
	// add to either set of steps.
	if !configured {
		copyFiles, commands = detectInit(ctx.MainWorktree)
		if len(copyFiles) == 0 && len(commands) == 0 && len(cfg.CloneDirs) == 0 && len(cfg.Env) == 0 {
			fmt.Println("Nothing to initialize — no [init] config and nothing detected.")
			fmt.Println()
			fmt.Println("Add an [init] section to .wt.toml to configure setup:")
			fmt.Println()
			fmt.Println("  [init]")
			fmt.Println("  copy_files = [\".env\"]")
			fmt.Println("  commands = [\"pnpm install\"]")
			return nil
		}
	}

	fmt.Println("Initializing worktree…")
	fmt.Println()

	var steps []initStep

	// Step 1: Copy files/directories from main worktree
	for _, file := range copyFiles {
		src := filepath.Join(ctx.MainWorktree, file)
		dst := filepath.Join(dir, file)

		if !fileExists(src) {
			steps = append(steps, initStep{"copy " + file, "skip", "not found in main worktree"})
			continue
		}
		// Lstat: a dangling symlink is there too, and a copy would write through it.
		if _, err := os.Lstat(dst); err == nil {
			steps = append(steps, initStep{"copy " + file, "skip", "already exists"})
			continue
		}

		// copyFile keeps the file mode, so a 0600 .env stays private.
		err := os.MkdirAll(filepath.Dir(dst), 0755)
		switch {
		case err != nil:
		case isDir(src):
			err = copyDirRecursive(src, dst)
		default:
			err = copyFile(src, dst)
		}
		if err != nil {
			steps = append(steps, initStep{"copy " + file, "fail", err.Error()})
		} else {
			steps = append(steps, initStep{"copy " + file, "ok", ""})
		}
	}

	// Step 2: Clone heavy dirs so install only has to fix the diff
	for _, d := range cfg.CloneDirs {
		src := filepath.Join(ctx.MainWorktree, d)
		dst := filepath.Join(dir, d)
		switch {
		case !isDir(src):
			steps = append(steps, initStep{"clone " + d, "skip", "not found in main worktree"})
		case fileExists(dst):
			steps = append(steps, initStep{"clone " + d, "skip", "already exists"})
		default:
			err := os.MkdirAll(filepath.Dir(dst), 0755)
			if err == nil {
				err = cloneTree(src, dst)
			}
			if err != nil {
				steps = append(steps, initStep{"clone " + d, "skip", "no copy-on-write clone: " + err.Error()})
			} else {
				steps = append(steps, initStep{"clone " + d, "ok", ""})
			}
		}
	}

	vars := worktreeVars(ctx, dir)

	// Step 3: Write [init] env into the env file (after copy_files may have created it)
	if len(cfg.Env) > 0 {
		envFile := ctx.Config.EffectiveEnvFile()
		vals := make(map[string]string, len(cfg.Env))
		for k, tmpl := range cfg.Env {
			vals[k] = expandVars(tmpl, vars)
		}
		if err := upsertEnv(filepath.Join(dir, envFile), vals); err != nil {
			steps = append(steps, initStep{"write " + envFile, "fail", err.Error()})
		} else {
			steps = append(steps, initStep{"write " + envFile, "ok", ""})
		}
	}

	// Step 4: Run commands
	env := worktreeEnv(vars)
	for _, command := range commands {
		fmt.Printf("  %s %s\n", ui.Dim("$"), command)
		if err := runShellString(dir, command, env...); err != nil {
			steps = append(steps, initStep{"run " + command, "fail", err.Error()})
		} else {
			steps = append(steps, initStep{"run " + command, "ok", ""})
		}
		fmt.Println()
	}

	// Print summary
	hasFailures := false
	for _, s := range steps {
		switch s.status {
		case "ok":
			fmt.Printf("  %s  %s\n", ui.Green(ui.Pass), s.label)
		case "skip":
			fmt.Printf("  %s  %s %s\n", ui.Dim(ui.Dash), s.label, ui.Dim("("+s.detail+")"))
		case "fail":
			fmt.Printf("  %s  %s %s\n", ui.Red(ui.Fail), s.label, ui.Dim("("+s.detail+")"))
			hasFailures = true
		}
	}

	fmt.Println()
	if hasFailures {
		ui.Warn("Worktree initialized with errors")
	} else {
		ui.Success("Worktree initialized")
	}

	if !configured && len(cfg.CloneDirs) == 0 && len(cfg.Env) == 0 {
		fmt.Println()
		fmt.Println(ui.Dim("Tip: add [init] to .wt.toml to customize this behavior"))
	}
	printToolHint(dir)

	if hasFailures {
		return errSilent // exit 1, so `wt new -i --run` never starts in a half-built worktree
	}
	return nil
}

// detectInit auto-detects initialization steps from the main worktree.
// Returns env files to copy and install commands to run.
func detectInit(mainWorktree string) (copyFiles []string, commands []string) {
	// Detect .env files
	envFiles := []string{".env", ".env.local", ".env.development", ".env.test"}
	for _, f := range envFiles {
		if fileExists(filepath.Join(mainWorktree, f)) {
			copyFiles = append(copyFiles, f)
		}
	}

	// Detect AI config files/directories
	aiConfigs := []string{".claude", ".cursorrules", ".cursor/rules"}
	for _, f := range aiConfigs {
		if fileExists(filepath.Join(mainWorktree, f)) {
			copyFiles = append(copyFiles, f)
		}
	}

	// Detect package manager from lockfile
	var execRunner string
	for _, lf := range knownLockfiles {
		if fileExists(filepath.Join(mainWorktree, lf.file)) {
			commands = append(commands, lf.command)
			execRunner = lf.exec
			break
		}
	}

	// Detect Prisma schema anywhere in the repo (requires a JS package manager)
	if execRunner != "" {
		if schemaPath := findPrismaSchema(mainWorktree); schemaPath != "" {
			commands = append(commands, execRunner+" prisma generate --schema "+ui.ShellQuote(schemaPath))
		}
	}

	return
}

// runShellString runs command with sh -c in dir, adding env to wt's own environment.
func runShellString(dir, command string, env ...string) error {
	cmd := shellCommand(dir, command, env)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

// runShellQuiet is runShellString with the command's output dropped.
func runShellQuiet(dir, command string, env ...string) error {
	return shellCommand(dir, command, env).Run()
}

func shellCommand(dir, command string, env []string) *exec.Cmd {
	cmd := exec.Command("sh", "-c", command)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
	return cmd
}

// upsertEnv sets each key in the env file at path: it replaces the key's line
// if there is one and appends one if not. Other lines stay as they are.
func upsertEnv(path string, vals map[string]string) error {
	data, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	var lines []string
	if len(data) > 0 {
		lines = strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	}
	for _, k := range slices.Sorted(maps.Keys(vals)) {
		line := k + "=" + vals[k]
		i := slices.IndexFunc(lines, func(l string) bool { return envKey(l) == k })
		if i < 0 {
			lines = append(lines, line)
			continue
		}
		if strings.HasPrefix(strings.TrimSpace(lines[i]), "export ") {
			line = "export " + line
		}
		lines[i] = line
	}
	return os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0644)
}

// envKey returns the key a dotenv line sets, or "" for comments and blanks.
func envKey(line string) string {
	line = strings.TrimPrefix(strings.TrimSpace(line), "export ")
	k, _, ok := strings.Cut(line, "=")
	if !ok || strings.HasPrefix(k, "#") {
		return ""
	}
	return strings.TrimSpace(k)
}

// copyDirRecursive copies a directory tree from src to dst, preserving
// permissions. Symlinks inside it are copied as symlinks; nested checkouts
// are left out.
func copyDirRecursive(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)

		if d.IsDir() {
			// A nested checkout (.claude/worktrees/<agent>) is not config, and
			// its .git file would make the copy a second working dir of it.
			if _, err := os.Lstat(filepath.Join(path, ".git")); err == nil && path != src {
				return fs.SkipDir
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			return os.MkdirAll(target, info.Mode())
		}

		if d.Type()&fs.ModeSymlink != 0 {
			link, err := os.Readlink(path)
			if err != nil {
				return err
			}
			return os.Symlink(link, target)
		}

		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, info.Mode())
	})
}

// findPrismaSchema walks the tree looking for a .prisma file, skipping
// node_modules and other heavy dirs. Returns the repo-relative path to
// the first schema found, or "" if none exists.
func findPrismaSchema(root string) string {
	skipDirs := map[string]bool{
		"node_modules": true,
		".git":         true,
		"dist":         true,
		".next":        true,
		".turbo":       true,
	}
	var result string
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil // skip unreadable paths
		}
		if result != "" {
			return fs.SkipAll
		}
		if d.IsDir() && skipDirs[d.Name()] {
			return fs.SkipDir
		}
		if !d.IsDir() && filepath.Ext(d.Name()) == ".prisma" {
			rel, err := filepath.Rel(root, path)
			if err != nil {
				return nil
			}
			result = rel
			return fs.SkipAll
		}
		return nil
	})
	return result
}

func copyFile(src, dst string) error {
	info, err := os.Stat(src)
	if err != nil {
		return err
	}
	if info.IsDir() {
		return fmt.Errorf("cannot copy directory: %s", src)
	}

	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close() //nolint:errcheck // best-effort close on read-only file

	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, info.Mode())
	if err != nil {
		return err
	}
	if _, err = io.Copy(out, in); err != nil {
		_ = out.Close()
		_ = os.Remove(dst)
		return err
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

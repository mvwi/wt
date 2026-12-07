package cmd

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/mvwi/wt/internal/git"
	"github.com/mvwi/wt/internal/ui"
	"github.com/spf13/cobra"
)

var moveCmd = &cobra.Command{
	Use:     "move <name>",
	Aliases: []string{"mv", "teleport", "tp"},
	GroupID: groupManage,
	Short:   "Move uncommitted changes to another worktree",
	Long: `Move all uncommitted changes (modified, new, deleted files) to another worktree.

If the target worktree doesn't exist, offers to create a new one from the base branch.
Asks before overwriting files the destination has its own changes to
(--yes does not skip this; --force does).

The changes travel in a git stash, so they merge into the target's version of
each file. Where the target's commits clash with them, the files get conflict
markers to resolve there and the stash is kept as a backup.`,
	Example: `  wt move sidebar         Move changes to existing "sidebar" worktree
  wt move new-feature     Move changes (creates worktree if needed)
  wt move sidebar --yes   Skip prompts that lose no work
  wt move sidebar --force Also overwrite the destination's own changes`,
	Args:              cobra.ExactArgs(1),
	ValidArgsFunction: completeWorktreeNames,
	RunE:              runMove,
}

var moveForceFlag bool

func init() {
	moveCmd.Flags().BoolVarP(&moveForceFlag, "force", "f", false, "overwrite the destination's own changes")
	rootCmd.AddCommand(moveCmd)
}

func runMove(cmd *cobra.Command, args []string) error {
	ctx, err := newContext()
	if err != nil {
		return err
	}

	targetName := args[0]

	sourceRoot, err := git.TopLevel()
	if err != nil {
		return err
	}

	changes, err := git.StatusPorcelain()
	if err != nil {
		return err
	}
	if len(changes) == 0 {
		return fmt.Errorf("no changes to move\n   Nothing modified, staged, or untracked in current worktree")
	}
	if err := checkMovable(sourceRoot, changes, "this worktree"); err != nil {
		return err
	}

	targetPath, createdNew, err := resolveOrCreateTarget(ctx, targetName)
	if err != nil {
		return err
	}
	if sourceRoot == targetPath {
		return fmt.Errorf("can't move changes to the same worktree\n   Specify a different worktree: wt move <name>")
	}
	targetShort := ctx.shortName(targetPath)

	destChanges, err := git.StatusPorcelainIn(targetPath)
	if err != nil {
		return fmt.Errorf("failed to check destination for conflicts: %w", err)
	}
	if err := checkMovable(targetPath, destChanges, targetShort); err != nil {
		return err
	}

	// Safety: the destination's own uncommitted work in the same files.
	if clashes := moveClashes(targetPath, changes, destChanges); len(clashes) > 0 {
		ui.Warn("Destination has its own changes to %d file(s):", len(clashes))
		for _, f := range clashes {
			fmt.Printf("   • %s\n", f)
		}
		fmt.Println()
		if ok, err := ui.ConfirmDiscard("Overwrite?", moveForceFlag); !ok {
			return cancelled(err)
		}
		fmt.Println()
		discardIn(targetPath, clashes)
	}

	fmt.Printf("Moving %d change(s) → %s\n", len(changes), targetShort)

	// Carry the changes in a stash: every worktree of a repo sees it, and git
	// merges it into the target's version of each file.
	before := stashTip(sourceRoot)
	if _, err := git.RunIn(sourceRoot, "stash", "push", "-u", "-m", "wt move to "+targetShort); err != nil {
		return fmt.Errorf("failed to stash changes: %w", err)
	}
	nothing := fmt.Errorf("git stashed nothing, so there is nothing to move\n   Nested repositories can't be moved this way")
	stash := stashTip(sourceRoot)
	if stash == "" || stash == before {
		return nothing
	}
	// What stash would not take (a nested repository) stays where it was.
	left, _ := git.StatusPorcelainIn(sourceRoot)
	if len(left) >= len(changes) {
		// The stash looks empty. Apply it back before dropping, in case it isn't.
		if _, err := git.RunIn(sourceRoot, "stash", "apply", stash); err == nil {
			dropStash(sourceRoot, stash)
		}
		return nothing
	}

	if _, applyErr := git.RunIn(targetPath, "stash", "apply", stash); applyErr != nil {
		after, _ := git.StatusPorcelainIn(targetPath)
		var conflicts []string
		for _, c := range after {
			if c.IsUnmerged() {
				conflicts = append(conflicts, c.Path)
			}
		}
		if len(conflicts) == 0 {
			// Nothing merged: put the changes back where they came from.
			if _, err := git.RunIn(sourceRoot, "stash", "apply", stash); err != nil {
				return fmt.Errorf("could not move changes to %s: %w\n   Your changes are in the stash: git stash pop", targetShort, applyErr)
			}
			dropStash(sourceRoot, stash)
			return fmt.Errorf("could not move changes to %s: %w\n   Your changes are back in this worktree", targetShort, applyErr)
		}
		ui.Warn("%s has other commits to %d of these file(s):", targetShort, len(conflicts))
		for _, f := range conflicts {
			fmt.Printf("   • %s\n", f)
		}
		return fmt.Errorf("moved to %s with conflicts to resolve there\n   A copy of your changes is in the stash; run 'git stash drop' when done", targetShort)
	}
	dropStash(sourceRoot, stash)

	fmt.Println()
	ui.Success("Moved %d change(s) to %s", len(changes)-len(left), targetShort)
	if len(left) > 0 {
		ui.Warn("Left in this worktree (git can't stash these):")
		for _, c := range left {
			fmt.Printf("   • %s\n", c.Path)
		}
	}

	fmt.Println()
	fmt.Println("To continue working there:")
	fmt.Printf("  %s\n", ui.Cyan("wt switch "+targetName))
	if createdNew {
		fmt.Println("  wt init    # run init commands from .wt.toml")
	}
	return nil
}

// checkMovable refuses a worktree that is mid-rebase, mid-merge or holds
// unresolved conflicts: stashing or applying there would wreck that work.
func checkMovable(dir string, changes []git.FileChange, label string) error {
	busy, _ := git.RebaseStateIn(dir)
	for _, ref := range []string{"MERGE_HEAD", "CHERRY_PICK_HEAD", "REVERT_HEAD"} {
		busy = busy || git.RunSilentIn(dir, "rev-parse", "--verify", "--quiet", ref) == nil
	}
	if busy {
		return fmt.Errorf("%s is in the middle of a rebase, merge, cherry-pick or revert\n   Finish or abort it first", label)
	}
	if slices.ContainsFunc(changes, git.FileChange.IsUnmerged) {
		return fmt.Errorf("%s has unresolved conflicts\n   Resolve them first", label)
	}
	return nil
}

// moveClashes lists the paths the move would write that the target has its
// own uncommitted changes to, plus new files the target already has on disk:
// git won't restore an untracked file over an existing one, and it stops
// with the move half done.
func moveClashes(targetPath string, changes, destChanges []git.FileChange) []string {
	dirty := map[string]bool{}
	for _, dc := range destChanges {
		dirty[dc.Path] = true
		dirty[dc.OldPath] = true
	}
	var clashes []string
	for _, c := range changes {
		for _, p := range []string{c.Path, c.OldPath} {
			if p == "" {
				continue
			}
			_, statErr := os.Lstat(filepath.Join(targetPath, p))
			if dirty[p] || (c.Status == "??" && statErr == nil) {
				clashes = append(clashes, p)
			}
		}
	}
	slices.Sort(clashes)
	return slices.Compact(clashes)
}

// discardIn throws away the target's own version of each path: staged and
// unstaged edits, and then the file itself where the move brings a new one.
// Best-effort: what it can't clear makes the stash apply fail, which is reported.
func discardIn(dir string, paths []string) {
	for _, p := range paths {
		_ = git.RunSilentIn(dir, "--literal-pathspecs", "reset", "-q", "HEAD", "--", p)
		_ = git.RunSilentIn(dir, "--literal-pathspecs", "checkout", "-q", "--", p)
		_ = git.RunSilentIn(dir, "--literal-pathspecs", "clean", "-fq", "--", p)
	}
}

// stashTip is the commit of the newest stash, "" if there is none.
func stashTip(dir string) string {
	out, err := git.RunIn(dir, "rev-parse", "--verify", "--quiet", "refs/stash")
	if err != nil {
		return ""
	}
	return out
}

// dropStash drops the newest stash if it is still the one this move made.
func dropStash(dir, stash string) {
	if stashTip(dir) == stash {
		_ = git.RunSilentIn(dir, "stash", "drop", "-q")
	}
}

func resolveOrCreateTarget(ctx *cmdContext, name string) (string, bool, error) {
	worktrees, err := git.ListWorktrees()
	if err != nil {
		return "", false, err
	}

	// Try to resolve existing worktree
	target, fuzzy, resolveErr := resolveWorktree(ctx, worktrees, name)
	if resolveErr != nil {
		return "", false, resolveErr
	}
	if target != "" {
		if fuzzy {
			if !ui.Confirm(fmt.Sprintf("Move changes into %s?", ctx.shortName(target)), false) {
				fmt.Println("Cancelled")
				return "", false, errSilent
			}
		}
		return target, false, nil
	}

	// Not found — offer to create
	branch := ctx.branchName(name)
	wtPath := ctx.worktreePath(name)

	fmt.Printf("No worktree '%s' found.\n", name)
	fmt.Printf("  Branch: %s\n", branch)
	fmt.Printf("  Path:   %s\n", wtPath)
	if !ui.Confirm("Create new worktree?", false) {
		fmt.Println("Cancelled")
		return "", false, errSilent
	}
	fmt.Println()

	if isDir(wtPath) {
		return "", false, fmt.Errorf("directory already exists: %s", wtPath)
	}
	if git.BranchExists(branch) {
		return "", false, fmt.Errorf("branch already exists: %s\n   Use 'wt new --from %s' first, then 'wt move' to it", branch, branch)
	}

	if err := ctx.fetchBase(false); err != nil {
		ui.Warn("Fetch failed: %v", err)
	}

	if err := git.AddWorktree(wtPath, branch, ctx.baseRef()); err != nil {
		return "", false, fmt.Errorf("failed to create worktree: %w", err)
	}

	ui.Success("Created worktree")
	fmt.Printf("  Path: %s\n", wtPath)
	fmt.Printf("  Branch: %s (from %s)\n", branch, ctx.Config.BaseBranch)
	fmt.Println()

	return wtPath, true, nil
}

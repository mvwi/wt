package cmd

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/mvwi/wt/internal/git"
	"github.com/mvwi/wt/internal/ui"
	"github.com/spf13/cobra"
)

var rebaseCmd = &cobra.Command{
	Use:     "rebase",
	GroupID: groupSync,
	Short:   "Rebase current branch onto base branch (local only)",
	Long: `Rebase the current branch onto the configured base branch.

For feature branches: stash → fetch → rebase → restore stash.
For base/main branches: fast-forward merge only.

Use --all to rebase all worktrees at once.`,
	Example: `  wt rebase              Rebase current branch onto base branch
  wt rebase --all        Rebase all worktrees at once
  wt rebase --continue   Resume after resolving conflicts
  wt rebase --abort      Abort rebase and restore state`,
	RunE: runRebase,
}

var (
	rebaseContinueFlag bool
	rebaseAbortFlag    bool
	rebaseAllFlag      bool
)

func init() {
	rebaseCmd.Flags().BoolVar(&rebaseContinueFlag, "continue", false, "resume after resolving conflicts")
	rebaseCmd.Flags().BoolVar(&rebaseAbortFlag, "abort", false, "abort rebase and restore state")
	rebaseCmd.Flags().BoolVarP(&rebaseAllFlag, "all", "a", false, "rebase all worktrees")
	rootCmd.AddCommand(rebaseCmd)
}

const stateFileName = "wt-rebase-state"

type rebaseOpts struct {
	continueRebase bool
	abort          bool
	all            bool
}

// errRebaseDeclined is returned by runRebaseWith when the user said no at a
// prompt, so nothing was rebased. `wt rebase` exits 0 on it; a caller that
// goes on to act on the rebased branch (submit) must stop.
var errRebaseDeclined = errors.New("rebase cancelled")

func runRebase(cmd *cobra.Command, args []string) error {
	err := runRebaseWith(rebaseOpts{
		continueRebase: rebaseContinueFlag,
		abort:          rebaseAbortFlag,
		all:            rebaseAllFlag,
	})
	if errors.Is(err, errRebaseDeclined) {
		return nil // "Cancelled" is already printed
	}
	return err
}

func runRebaseWith(opts rebaseOpts) error {
	ctx, err := newContext()
	if err != nil {
		return err
	}

	if opts.all && (opts.continueRebase || opts.abort) {
		return fmt.Errorf("--all cannot be combined with --continue or --abort")
	}

	if opts.all {
		return rebaseAll(ctx)
	}

	branch, err := git.CurrentBranch()
	if err != nil {
		return fmt.Errorf("not in a git repository or detached HEAD\n   Run this from inside a worktree")
	}

	if opts.continueRebase {
		return rebaseContinue(ctx)
	}
	if opts.abort {
		return rebaseAbort()
	}

	if inProgress, _ := git.IsRebaseInProgress(); inProgress {
		return fmt.Errorf("rebase already in progress\n   Resolve conflicts and run: wt rebase --continue\n   Or abort with: wt rebase --abort")
	}
	// CurrentBranch reports a detached HEAD as "HEAD". Rebasing one moves
	// HEAD off commits that no branch holds.
	if branch == "HEAD" {
		return fmt.Errorf("HEAD is detached, so there is no branch to rebase\n   Check out a branch first: git switch <branch>")
	}
	// The stash and the rebase both drop a merge, cherry-pick or revert
	// that is resolved but not yet committed.
	if err := checkMovable("", nil, "this worktree"); err != nil {
		return err
	}

	// Base branch: fast-forward
	if ctx.isBaseBranch(branch) {
		return rebaseBaseBranch(ctx, branch)
	}

	return rebaseFeatureBranch(ctx, branch)
}

func rebaseFeatureBranch(ctx *cmdContext, branch string) error {
	preRef, _ := git.RevParseHead()

	fmt.Printf("Syncing branch: %s\n\n", branch)

	// Stash uncommitted changes
	stash := ""
	if git.HasChanges() {
		fmt.Println("Stashing uncommitted changes…")
		var err error
		if stash, err = git.StashPush("wt rebase: auto-stash"); err != nil {
			return fmt.Errorf("failed to stash changes: %w", err)
		}
	}

	// Save state for --continue (format: "stash_commit:pre_ref", "no" for no stash)
	stashState := "no"
	if stash != "" {
		stashState = stash
	}
	_ = git.SaveStateFile(stateFileName, stashState+":"+preRef)

	// Fetch base branch
	if err := ctx.fetchBase(true); err != nil {
		_ = restoreStash(stash)
		git.RemoveStateFile(stateFileName)
		return fmt.Errorf("failed to fetch from remote: %w", err)
	}

	// Check if up to date
	ab, err := git.GetAheadBehind(ctx.baseRef())
	if err != nil {
		git.RemoveStateFile(stateFileName)
		_ = restoreStash(stash)
		return fmt.Errorf("cannot compare with %s: %w", ctx.baseRef(), err)
	}
	if ab.Behind == 0 {
		git.RemoveStateFile(stateFileName)
		if err := restoreStash(stash); err != nil {
			return err
		}
		ui.Success("Already up to date with %s", ctx.Config.BaseBranch)
		return nil
	}

	// Conflict preview
	conflicts, conflictErr := git.PotentialConflicts(ctx.baseRef())
	if conflictErr == nil && len(conflicts) > 0 {
		fmt.Println()
		ui.Warn("These files were modified on both branches:")
		for _, f := range conflicts {
			fmt.Printf("    %s\n", f)
		}
		fmt.Println()
		if !ui.Confirm("Conflicts are possible. Continue?", true) {
			git.RemoveStateFile(stateFileName)
			if err := restoreStash(stash); err != nil {
				return err
			}
			fmt.Println("Cancelled")
			return errRebaseDeclined
		}
		fmt.Println()
	}

	// Rebase
	fmt.Printf("Rebasing onto %s (%d commit(s) behind)...\n\n", ctx.baseRef(), ab.Behind)

	if err := git.Rebase(ctx.baseRef()); err != nil {
		// Git refused to start (a hook, a bad ref): nothing is paused, so
		// there is nothing for --continue or --abort to pick up.
		if busy, _ := git.IsRebaseInProgress(); !busy {
			git.RemoveStateFile(stateFileName)
			_ = restoreStash(stash)
			return fmt.Errorf("rebase onto %s failed", ctx.baseRef())
		}
		fmt.Println()
		ui.Warn("Rebase paused due to conflicts")
		fmt.Println()
		if stash != "" {
			fmt.Println("Your uncommitted changes are stashed and will be restored")
			fmt.Println("after --continue or --abort.")
			fmt.Println()
		}
		fmt.Println("To resolve:")
		fmt.Println("  1. Fix the conflicts in the listed files")
		fmt.Println("  2. Stage the fixes: git add <files>")
		fmt.Printf("  3. Continue sync: %s\n", ui.Cyan("wt rebase --continue"))
		fmt.Println()
		fmt.Printf("Or abort: %s\n", ui.Yellow("wt rebase --abort"))
		ui.PrintCTA("wt rebase --continue", "wt rebase --abort")
		return errSilent // exit 1 so scripts don't read a paused rebase as success
	}

	git.RemoveStateFile(stateFileName)
	if err := restoreStash(stash); err != nil {
		return err
	}
	autoInstallIfNeeded(ctx, preRef)
	fmt.Println()
	ui.Success("Synced with %s", ctx.Config.BaseBranch)
	return nil
}

func rebaseBaseBranch(ctx *cmdContext, branch string) error {
	preRef, _ := git.RevParseHead()

	fmt.Printf("Syncing %s (fast-forward only)...\n\n", branch)

	stash := ""
	if git.HasChanges() {
		short, _ := git.StatusShort()
		ui.Warn("You have uncommitted changes:")
		fmt.Println(short)
		fmt.Println()
		if !ui.Confirm("Stash changes and continue?", true) {
			fmt.Println("Cancelled")
			return errRebaseDeclined
		}
		fmt.Println()
		fmt.Println("Stashing changes…")
		var err error
		if stash, err = git.StashPush("wt rebase: auto-stash on " + branch); err != nil {
			return fmt.Errorf("failed to stash: %w", err)
		}
		fmt.Println()
	}

	// Fetch
	spin := ui.NewSpinner(fmt.Sprintf("Fetching %s/%s", ctx.Config.Remote, branch))
	if err := git.Fetch(ctx.Config.Remote, branch); err != nil {
		spin.Stop()
		_ = restoreStash(stash)
		return fmt.Errorf("failed to fetch from remote: %w", err)
	}

	spin.Stop()

	remoteRef := ctx.Config.Remote + "/" + branch
	ab, _ := git.GetAheadBehind(remoteRef)
	if ab.Behind == 0 {
		if err := restoreStash(stash); err != nil {
			return err
		}
		if ctx.Config.IsLocalBase() && ab.Ahead > 0 {
			ui.Success("Nothing to pull; %s has %d unpushed commit(s)", branch, ab.Ahead)
			return nil
		}
		ui.Success("Already up to date")
		return nil
	}

	fmt.Printf("Fast-forwarding (%d commit(s) behind)...\n", ab.Behind)
	if _, err := git.MergeFF(remoteRef); err != nil {
		_ = restoreStash(stash)
		return fmt.Errorf("cannot fast-forward %s: %w", branch, err)
	}

	if err := restoreStash(stash); err != nil {
		return err
	}
	autoInstallIfNeeded(ctx, preRef)
	fmt.Println()
	ui.Success("%s synced!", branch)
	return nil
}

func rebaseContinue(ctx *cmdContext) error {
	// No state file means a rebase started with plain git: nothing stashed.
	stash, preRef := parseRebaseState()

	inProgress, _ := git.IsRebaseInProgress()
	if !inProgress {
		// The rebase ended outside wt (e.g. plain `git rebase --continue`),
		// and the tree may have moved on since: leave the stash alone.
		git.RemoveStateFile(stateFileName)
		if stash == legacyStash {
			ui.Warn("wt stashed your changes before that rebase. Check `git stash list` for \"wt rebase: auto-stash\".")
		} else if stash != "" {
			ui.Warn("wt stashed your changes before that rebase. If they are not back yet: git stash apply %.7s", stash)
		}
		return fmt.Errorf("no rebase in progress\n   Start one with: wt rebase")
	}

	fmt.Println("Continuing rebase…")
	if err := git.RebaseContinue(); err != nil {
		fmt.Println()
		ui.Warn("Still have conflicts. Resolve them and run:")
		fmt.Printf("  %s\n", ui.Cyan("wt rebase --continue"))
		return errSilent
	}
	git.RemoveStateFile(stateFileName)
	if err := restoreStash(stash); err != nil {
		return err
	}

	if preRef != "" {
		autoInstallIfNeeded(ctx, preRef)
	}

	fmt.Println()
	ui.Success("Synced with base branch")
	return nil
}

func rebaseAbort() error {
	inProgress, _ := git.IsRebaseInProgress()
	hasState := git.StateFileExists(stateFileName)

	if !inProgress && !hasState {
		return fmt.Errorf("no rebase in progress\n   Start one with: wt rebase")
	}

	if inProgress {
		if err := git.RebaseAbort(); err != nil {
			return fmt.Errorf("failed to abort rebase: %w", err)
		}
	}

	if hasState {
		stash, _ := parseRebaseState()
		git.RemoveStateFile(stateFileName)
		if err := restoreStash(stash); err != nil {
			return err
		}
	}

	ui.Success("Rebase aborted")
	return nil
}

func rebaseAll(ctx *cmdContext) error {
	worktrees, err := git.ListWorktrees()
	if err != nil {
		return err
	}

	fmt.Println("Rebasing all worktrees onto", ctx.Config.BaseBranch+"…")
	fmt.Println()

	if err := ctx.fetchBase(true); err != nil {
		ui.Warn("Fetch failed: %v", err)
	}
	if !ctx.Config.IsLocalBase() {
		fmt.Println() // after the fetch spinner
	}

	var rebased, skipped, uptodate, failed int
	var conflicted []string
	commits := func(n int) string {
		if n == 1 {
			return "1 commit"
		}
		return fmt.Sprintf("%d commits", n)
	}

	for _, wt := range worktrees {
		branch, _ := git.CurrentBranchIn(wt.Path)
		if ctx.isBaseBranch(branch) {
			short := ctx.shortName(wt.Path)
			fmt.Printf("  %-25s ", short)
			// Its own remote branch: with base_branch = "staging", a worktree
			// on main must not be fast-forwarded to staging.
			remoteRef := ctx.Config.Remote + "/" + branch
			ab, err := git.GetAheadBehindIn(wt.Path, remoteRef)
			if err != nil || ab.Behind == 0 {
				fmt.Printf("%s\n", ui.Green("✓ up to date"))
				uptodate++
			} else {
				preRef, _ := git.RevParseHeadIn(wt.Path)
				if err := git.MergeFFIn(wt.Path, remoteRef); err != nil {
					fmt.Printf("%s\n", ui.Red("✗ fast-forward failed"))
					failed++
				} else {
					msg := fmt.Sprintf("✓ fast-forwarded (%s)", commits(ab.Behind))
					suffix := lockfileChangedSuffix(wt.Path, preRef)
					fmt.Printf("%s%s\n", ui.Green(msg), suffix)
					rebased++
				}
			}
			continue
		}

		short := ctx.shortName(wt.Path)
		fmt.Printf("  %-25s ", short)

		// Starting a rebase here would fail, and the abort below would then
		// throw away the rebase already under way.
		if inProgress, _ := git.RebaseStateIn(wt.Path); inProgress {
			fmt.Printf("%s\n", ui.Yellow("⚠ rebase in progress (skipped)"))
			skipped++
			continue
		}

		if branch == "HEAD" {
			fmt.Printf("%s\n", ui.Yellow("⚠ detached HEAD (skipped)"))
			skipped++
			continue
		}

		if git.HasChangesIn(wt.Path) {
			fmt.Printf("%s\n", ui.Yellow("⚠ has uncommitted changes (skipped)"))
			skipped++
			continue
		}

		ab, err := git.GetAheadBehindIn(wt.Path, ctx.baseRef())
		if err != nil || ab.Behind == 0 {
			fmt.Printf("%s\n", ui.Green("✓ up to date"))
			uptodate++
			continue
		}

		// Checked last so up-to-date worktrees don't pay for it.
		if checkMovable(wt.Path, nil, short) != nil {
			fmt.Printf("%s\n", ui.Yellow("⚠ merge, cherry-pick or revert in progress (skipped)"))
			skipped++
			continue
		}

		preRef, _ := git.RevParseHeadIn(wt.Path)
		if err := git.RebaseIn(wt.Path, ctx.baseRef()); err != nil {
			// Abort only a rebase that stopped part-way; git may have
			// refused to start one at all.
			if busy, _ := git.RebaseStateIn(wt.Path); busy {
				git.RebaseAbortIn(wt.Path)
				fmt.Printf("%s\n", ui.Red("✗ conflicts (aborted)"))
				conflicted = append(conflicted, short)
			} else {
				fmt.Printf("%s\n", ui.Red("✗ rebase failed"))
			}
			failed++
		} else {
			msg := fmt.Sprintf("✓ rebased (%s from %s)", commits(ab.Behind), ctx.Config.BaseBranch)
			suffix := lockfileChangedSuffix(wt.Path, preRef)
			fmt.Printf("%s%s\n", ui.Green(msg), suffix)
			rebased++
		}
	}

	fmt.Println()
	fmt.Println("Summary:")
	if rebased > 0 {
		fmt.Printf("  %s\n", ui.Green(fmt.Sprintf("✓ %d rebased", rebased)))
	}
	if uptodate > 0 {
		fmt.Printf("  ✓ %d already up to date\n", uptodate)
	}
	if skipped > 0 {
		fmt.Printf("  %s\n", ui.Yellow(fmt.Sprintf("⚠ %d skipped", skipped)))
	}
	if failed > 0 {
		fmt.Printf("  %s\n", ui.Red(fmt.Sprintf("✗ %d failed", failed)))
	}
	if len(conflicted) > 0 {
		fmt.Println()
		fmt.Println("Resolve conflicts one worktree at a time:")
		var ctas []string
		for _, name := range conflicted {
			cmd := "wt switch " + name + " && wt rebase"
			fmt.Printf("  %s\n", ui.Cyan(cmd))
			ctas = append(ctas, cmd)
		}
		ui.PrintCTA(ctas...)
	}
	if failed > 0 {
		return errSilent // scripts must see that not every worktree was rebased
	}
	return nil
}

// legacyStash stands in for the stash commit in a state file written by an
// older wt, which recorded only that it had stashed.
const legacyStash = "stashed"

// parseRebaseState reads the state file and returns the commit of the stash
// wt made ("" for none, legacyStash when an older wt wrote the file) and the
// pre-rebase HEAD. Format: "stash_commit:pre_ref", "no" for no stash.
func parseRebaseState() (stash, preRef string) {
	state, _ := git.ReadStateFile(stateFileName)
	stash, preRef, _ = strings.Cut(strings.TrimSpace(state), ":")
	if stash == "no" {
		stash = ""
	}
	return
}

// restoreStash puts back the stash wt made, by commit: the stash list is
// shared by every worktree, so the newest entry may be someone else's. When
// git can't put it back the stash stays, and the error (already printed)
// makes the command exit non-zero.
func restoreStash(stash string) error {
	switch {
	case stash == "":
		return nil
	case stash == legacyStash:
		ui.Warn("An older wt stashed your changes before this rebase. Find them in `git stash list` as \"wt rebase: auto-stash\".")
		return nil
	}
	fmt.Println("Restoring stashed changes…")
	err := git.StashRestore(stash)
	if errors.Is(err, git.ErrStashGone) {
		ui.Warn("The stash wt made (%.7s) is gone from the stash list: nothing to restore", stash)
		return nil
	}
	if err != nil {
		ui.Error("Failed to restore your stashed changes: %v\n   They are still in the stash. Restore them with: git stash apply %.7s", err, stash)
		return errSilent
	}
	return nil
}

// lockfileChangedSuffix checks if a lockfile changed in a worktree between
// preRef and HEAD. Returns a warning suffix string, or "" if unchanged.
func lockfileChangedSuffix(dir, preRef string) string {
	if preRef == "" {
		return ""
	}
	lockfile, _ := detectInstallCommand(dir)
	if lockfile == "" {
		return ""
	}
	changed, err := git.DiffNameOnlyIn(dir, preRef, "HEAD")
	if err != nil {
		return ""
	}
	if slices.Contains(changed, lockfile) {
		return ui.Yellow(" — lockfile changed, run wt init")
	}
	return ""
}

// autoInstallIfNeeded checks if a lockfile changed between preRef and HEAD,
// and if so, runs the detected install command. Warns on failure but never
// returns an error (the rebase already succeeded).
func autoInstallIfNeeded(ctx *cmdContext, preRef string) {
	if !ctx.Config.EffectiveAutoInstall() {
		return
	}

	// The worktree root: diff paths are relative to it, and cwd may be a subdirectory.
	root, err := git.TopLevel()
	if err != nil {
		return
	}

	lockfile, command := detectInstallCommand(root)
	if lockfile == "" {
		return
	}

	changed, err := git.DiffNameOnly(preRef, "HEAD")
	if err != nil {
		return
	}

	if !slices.Contains(changed, lockfile) {
		return
	}

	fmt.Println()
	fmt.Printf("Lockfile changed (%s) — running install...\n", lockfile)
	fmt.Printf("  %s %s\n", ui.Dim("$"), command)
	if err := runShellString(root, command); err != nil {
		fmt.Println()
		ui.Warn("Install failed — run manually: %s", command)
	}
}

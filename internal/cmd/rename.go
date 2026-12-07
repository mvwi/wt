package cmd

import (
	"fmt"
	"strings"

	"github.com/mvwi/wt/internal/git"
	"github.com/mvwi/wt/internal/github"
	"github.com/mvwi/wt/internal/ui"
	"github.com/spf13/cobra"
)

var renameCmd = &cobra.Command{
	Use:     "rename <name>",
	Aliases: []string{"rn"},
	GroupID: groupManage,
	Short:   "Rename worktree, branch, and remote",
	Long: `Rename the current worktree's directory, branch, and remote branch to match conventions.

Renames:
  - Local branch: <old> → <prefix>/<name>
  - Worktree directory: wt-<repo>/<old> → wt-<repo>/<name>
  - Remote branch: origin/<old> → origin/<prefix>/<name> (recreates open PRs)`,
	Example: `  wt rename sidebar-v2    Rename branch, directory, and remote
  wt rename fix --local   Rename locally only (skip remote)
  wt rename fix --yes     Rename without confirmation prompt`,
	Args: cobra.ExactArgs(1),
	RunE: runRename,
}

var renameLocalOnly bool

func init() {
	renameCmd.Flags().BoolVar(&renameLocalOnly, "local", false, "only rename locally (skip remote)")
	rootCmd.AddCommand(renameCmd)
}

func runRename(cmd *cobra.Command, args []string) error {
	ctx, err := newContext()
	if err != nil {
		return err
	}

	// The worktree root: cwd may be a subdirectory of it.
	root, err := git.TopLevel()
	if err != nil {
		return err
	}
	// Git detaches HEAD for the length of a rebase, so there is no branch to rename.
	if rebasing, _ := git.RebaseStateIn(root); rebasing {
		return fmt.Errorf("this worktree is in the middle of a rebase\n   Finish or abort it first")
	}
	currentBranch, err := git.CurrentBranch()
	if err != nil {
		return fmt.Errorf("not in a git repository or detached HEAD\n   Run this from inside a worktree")
	}

	// Safety: must be in a worktree, not main repo
	if root == ctx.MainWorktree {
		return fmt.Errorf("cannot rename the main repository\n   Switch to a worktree first: wt switch <name>")
	}
	if ctx.isBaseBranch(currentBranch) {
		return fmt.Errorf("cannot rename the base branch (%s)\n   Switch to a feature worktree first", currentBranch)
	}

	newName := args[0]

	// Strip prefix if user accidentally includes it
	var prefix string
	if ctx.Config.BranchPrefix != nil {
		prefix = *ctx.Config.BranchPrefix
	} else {
		prefix = ctx.Username
	}
	if prefix != "" {
		newName = strings.TrimPrefix(newName, prefix+"/")
	}

	newBranch := ctx.branchName(newName)
	newPath := ctx.worktreePath(newName)
	if !git.IsValidBranchName(newBranch) {
		return fmt.Errorf("invalid name %q: %q is not a valid git branch name", newName, newBranch)
	}

	// Already correct?
	if currentBranch == newBranch && root == newPath {
		ui.Success("Already named correctly")
		return nil
	}

	// Check collisions
	if currentBranch != newBranch && git.BranchExists(newBranch) {
		return fmt.Errorf("branch already exists: %s", newBranch)
	}
	if root != newPath && isDir(newPath) {
		return fmt.Errorf("directory already exists: %s", newPath)
	}

	// Check remote and PR
	remote := ctx.Config.Remote
	oldRemoteRef := remote + "/" + currentBranch
	hasRemote := !renameLocalOnly && git.RemoteBranchExists(oldRemoteRef)
	// With the branch name unchanged the remote branch is already right.
	renameRemote := hasRemote && currentBranch != newBranch
	var prDetails *github.PRDetails
	var prErr error

	if renameRemote {
		// The old remote branch gets deleted, so look at what it holds now,
		// not at what the last fetch saw.
		// Run, not Fetch: its error carries git's reason (offline, branch gone).
		if _, err := git.Run("fetch", remote, currentBranch); err != nil {
			return fmt.Errorf("could not fetch %s: %w\n   Use --local to rename only the local branch and directory", oldRemoteRef, err)
		}
		if ab, err := git.GetAheadBehind(oldRemoteRef); err != nil || ab.Behind > 0 {
			return fmt.Errorf("%s has commits this branch does not\n   Pull them first: renaming deletes %s", oldRemoteRef, oldRemoteRef)
		}
		if git.RemoteBranchExists(remote + "/" + newBranch) {
			return fmt.Errorf("remote branch already exists: %s/%s", remote, newBranch)
		}
		prDetails, prErr = github.GetPRDetails(currentBranch)
		if prErr != nil {
			ui.Warn("Could not fetch PR details: %v", prErr)
		}
	}

	// Preview
	fmt.Println("Rename plan:")
	if currentBranch != newBranch {
		fmt.Printf("  Branch:    %s → %s\n", currentBranch, newBranch)
	} else {
		fmt.Printf("  Branch:    %s\n", ui.Dim(currentBranch+" (no change)"))
	}

	currentShort := ctx.shortName(root)
	if root != newPath {
		fmt.Printf("  Directory: %s → %s\n", currentShort, newName)
	} else {
		fmt.Printf("  Directory: %s\n", ui.Dim(currentShort+" (no change)"))
	}

	switch {
	case renameLocalOnly:
		fmt.Printf("  Remote:    %s\n", ui.Dim("(skipped, --local)"))
	case renameRemote:
		fmt.Printf("  Remote:    %s → %s/%s\n", oldRemoteRef, remote, newBranch)
		switch {
		case prErr != nil:
			fmt.Printf("             └─ %s stays: it may have an open PR\n", oldRemoteRef)
		case prDetails != nil:
			fmt.Printf("             └─ PR #%d will be recreated\n", prDetails.Number)
		}
	case hasRemote:
		fmt.Printf("  Remote:    %s\n", ui.Dim(oldRemoteRef+" (no change)"))
	default:
		fmt.Printf("  Remote:    %s\n", ui.Dim("(no remote branch)"))
	}

	fmt.Println()
	if !ui.Confirm("Proceed?", false) {
		fmt.Println("Cancelled")
		return nil
	}
	fmt.Println()

	// Step 1: Rename local branch
	if currentBranch != newBranch {
		fmt.Println("Renaming branch…")
		if err := git.RenameBranch(currentBranch, newBranch); err != nil {
			return fmt.Errorf("failed to rename branch: %w", err)
		}
	}

	// Step 2: Move worktree directory
	if root != newPath {
		fmt.Println("Moving worktree…")
		if err := git.MoveWorktree(root, newPath); err != nil {
			// Rollback branch rename
			if currentBranch != newBranch {
				fmt.Println("   Rolling back branch rename…")
				if rbErr := git.RenameBranch(newBranch, currentBranch); rbErr != nil {
					return fmt.Errorf("failed to move worktree: %w (rollback also failed: %v)", err, rbErr)
				}
			}
			return fmt.Errorf("failed to move worktree: %w", err)
		}
		ui.PrintCdHint(newPath)
	}

	// Step 3: Update remote branch. From here the local rename stands; a
	// failure says what is left to do and exits non-zero.
	if renameRemote {
		deleteOld := fmt.Sprintf("git push %s --delete %s", remote, currentBranch)
		fmt.Println("Pushing new branch…")
		if err := git.PushSetUpstream(remote); err != nil {
			return fmt.Errorf("renamed locally, but could not push %s: the remote branch is still %s\n   To finish: git push -u %s HEAD && %s", newBranch, oldRemoteRef, remote, deleteOld)
		}
		if prErr != nil {
			return fmt.Errorf("renamed and pushed %s, but kept %s: deleting it would close any open PR, and the PR lookup failed\n   Once you have checked: %s", newBranch, oldRemoteRef, deleteOld)
		}
		fmt.Println("Removing old remote branch…")
		if err := git.DeleteRemoteBranch(remote, currentBranch); err != nil {
			return fmt.Errorf("renamed and pushed %s, but could not delete %s: %w\n   Delete it: %s", newBranch, oldRemoteRef, err, deleteOld)
		}

		// Recreate PR if one existed
		if prDetails != nil {
			fmt.Println("Recreating PR…")
			labels := make([]string, len(prDetails.Labels))
			for i, l := range prDetails.Labels {
				labels[i] = l.Name
			}
			url, err := github.CreatePR(newBranch, prDetails.BaseRefName, prDetails.Title, prDetails.Body, prDetails.IsDraft, labels)
			if err != nil {
				return fmt.Errorf("renamed, but could not recreate PR #%d, which closed with %s: %w\n   Create it: gh pr create", prDetails.Number, oldRemoteRef, err)
			}
			fmt.Printf("   %s\n", url)
		}
	}

	fmt.Println()
	ui.Success("Renamed!")

	showSwitchSummary(newPath, ctx)
	return nil
}

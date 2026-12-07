package cmd

import (
	"errors"
	"fmt"

	"github.com/mvwi/wt/internal/git"
	"github.com/mvwi/wt/internal/github"
	"github.com/mvwi/wt/internal/ui"
	"github.com/spf13/cobra"
)

var submitCmd = &cobra.Command{
	Use:     "submit",
	GroupID: groupSync,
	Short:   "Rebase on base branch + push to remote",
	Long: `Rebase the current branch onto the base branch, then push to remote.

Pushes only the current branch, with --force-with-lease. If the remote branch
holds commits yours never had, submit asks before overwriting them; without a
terminal it refuses unless you pass --force.
Cannot submit the base branch (use git push directly).`,
	Example: `  wt submit              Rebase + push current branch
  wt submit --continue   Resume after resolving rebase conflicts
  wt submit --abort      Abort rebase and cancel push
  wt submit --force      Overwrite remote commits the branch never had`,
	RunE: runSubmit,
}

var (
	submitContinueFlag bool
	submitAbortFlag    bool
	submitForceFlag    bool
)

func init() {
	submitCmd.Flags().BoolVar(&submitContinueFlag, "continue", false, "resume after resolving conflicts")
	submitCmd.Flags().BoolVar(&submitAbortFlag, "abort", false, "abort and restore state")
	submitCmd.Flags().BoolVarP(&submitForceFlag, "force", "f", false, "overwrite remote commits the branch never had")
	addOutputFlag(submitCmd)
	rootCmd.AddCommand(submitCmd)
}

// submitJSON is what submit prints with --output json.
type submitJSON struct {
	Branch string   `json:"branch"`
	Pushed bool     `json:"pushed"`
	PR     int      `json:"pr,omitempty"`
	CTA    []string `json:"cta,omitempty"`
}

func runSubmit(cmd *cobra.Command, args []string) error {
	if err := startOutput(); err != nil {
		return err
	}
	ctx, err := newContext()
	if err != nil {
		return err
	}

	// BranchIn, not CurrentBranch: mid-rebase (--continue) the branch to push
	// is the one being rebased, and a detached HEAD has none.
	branch, err := git.BranchIn("")
	if err != nil {
		return fmt.Errorf("not in a git repository or detached HEAD\n   Run this from inside a worktree")
	}

	if ctx.isBaseBranch(branch) {
		return fmt.Errorf("cannot submit the base branch (%s)\n   Switch to a feature worktree, or use git push directly", branch)
	}

	// With local_base on, the branch sits on local commits the remote lacks,
	// so its PR would carry them all.
	if n, ok := ctx.baseUnpushed(); ok && n > 0 && !submitAbortFlag {
		return fmt.Errorf("%s has %d unpushed commit(s), and this branch's PR would include them\n   Push %s first: git push %s %s", ctx.Config.BaseBranch, n, ctx.Config.BaseBranch, ctx.Config.Remote, ctx.Config.BaseBranch)
	}

	// Delegate to rebase first
	if err := runRebaseWith(rebaseOpts{
		continueRebase: submitContinueFlag,
		abort:          submitAbortFlag,
	}); err != nil {
		if errors.Is(err, errRebaseDeclined) {
			return nil // "Cancelled" is already printed; nothing was rebased, so nothing is pushed
		}
		return err
	}

	// After --abort there is nothing to push. A rebase that stops on
	// conflicts returns an error above, so nothing is pushed then either.
	if submitAbortFlag {
		if jsonOut != nil {
			return printJSON(submitJSON{Branch: branch})
		}
		return nil
	}

	expectedUpstream := ctx.Config.Remote + "/" + branch
	actualUpstream := git.Upstream()

	// Push
	fmt.Println()
	head, _ := git.RevParseHead()
	remoteHead, _ := git.Run("rev-parse", "--verify", "--quiet", expectedUpstream)
	pushed := true
	switch {
	case actualUpstream == expectedUpstream && head != "" && head == remoteHead:
		pushed = false
		fmt.Printf("Nothing to push %s %s already matches your branch\n", ui.Dash, expectedUpstream)
	case actualUpstream == expectedUpstream:
		fmt.Println("Pushing to remote…")
		if err := git.PushForceWithLease(ctx.Config.Remote, branch, true); err != nil {
			// Likely "stale info": the remote branch holds commits that were
			// never in this one, fetched or not. Past the prompt, the retry
			// overwrites them.
			fmt.Println()
			ui.Warn("Push rejected %s the remote branch has commits yours never had", ui.Dash)
			fmt.Println("  Fetching latest remote state…")
			if fetchErr := git.Fetch(ctx.Config.Remote, branch); fetchErr != nil {
				// The remote answers but has no such branch: it was deleted, so
				// there is nothing to overwrite and a plain push brings it back.
				if out, err := git.Run("ls-remote", "--heads", ctx.Config.Remote, "refs/heads/"+branch); err == nil && out == "" {
					fmt.Println("  The remote branch was deleted. Pushing it again…")
					if err := git.PushSetUpstream(ctx.Config.Remote); err != nil {
						return fmt.Errorf("failed to push to remote: %w", err)
					}
					break
				}
				return fmt.Errorf("failed to fetch: %w", fetchErr)
			}
			if ok, err := ui.ConfirmDiscard("Overwrite the remote commits?", submitForceFlag); !ok {
				if err != nil {
					return fmt.Errorf("push rejected: %s has commits you don't have\n   Check them with: git log HEAD..%s\n   To overwrite them: wt submit --force", expectedUpstream, expectedUpstream)
				}
				return fmt.Errorf("push cancelled")
			}
			fmt.Println()
			fmt.Println("Pushing to remote…")
			if err := git.PushForceWithLease(ctx.Config.Remote, branch, false); err != nil {
				return fmt.Errorf("failed to push to remote: %w", err)
			}
		}
	default:
		fmt.Println("Pushing to remote…")
		if actualUpstream != "" {
			fmt.Printf("(fixing upstream: %s → %s)\n", actualUpstream, expectedUpstream)
		} else {
			fmt.Println("(setting upstream for new branch)")
		}
		if err := git.PushSetUpstream(ctx.Config.Remote); err != nil {
			return fmt.Errorf("failed to push to remote: %w", err)
		}
	}
	if pushed {
		fmt.Println()
		ui.Success("Submitted!")
	}

	if git.HasChanges() {
		fmt.Println("Note: uncommitted changes stay local. Commit them to include them.")
	}

	if jsonOut != nil {
		out := submitJSON{Branch: branch, Pushed: pushed}
		if pr, err := github.GetPRForBranch(branch); err == nil && github.IsAvailable() {
			out.CTA = []string{"gh pr create"}
			if pr != nil {
				out.PR, out.CTA = pr.Number, []string{"wt watch"}
			}
		}
		return printJSON(out)
	}

	if !github.IsAvailable() {
		return nil
	}
	pr, err := github.GetPRForBranch(branch)
	switch {
	case err != nil:
		// No PR info (e.g. not a GitHub remote); say nothing.
	case pr == nil:
		fmt.Println()
		fmt.Printf("No open PR for this branch. Create one: %s\n", ui.Cyan("gh pr create"))
		ui.PrintCTA("gh pr create")
	case ui.IsTTY():
		fmt.Println()
		if ui.Confirm("Watch PR status?", true) {
			fmt.Println()
			return runWatch(cmd, nil)
		}
	default:
		ui.PrintCTA("wt watch")
	}
	return nil
}

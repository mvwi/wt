package cmd

import (
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"time"

	"github.com/mvwi/wt/internal/git"
	"github.com/mvwi/wt/internal/github"
	"github.com/mvwi/wt/internal/ui"
	"github.com/spf13/cobra"
)

const watchCheckColWidth = 28

var watchCmd = &cobra.Command{
	Use:     "watch [branch or PR number]",
	GroupID: groupSync,
	Short:   "Watch PR until mergeable or blocked",
	Long: `Poll the GitHub API every 15 seconds, showing a live table with CI and
review status, and exit when the PR reaches a terminal state.

Optionally pass a branch name or PR number to watch any PR in the repo,
even if the branch isn't checked out locally.

Exits successfully when the PR is ready to merge. Exits with an error on
merge conflicts, CI failures, or changes requested.

Requires the GitHub CLI (gh) to be installed.`,
	Example: `  wt watch           Watch PR for current branch
  wt watch sidebar   Watch PR for "sidebar" worktree
  wt watch 42        Watch PR #42
  wt watch --merge   Watch and auto-merge when ready`,
	Args:              cobra.MaximumNArgs(1),
	ValidArgsFunction: completeWorktreeNames,
	RunE:              runWatch,
}

var watchMergeFlag bool

func init() {
	watchCmd.Flags().BoolVar(&watchMergeFlag, "merge", false, "merge PR automatically when ready")
	rootCmd.AddCommand(watchCmd)
}

// isAllDigits reports whether s is non-empty and contains only ASCII digits.
func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// watchResult describes why the watch loop ended.
type watchResult struct {
	success bool
	message string
}

func runWatch(cmd *cobra.Command, args []string) error {
	if !github.IsAvailable() {
		return fmt.Errorf("gh CLI is required for this command (brew install gh)")
	}

	ctx, err := newContext()
	if err != nil {
		return err
	}

	// Resolve what to watch: PR number, worktree name, or current branch
	var ref string
	if len(args) > 0 {
		if isAllDigits(args[0]) {
			// PR number — use directly
			ref = args[0]
		} else {
			// Fuzzy-match against worktrees, then fall back to a branch name
			worktrees, err := git.ListWorktrees()
			if err != nil {
				return err
			}
			target, _, resolveErr := resolveWorktree(ctx, worktrees, args[0])
			if resolveErr != nil {
				return resolveErr
			}
			// No such worktree: take the argument as a branch name.
			ref = args[0]
			if target != "" {
				if ref, err = git.CurrentBranchIn(target); err != nil {
					return fmt.Errorf("could not determine branch for worktree: %s", args[0])
				}
			}
		}
	} else {
		branch, err := git.CurrentBranch()
		if err != nil {
			return fmt.Errorf("not in a git repository or detached HEAD\n   Run this from inside a worktree")
		}

		if ctx.isBaseBranch(branch) {
			return fmt.Errorf("can't watch the base branch (%s) %s it has no associated PR\n   Switch to a feature worktree first", branch, ui.Dash)
		}
		ref = branch
	}

	// Initial fetch to verify PR exists
	ws, err := github.GetWatchStatus(ref)
	if err != nil {
		return fmt.Errorf("could not fetch PR status for %s: %w", ref, err)
	}
	cacheWatchStatus(ws)

	// Resolve merge method once up front (2 gh calls — no need to repeat per poll)
	mergeMethod := ""
	if watchMergeFlag {
		m, err := github.GetDefaultMergeMethod()
		if err != nil {
			ui.Warn("Could not determine merge method, defaulting to merge: %v", err)
			m = "merge"
		}
		mergeMethod = m
	}

	// Print header (once)
	printWatchHeader(ws)

	// Check if already resolved
	if res := checkResolved(ws); res != nil {
		renderWatchTable(ws)
		printWatchVerdict(ws)
		if err := mergeIfRequested(ws, mergeMethod); err != nil {
			return err
		}
		printWatchCTA(ws)
		if res.success {
			return nil
		}
		return errSilent
	}

	// Set up Ctrl+C handler
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt)
	defer signal.Stop(sigCh)

	// Poll loop
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()

	tableLines := renderWatchTable(ws)
	spin := ui.NewSpinnerRich(buildSpinnerMessage(ws))

	for {
		select {
		case <-sigCh:
			spin.Stop()
			fmt.Println()
			return nil

		case <-ticker.C:
			ws, err = github.GetWatchStatus(ref)
			if err != nil {
				spin.Stop()
				return fmt.Errorf("failed to fetch PR status: %w", err)
			}
			cacheWatchStatus(ws)

			// Clear and redraw
			spin.Stop()
			ui.ClearLines(tableLines)

			if res := checkResolved(ws); res != nil {
				renderWatchTable(ws)
				printWatchVerdict(ws)
				if err := mergeIfRequested(ws, mergeMethod); err != nil {
					return err
				}
				printWatchCTA(ws)
				sendNotification(ws)
				if res.success {
					return nil
				}
				return errSilent
			}

			tableLines = renderWatchTable(ws)
			spin = ui.NewSpinnerRich(buildSpinnerMessage(ws))
		}
	}
}

// checkResolved returns a result if the PR has reached a terminal state, or nil to keep polling.
func checkResolved(ws *github.WatchStatus) *watchResult {
	// Already merged
	if ws.State == "MERGED" {
		return &watchResult{success: true, message: "Already merged"}
	}

	// Closed without merge
	if ws.State == "CLOSED" {
		return &watchResult{success: false, message: "PR was closed"}
	}

	// Draft PR — always terminal, but verdict prints all concurrent issues
	if ws.MergeStateStatus == "DRAFT" {
		return &watchResult{success: false, message: "PR is a draft " + ui.Dash + " mark as ready first"}
	}

	// Ready to merge
	if ws.MergeStateStatus == "CLEAN" {
		return &watchResult{success: true, message: "Ready to merge"}
	}

	// Merge conflict
	if ws.Mergeable == "CONFLICTING" {
		return &watchResult{success: false, message: "Merge conflict " + ui.Dash + " run wt rebase"}
	}

	// Changes requested
	if ws.ReviewDecision == "CHANGES_REQUESTED" {
		return &watchResult{success: false, message: "Changes requested"}
	}

	// All CI resolved with failures
	cs := ws.GetCISummary()
	if cs.Total > 0 && cs.Pending == 0 && cs.Fail > 0 {
		return &watchResult{
			success: false,
			message: fmt.Sprintf("%d check(s) failed", cs.Fail),
		}
	}

	// All CI resolved, all passed, but still BLOCKED (branch protection rules)
	if cs.Total > 0 && cs.Pending == 0 && cs.Fail == 0 && ws.MergeStateStatus == "BLOCKED" {
		return &watchResult{success: false, message: "Blocked by branch protection"}
	}

	return nil
}

// printWatchHeader prints the PR title and branch (called once at start).
func printWatchHeader(ws *github.WatchStatus) {
	fmt.Println()
	title := ws.Title
	if title == "" {
		title = fmt.Sprintf("PR #%d", ws.Number)
	} else {
		title = fmt.Sprintf("PR #%d %s %s", ws.Number, ui.Dash, title)
	}
	fmt.Printf("  %s\n", ui.Bold(title))
	fmt.Printf("  %s\n", ui.Dim(ws.HeadRefName))
}

// renderWatchTable prints the CI and Review sections and returns the number of lines printed.
func renderWatchTable(ws *github.WatchStatus) int {
	lines := 0

	// CI section
	pass, fail, pending := ws.ChecksByStatus()
	total := len(pass) + len(fail) + len(pending)
	if total > 0 {
		fmt.Println()
		lines++

		fmt.Printf("  %s  %s\n", ui.Bold("CI"), ui.Dim(fmt.Sprintf("%d/%d", len(pass), total)))
		lines++

		// Build sorted list: pass, fail, pending
		type checkEntry struct {
			glyph string
			name  string
		}
		var entries []checkEntry
		for _, c := range pass {
			entries = append(entries, checkEntry{glyph: ui.Green(ui.Pass), name: c.Name})
		}
		for _, c := range fail {
			entries = append(entries, checkEntry{glyph: ui.Red(ui.Fail), name: c.Name})
		}
		for _, c := range pending {
			entries = append(entries, checkEntry{glyph: ui.Yellow(ui.Pending), name: c.Name})
		}

		// Render in two columns
		for i := 0; i < len(entries); i += 2 {
			left := entries[i]
			leftName := ui.Truncate(left.name, watchCheckColWidth)
			if i+1 < len(entries) {
				right := entries[i+1]
				rightName := ui.Truncate(right.name, watchCheckColWidth)
				fmt.Printf("    %s  %-*s  %s  %s\n", left.glyph, watchCheckColWidth, leftName, right.glyph, rightName)
			} else {
				fmt.Printf("    %s  %s\n", left.glyph, leftName)
			}
			lines++
		}
	}

	// Review section
	items := ws.ReviewItems()
	showReview := len(items) > 0 || ws.ReviewDecision == "REVIEW_REQUIRED"
	if showReview {
		fmt.Println()
		lines++

		fmt.Printf("  %s\n", ui.Bold("Review"))
		lines++

		if len(items) == 0 {
			fmt.Printf("    %s  %s\n", ui.Blue(ui.Pending), ui.Dim("review required"))
			lines++
		} else {
			for i := 0; i < len(items); i += 2 {
				lg, lt := formatReviewItem(items[i])
				if i+1 < len(items) {
					rg, rt := formatReviewItem(items[i+1])
					fmt.Printf("    %s  %-*s  %s  %s\n", lg, watchCheckColWidth, lt, rg, rt)
				} else {
					fmt.Printf("    %s  %s\n", lg, lt)
				}
				lines++
			}
		}
	}

	fmt.Println()
	lines++
	return lines
}

// formatReviewItem returns the glyph and text for a review item separately,
// so the caller can pad the text correctly (ANSI codes break %-*s alignment).
func formatReviewItem(item github.ReviewItem) (glyph, text string) {
	login := ui.Truncate(item.Login, 16)
	switch item.State {
	case "approved":
		return ui.Green(ui.Pass), login + "  " + ui.Dim("approved")
	case "changes_requested":
		return ui.Red(ui.Fail), login + "  " + ui.Dim("changes")
	default:
		return ui.Blue(ui.Pending), login + "  " + ui.Dim("pending")
	}
}

// buildSpinnerMessage creates a concise status message for the spinner line.
func buildSpinnerMessage(ws *github.WatchStatus) string {
	cs := ws.GetCISummary()

	ciWaiting := cs.Pending > 0 || cs.Total == 0
	reviewWaiting := ws.ReviewDecision == "REVIEW_REQUIRED"

	switch {
	case cs.Total == 0 && ws.MergeStateStatus == "BLOCKED":
		// Typical for fork PRs whose workflows wait for a maintainer to approve them.
		return ui.Dim("Blocked, no checks have started " + ui.Dash + " workflows may need maintainer approval…")
	case ciWaiting && reviewWaiting:
		return ui.Dim("Waiting for checks and review…")
	case ciWaiting:
		if cs.Total > 0 {
			noun := "checks"
			if cs.Pending == 1 {
				noun = "check"
			}
			return ui.Dim(fmt.Sprintf("Waiting for %d %s…", cs.Pending, noun))
		}
		return ui.Dim("Waiting for status…")
	case reviewWaiting:
		return ui.Dim("Waiting for review…")
	default:
		return ui.Dim("Waiting for status…")
	}
}

// printWatchVerdict outputs the final success/error line after resolution.
func printWatchVerdict(ws *github.WatchStatus) {
	cs := ws.GetCISummary()

	// Terminal bell: for a person at a terminal, not for a pipe or a log.
	if ui.IsTTY() {
		fmt.Print("\a")
	}

	// Draft PRs: show all concurrent issues so the user sees everything to fix
	if ws.MergeStateStatus == "DRAFT" {
		if ws.Mergeable == "CONFLICTING" {
			ui.Error("Merge conflict %s run wt rebase", ui.Dash)
		}
		if ws.ReviewDecision == "CHANGES_REQUESTED" {
			ui.Error("Changes requested")
		}
		if cs.Fail > 0 {
			ui.Error("%d check(s) failed", cs.Fail)
		}
		ui.Error("PR is a draft %s mark as ready first", ui.Dash)
		return
	}

	switch {
	case ws.State == "MERGED":
		ui.Success("Already merged")
	case ws.State == "CLOSED":
		ui.Error("PR was closed")
	case ws.MergeStateStatus == "CLEAN":
		ui.Success("Ready to merge")
	case ws.Mergeable == "CONFLICTING":
		ui.Error("Merge conflict %s run wt rebase", ui.Dash)
	case ws.ReviewDecision == "CHANGES_REQUESTED":
		ui.Error("Changes requested")
	case cs.Fail > 0:
		ui.Error("%d check(s) failed", cs.Fail)
	case ws.MergeStateStatus == "BLOCKED":
		ui.Error("Blocked by branch protection")
	}
}

// mergeIfRequested merges the PR when --merge is set and the PR is CLEAN.
// method is the merge strategy resolved once before the poll loop.
func mergeIfRequested(ws *github.WatchStatus, method string) error {
	if !watchMergeFlag || ws.MergeStateStatus != "CLEAN" {
		return nil
	}
	fmt.Printf("\nMerging PR #%d (%s)...\n", ws.Number, method)
	if err := github.MergePR(ws.Number, method); err != nil {
		return fmt.Errorf("merge failed: %w", err)
	}
	fmt.Println()
	ui.Success("Merged PR #%d", ws.Number)
	ui.PrintCTA("wt close")
	return nil
}

// printWatchCTA emits agent call-to-action hints based on the terminal PR state.
func printWatchCTA(ws *github.WatchStatus) {
	switch {
	case ws.State == "MERGED", ws.State == "CLOSED":
		ui.PrintCTA("wt close")
	case ws.MergeStateStatus == "CLEAN" && !watchMergeFlag:
		ui.PrintCTA("wt open")
	case ws.Mergeable == "CONFLICTING":
		ui.PrintCTA("wt rebase")
	}
}

// sendNotification sends a desktop notification on macOS.
func sendNotification(ws *github.WatchStatus) {
	if runtime.GOOS != "darwin" {
		return
	}

	title := fmt.Sprintf("PR #%d", ws.Number)
	var message string
	switch {
	case ws.State == "MERGED":
		message = "Already merged"
	case ws.State == "CLOSED":
		message = "PR was closed"
	case ws.MergeStateStatus == "CLEAN":
		message = "Ready to merge"
	case ws.Mergeable == "CONFLICTING":
		message = "Merge conflict"
	case ws.ReviewDecision == "CHANGES_REQUESTED":
		message = "Changes requested"
	default:
		cs := ws.GetCISummary()
		if cs.Fail > 0 {
			message = fmt.Sprintf("%d check(s) failed", cs.Fail)
		} else {
			message = "Status resolved"
		}
	}

	_ = exec.Command("osascript", "-e",
		"on run {t, m}\ndisplay notification m with title t\nend run",
		title, message).Run()
}

package cmd

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mvwi/wt/internal/git"
	"github.com/mvwi/wt/internal/github"
	"github.com/mvwi/wt/internal/tui"
	"github.com/mvwi/wt/internal/ui"
	"github.com/spf13/cobra"
)

var dashCmd = &cobra.Command{
	Use:     "dash",
	Aliases: []string{"dashboard"},
	GroupID: groupWorkflow,
	Short:   "Live worktree dashboard (TUI)",
	Long: `Interactive worktree dashboard.

Renders the same data as 'wt list' but refreshes periodically and supports
keyboard navigation. Press enter on a row to switch to that worktree.

Git state refreshes every 15 seconds. PR status does too in a small
workspace; with many branches it refreshes less often to stay within
GitHub's API limits, and the footer shows how old it is.

Every 2 minutes it fetches the base branch, then fast-forwards each
base-branch worktree that is behind its remote, clean, has no commits of
its own and has no rebase, merge, cherry-pick or revert under way. The base
row shows ⇣N while it is behind.

For one-shot or scripted output, use 'wt list' instead.`,
	Example: `  wt dash   Open the live dashboard`,
	RunE:    runDash,
}

func init() {
	rootCmd.AddCommand(dashCmd)
}

func runDash(cmd *cobra.Command, args []string) error {
	if !ui.IsTTY() {
		return fmt.Errorf("wt dash requires a terminal\n   For scripted output, use: wt list --output json")
	}

	ctx, err := newContext()
	if err != nil {
		return err
	}

	cwd, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("cannot determine current directory: %w", err)
	}

	// Initial load — show a spinner while we collect the slow PR data so the
	// TUI starts up with a fully populated table.
	spin := ui.NewSpinner("Loading dashboard")
	prs := &dashPRs{fetch: fetchPRData}
	initial, err := gatherDashItems(ctx, cwd, prs)
	spin.Stop()
	if err != nil {
		return err
	}

	// Nothing else fetches while the dashboard is open, so without this every
	// row's ⇣N would go stale. After each fetch, clean base worktrees catch up.
	go func() {
		for {
			time.Sleep(dashFetchInterval)
			if git.Fetch(ctx.Config.Remote, ctx.Config.BaseBranch) == nil {
				autoFastForwardBases(ctx)
			}
		}
	}()

	gather := func() ([]tui.DashItem, error) {
		// cwd is read once at start: IsCurrent is a hint, not a correctness need.
		return gatherDashItems(ctx, cwd, prs)
	}

	closeFn := func(path, branch string) error {
		// A row stopped mid-rebase shows its branch, but the branch still
		// points at the commits from before the rebase and nothing here has
		// checked those. Remove the worktree only, as for any detached one.
		if inProgress, _ := git.RebaseStateIn(path); inProgress {
			branch = detachedBranch
		}
		// The removal is forced, so dirty/unpushed worktrees are removable
		// from here. The dashboard already gates risky closes behind a
		// confirmation prompt — by the time we get here, the user agreed.
		_, err := closeWorktree(ctx, path, branch, true, true)
		return err
	}

	fetchDetail := func(item tui.DashItem) (tui.DashDetail, error) {
		return gatherDashDetail(ctx, item)
	}

	rebase := func(path, branch string) (int, error) {
		return dashRebase(ctx, path, branch)
	}

	result, err := tui.RunDashboard(tui.DashConfig{
		Initial:           initial,
		Gather:            gather,
		Close:             closeFn,
		FetchDetail:       fetchDetail,
		FetchCommitDetail: gatherCommitDetail,
		Rebase:            rebase,
		Open:              openInBrowser,
		PRAge:             prs.age,
	})
	if err != nil {
		return err
	}

	if result.SwitchTo != "" && result.SwitchTo != cwd {
		savePreviousWorktree(cwd)
		ui.PrintCdHint(result.SwitchTo)
		short := ctx.shortName(result.SwitchTo)
		fmt.Printf("%s %s\n", ui.Yellow(ui.Current), short)
	}

	return nil
}

// gatherDashDetail produces the bottom-panel detail for one worktree.
// Skips PR lookup when the row has no associated PR. All errors from
// individual git/gh calls are tolerated — the partial result is still useful.
func gatherDashDetail(ctx *cmdContext, item tui.DashItem) (tui.DashDetail, error) {
	var d tui.DashDetail

	if item.IsBase {
		return d, nil
	}

	base := ctx.baseRef()

	// Recent commits (best-effort)
	if entries, err := git.LogOnelineIn(item.Path, base, 5); err == nil {
		for _, e := range entries {
			d.Commits = append(d.Commits, tui.DashCommit{
				Hash:    e.Hash,
				Subject: e.Subject,
				Age:     e.Age,
			})
		}
	}

	// Diff stats (best-effort)
	if stats, err := git.DiffStatsIn(item.Path, base); err == nil {
		d.Stats = tui.DashDiffStats{
			Commits:   stats.Commits,
			Files:     stats.Files,
			Additions: stats.Additions,
			Deletions: stats.Deletions,
		}
	}

	// File-by-file changes (best-effort)
	if files, err := git.DiffFilesIn(item.Path, base); err == nil {
		for _, f := range files {
			d.Files = append(d.Files, tui.DashFileChange{Status: f.Status, Path: f.Path})
		}
	}

	// PR detail — title/author/body + named CI checks come from one gh call.
	if item.PR != nil && github.IsAvailable() {
		if pr, err := github.GetPRDetail(item.PR.Number); err == nil && pr != nil {
			d.PRTitle = pr.Title
			d.PRAuthor = pr.Author.Login
			d.PRBody = firstParagraph(pr.Body)
			if item.PR.State == "open" {
				for _, c := range pr.StatusChecks {
					if c.Name == "" {
						continue
					}
					d.Checks = append(d.Checks, tui.DashCheck{
						Name: c.Name, State: c.Result(), URL: c.DetailsURL, StartedAt: c.StartedAt,
					})
				}
			}
		}
	}

	return d, nil
}

// dashRebase syncs a worktree with its upstream. For feature branches that
// means rebasing onto the configured base branch; for the base-branch worktree
// itself it means fast-forwarding from the remote (since rebasing the base
// onto itself is meaningless). Async-safe for use from the dashboard's
// tea.Cmd: never prompts, never auto-stashes, aborts cleanly on conflict.
// Returns the number of commits applied and an error describing why the
// operation didn't proceed (dirty, conflicts, etc.).
func dashRebase(ctx *cmdContext, path, branch string) (int, error) {
	// Starting a rebase here would fail, and the abort that follows a failed
	// rebase would throw away the one already under way.
	if inProgress, _ := git.RebaseStateIn(path); inProgress {
		return 0, fmt.Errorf("rebase already in progress")
	}
	if git.HasChangesIn(path) {
		return 0, fmt.Errorf("uncommitted changes")
	}

	if ctx.isBaseBranch(branch) {
		return dashFastForwardBase(ctx, path, branch)
	}

	// Fetch the base ref so the rebase target is current. Failure here is
	// non-fatal — fall through to rebase against whatever's local.
	_ = ctx.fetchBase(false)

	ab, err := git.GetAheadBehindIn(path, ctx.baseRef())
	if err != nil {
		return 0, err
	}
	if ab.Behind == 0 {
		return 0, nil // up to date
	}
	if err := git.RebaseIn(path, ctx.baseRef()); err != nil {
		git.RebaseAbortIn(path)
		return 0, fmt.Errorf("conflicts — run wt rebase there")
	}
	return ab.Behind, nil
}

// dashFastForwardBase fast-forwards a base-branch worktree from its own remote
// branch. Mirrors the CLI's rebaseBaseBranch but without any interactive
// prompts: we already bailed on dirty in dashRebase, so this just fetches and
// merges.
func dashFastForwardBase(ctx *cmdContext, path, branch string) (int, error) {
	if err := git.Fetch(ctx.Config.Remote, branch); err != nil {
		return 0, fmt.Errorf("fetch failed: %w", err)
	}
	remoteRef := ctx.Config.Remote + "/" + branch
	ab, err := git.GetAheadBehindIn(path, remoteRef)
	if err != nil {
		return 0, err
	}
	if ab.Behind == 0 {
		return 0, nil // up to date
	}
	if err := git.MergeFFIn(path, remoteRef); err != nil {
		return 0, fmt.Errorf("fast-forward failed: %w", err)
	}
	return ab.Behind, nil
}

// autoFastForwardBases fast-forwards each base-branch worktree that is
// strictly behind its remote branch, clean, and not mid-rebase, merge,
// cherry-pick or revert. A fast-forward only adds commits; the guards keep it
// from carrying someone's uncommitted work along or cutting into an operation.
// The next refresh shows the result: the sync cell flashes as ⇣N drops.
func autoFastForwardBases(ctx *cmdContext) {
	worktrees, err := git.ListWorktrees()
	if err != nil {
		return
	}
	for _, wt := range worktrees {
		if !ctx.isBaseBranch(wt.Branch) {
			continue
		}
		changes, err := git.StatusPorcelainIn(wt.Path)
		if err != nil || len(changes) > 0 || checkMovable(wt.Path, changes, wt.Branch) != nil {
			continue
		}
		ref := ctx.Config.Remote + "/" + wt.Branch
		ab, err := git.GetAheadBehindIn(wt.Path, ref)
		if err != nil || ab.Ahead > 0 || ab.Behind == 0 {
			continue
		}
		_ = git.MergeFFIn(wt.Path, ref)
	}
}

// gatherCommitDetail loads full metadata + files for one commit. Wraps
// git.CommitDetailIn and adapts the result into TUI-layer types.
func gatherCommitDetail(worktreePath, hash string) (tui.DashCommitDetail, error) {
	raw, err := git.CommitDetailIn(worktreePath, hash)
	if err != nil {
		return tui.DashCommitDetail{}, err
	}
	d := tui.DashCommitDetail{
		Hash:    raw.Hash,
		Author:  raw.Author,
		Date:    raw.Date,
		Subject: raw.Subject,
		Body:    raw.Body,
	}
	for _, f := range raw.Files {
		d.Files = append(d.Files, tui.DashCommitFile{
			Status: f.Status,
			Path:   f.Path,
			Adds:   f.Adds,
			Dels:   f.Dels,
		})
	}
	return d, nil
}

// firstParagraph returns the first content paragraph of a PR body, skipping
// leading markdown headers ("## Summary" etc.). Many PR templates start with a
// "## Summary" heading followed by the actual content — we want the content,
// not the heading.
//
// Returns "" if the body is empty or only contains headings.
func firstParagraph(body string) string {
	for {
		body = strings.TrimSpace(body)
		if body == "" {
			return ""
		}
		// Leading line is a markdown header — peel it off and look at what
		// follows. Loop to handle stacked headers like "## Summary\n### Subsection".
		if strings.HasPrefix(body, "#") {
			nl := strings.IndexByte(body, '\n')
			if nl < 0 {
				return ""
			}
			body = body[nl+1:]
			continue
		}
		break
	}
	if idx := strings.Index(body, "\n\n"); idx >= 0 {
		body = body[:idx]
	}
	return strings.TrimSpace(body)
}

// dashPRInterval is how often the dashboard asks GitHub about PRs when one
// search per state covers every branch. It matches the dashboard's own
// refresh tick, so a small workspace gets fresh PR data on every refresh.
const dashPRInterval = 15 * time.Second

// dashFetchInterval is how often the dashboard fetches the base branch.
const dashFetchInterval = 2 * time.Minute

// dashPRMaxInterval caps how stale PR data may get, whatever the branch count.
const dashPRMaxInterval = 10 * time.Minute

// dashPRs holds the dashboard's PR data between refreshes. Git state is local
// and refreshes on every tick; PR data costs GitHub API quota in proportion to
// the number of branches, so it refreshes less often as that number grows.
// The dashboard then spends about the same quota per hour at any size.
type dashPRs struct {
	fetch func(branches []string) (open, merged, closed []github.PR, err error)

	mu                   sync.Mutex
	open, merged, closed []github.PR
	covered              map[string]bool // branches the data was fetched for
	fetching             bool
	fetchedAt            time.Time
	interval             time.Duration
}

// prRefreshInterval scales the refresh interval with the number of searches
// a fetch takes.
func prRefreshInterval(branches []string) time.Duration {
	return min(dashPRInterval*time.Duration(max(1, github.SearchCount(branches))), dashPRMaxInterval)
}

// get returns PR data for branches, fetching when it is due. A branch that
// appeared since the last fetch is looked up on its own right away, so a new
// worktree's PR shows up without waiting out the interval.
//
// The lock is never held across a fetch: the footer reads age() on every
// render, and a fetch can take a while.
func (p *dashPRs) get(branches []string) (open, merged, closed []github.PR) {
	p.mu.Lock()
	p.interval = prRefreshInterval(branches)
	// Half a tick of slack: a fetch that took a moment must not push a
	// refresh that is due on this tick out to the next one.
	first := p.fetchedAt.IsZero()
	due := first || time.Since(p.fetchedAt) >= p.interval-dashPRInterval/2
	var added []string
	if !due {
		for _, b := range branches {
			if !p.covered[b] {
				added = append(added, b)
			}
		}
	}
	if p.fetching || (!due && len(added) == 0) {
		defer p.mu.Unlock()
		return p.open, p.merged, p.closed
	}
	p.fetching = true
	p.mu.Unlock()

	start := time.Now()
	want := branches
	if !due {
		want = added
	}
	o, m, c, err := p.fetch(want)

	p.mu.Lock()
	defer p.mu.Unlock()
	p.fetching = false
	switch {
	case !due:
		// Append to fresh slices: the old ones are still being read by
		// whoever got them from the last call.
		p.open = append(slices.Clone(p.open), o...)
		p.merged = append(slices.Clone(p.merged), m...)
		p.closed = append(slices.Clone(p.closed), c...)
		for _, b := range added {
			p.covered[b] = true
		}
	case err == nil || first:
		p.open, p.merged, p.closed = o, m, c
		p.covered = make(map[string]bool, len(branches))
		for _, b := range branches {
			p.covered[b] = true
		}
		p.fetchedAt = start
	default:
		// A failed refresh keeps the last good data: the next try may be
		// minutes away, and blank PR columns that long would look like no PRs.
		p.fetchedAt = start
	}
	return p.open, p.merged, p.closed
}

// age is how old the PR data is, or 0 while it refreshes on every tick: the
// dashboard's own "updated" time already covers that case.
func (p *dashPRs) age() time.Duration {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.fetchedAt.IsZero() || p.interval <= dashPRInterval {
		return 0
	}
	return time.Since(p.fetchedAt)
}

// gatherDashItems collects worktree + PR data and converts to TUI items.
// Reuses the existing list helpers so dash and list stay in sync.
func gatherDashItems(ctx *cmdContext, cwd string, prs *dashPRs) ([]tui.DashItem, error) {
	worktrees, err := git.ListWorktrees()
	if err != nil {
		return nil, err
	}

	infos, branches := collectWorktreeInfos(ctx, cwd, worktrees)

	var openPRs, mergedPRs, closedPRs []github.PR
	if github.IsAvailable() {
		openPRs, mergedPRs, closedPRs = prs.get(branches)
	}

	staleThreshold := ctx.Config.EffectiveStaleThreshold()

	// Activity, staleness and the unsaved-commit count each ask the worktree
	// itself.
	activity := make([][]int, len(infos))
	ageDays := make([]int, len(infos))
	unsaved := make([]int, len(infos))
	forEachParallel(len(infos), func(i int) {
		isBase := ctx.isBaseBranch(infos[i].Branch)
		activity[i] = dashActivity(ctx, infos[i].Path, isBase)
		if isBase {
			// A base row counts against its own remote branch: behind means
			// it needs a fast-forward. Each goroutine writes only its own slot.
			if ab, err := git.GetAheadBehindIn(infos[i].Path, ctx.Config.Remote+"/"+infos[i].Branch); err == nil {
				infos[i].Behind, infos[i].Ahead = ab.Behind, ab.Ahead
			}
			return
		}
		ageDays[i] = git.WorktreeAgeDays(infos[i].Path)
		// Commits on neither the base nor the upstream are the data-loss
		// signal for close, so count them for every non-base worktree.
		unsaved[i] = git.UnsavedCountIn(infos[i].Path, ctx.baseRef())
	})

	items := make([]tui.DashItem, 0, len(infos))
	for i, info := range infos {
		isBase := ctx.isBaseBranch(info.Branch)

		item := tui.DashItem{
			Path:       info.Path,
			ShortName:  info.ShortName,
			Branch:     info.Branch,
			IsCurrent:  info.IsCurrent,
			IsBase:     isBase,
			Age:        info.Age,
			Behind:     info.Behind,
			Activity:   activity[i],
			Ahead:      info.Ahead,
			DirtyCount: info.DirtyCount,
			Rebasing:   info.Rebasing,
		}

		if !isBase {
			openPR := github.FindPRForBranch(openPRs, info.Branch)
			mergedPR := github.FindPRForBranch(mergedPRs, info.Branch)
			closedPR := github.FindPRForBranch(closedPRs, info.Branch)

			item.StaleDimmed = ageDays[i] >= staleThreshold && openPR == nil
			item.Unpushed = unsaved[i]

			switch {
			case openPR != nil:
				rs := openPR.GetReviewSummary()
				cs := openPR.GetCISummary()
				item.PR = &tui.DashPR{
					Number: openPR.Number,
					URL:    openPR.URL,
					State:  "open",
					Review: tui.DashReview{Approved: rs.Approved, Changes: rs.Changes, Pending: rs.Pending},
					CI:     tui.DashCI{Pass: cs.Pass, Fail: cs.Fail, Pending: cs.Pending, Total: cs.Total},
				}
			case mergedPR != nil:
				item.PR = &tui.DashPR{Number: mergedPR.Number, URL: mergedPR.URL, State: "merged"}
			case closedPR != nil:
				item.PR = &tui.DashPR{Number: closedPR.Number, URL: closedPR.URL, State: "closed"}
			}
		}

		items = append(items, item)
	}

	return items, nil
}

// dashActivity counts a worktree's commits per day over two weeks: the
// branch's own commits, or every commit for the base branch. Best-effort.
func dashActivity(ctx *cmdContext, path string, isBase bool) []int {
	revRange := ctx.baseRef() + "..HEAD"
	if isBase {
		revRange = "HEAD"
	}
	counts, _ := git.CommitActivityIn(path, revRange, 14)
	return counts
}

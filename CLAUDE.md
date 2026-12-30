# wt — Git Worktree Manager

## What This Is

A Go CLI that manages git worktrees with an opinionated workflow: create feature branches, sync with a base branch, track GitHub PR status, and clean up when done. Ported from a fish shell script — the Go version is distributable via Homebrew and works with any shell.

## Architecture

```
cmd/wt/main.go              Entry point — just calls cmd.Execute()
internal/
  cmd/                       Cobra commands (one file per command)
    context.go               Shared cmdContext: config + repo info, built once per command
    root.go                  Root command, version flag
    new.go                   Create worktree + branch
    init.go                  Initialize worktree (copy files, run commands)
    install.go               Shared lockfile detection + install command helpers
    list.go                  Show worktrees + PR/review/CI status
    dash.go                  Live worktree dashboard (launches tui.RunDashboard)
    switch.go                Switch worktree (fzf picker or fuzzy match)
    rebase.go                Rebase onto base branch (--all, --continue, --abort)
    submit.go                Rebase + push
    move.go                  Move uncommitted changes between worktrees
    close.go                 Close + clean up worktree
    prune.go                 Remove stale worktrees (merged/closed PRs)
    rename.go                Rename branch + directory + remote
    pull.go                  Pull a remote branch into a new worktree
    pr.go                    Checkout a GitHub PR into a worktree
    open.go                  Open PR in browser
    watch.go                 Poll PR until mergeable or blocked
    feedback.go              Open GitHub issue for feedback/bugs
    edit.go                  Open a worktree in the user's editor
    prompt.go                Prompt segment from local refs + PR cache (no network)
    skill.go                 Print SKILL.md for AI agents, built from the command tree
    output.go                Shared --output json flag: addOutputFlag, startOutput, printJSON
    hooks.go                 finishNew (end of every create flow), [hooks], WT_INDEX/WT_PORT (wt-index.lock), [init] env
    clone_darwin.go          clone_dirs via APFS clonefile (clone_other.go: cp --reflink=always)
    shell.go                 Shell wrapper output (init-shell fish|bash|zsh)
    completion.go            Shell completion generation
  git/                       Wraps `git` CLI via exec.Command
    git.go                   Run/RunIn/RunPassthrough/RunSilent helpers
    worktree.go              List, Add, Remove, Move worktrees
    branch.go                Branch operations + ahead/behind calculation
    repo.go                  Username, TopLevel, GitDir, Fetch
    status.go                HasChanges, StatusPorcelain, UnpushedCount
    stash.go                 StashPush (returns the stash commit), StashRestore (by commit)
    rebase.go                Rebase, MergeFF, Push, state file management
  github/                    Wraps `gh` CLI — degrades gracefully if not installed
    github.go                PR listing, review/CI summaries, PR create and merge
  tui/                       Bubble Tea screens; take plain data, return the user's choice
    dash.go                  `wt dash` dashboard model: graph over the table, filter, mouse, detail panels
    dash_cells.go            Table cells that fit their column (shorter forms, then cut), sparkline, meter
    dash_flash.go            Change flashes: cells a refresh changed light up, then fade
    graph.go                 Git graph layout: main left to right, a row per branch from its merge-base
    prune.go                 `wt prune` stale-worktree picker
    stderr.go                runProgram: starts every screen with fd 2 on /dev/null, os.Stderr and crashes in <user cache dir>/wt/tui.log
  ui/                        Terminal output helpers
    ui.go                    Colors, prompts, glyphs, cd hints, Truncate
    spinner.go               Animated spinner for long-running operations
  config/                    Configuration from .wt.toml
    config.go                Load config with defaults, Effective* methods
  update/                    Version update checking
    check.go                 Daily update check + banner display
scripts/
  bench-worktrees.sh         Time `wt list` on throwaway repos with N worktrees (-b to compare binaries)
```

## Key Patterns

### cmdContext — shared per-command context
Every command starts with `ctx, err := newContext()`. This reads `.wt.toml` once and resolves repo info. Use `ctx.branchName("feat")`, `ctx.worktreePath("feat")`, `ctx.baseRef()` instead of hardcoding values. All configurability flows through here.

### Shell cd via `WT_CD_FILE` side-channel
The Go binary can't change the parent shell's directory. The shell wrapper from `wt init-shell` creates a temp file and passes its path via `WT_CD_FILE`. Commands that need to cd (switch, close, rename) call `ui.PrintCdHint(path)` which writes the target path to that file. After the binary exits, the wrapper reads it and runs `cd`. Stdout is never redirected, so colors, prompts, piping, and real-time output all work naturally.

### Auto-install after rebase
When `wt rebase` detects that a lockfile changed (pnpm-lock.yaml, yarn.lock, etc.), it automatically runs the corresponding install command. This is on by default and can be disabled with `auto_install = false` in `.wt.toml`. The lockfile detection is shared with `wt init` via `detectInstallCommand()` in `install.go`. For `wt rebase --all`, no install runs — worktrees with lockfile changes get an annotation instead.

### Git operations: shell out, don't use go-git
We call the `git` CLI via `exec.Command`. go-git has poor worktree support and divergent behavior. The `git.Run()` / `git.RunIn()` helpers capture output; `git.RunPassthrough()` streams to terminal for interactive commands (rebase, push). `git.RunSilent()` discards output.

### GitHub integration: graceful degradation
`github.IsAvailable()` checks if `gh` is on PATH. All GitHub features (PR status in list, safety checks in close, remote rename) are skipped silently when `gh` isn't installed. JSON is parsed with `encoding/json` — no `jq` dependency.

### Create flows end in one place
`new`, `pr` and `pull` all end in `finishCreate` (new.go), which calls `finishNew` (hooks.go) for init, `post_new` hooks and the next-step hint, then handles `--output json`, `--edit` and `--run`. Add new create-time behaviour there, not in each command. New branches go through `addBranchWorktree` (new.go): git makes the branch before it finds the path is taken, so a failed create deletes it again. `wt init` copies never write through a symlink, keep symlinks inside a copied directory, and leave nested checkouts (`.claude/worktrees/*`) out.

### Removing a worktree happens in one place
`close`, `prune` and the dashboard all call `closeWorktree(ctx, path, branch, discard, quiet)` (close.go): `pre_close` hooks, the removal, `post_close` hooks, then the branch delete. Pass `quiet` from a TUI, which owns the screen. Add remove-time behaviour there, not in each caller.

The caller's checks are old by the time the hooks have run, and agents commit in worktrees. So `discard` is true only when the user agreed to lose work. Without it `git worktree remove` runs unforced (git refuses a tree that turned dirty) and a branch with unsaved commits is kept. `closeWorktree` never deletes a base branch or the branch of a mid-rebase worktree; callers need not check.

A git error is not a clean worktree. `git.HasChangesIn` and `git.UnsavedCountIn` return false and 0 on error, so never use them alone to decide a delete: close uses `git.StatusPorcelainIn` and `unsavedCount` (close.go), prune uses `pruneHold` (prune.go), and both keep what they cannot read.

### `wt move` carries changes in a stash
`move` stashes in the source (`stash push -u`) and applies that stash, by commit, in the target: the stash ref is shared by all worktrees, and git merges the changes into the target's version of each file. Don't go back to copying files; whole-file copies overwrite the target's commits and mishandle symlinks and modes. Before stashing it refuses a worktree that is mid-rebase or mid-merge (`checkMovable`) and asks, via `ConfirmDiscard`, about paths the target has its own uncommitted version of (`moveClashes`): git half-applies a stash whose untracked file already exists. It only drops the stash it made (`dropStash` checks the commit), and on a conflict keeps it as a backup.

### `wt rebase` restores its own stash, by commit
The stash list is shared by every worktree, so the newest entry may be another worktree's. `git.StashPush` returns the stash commit, the state file `wt-rebase-state` holds `<stash commit|no>:<pre ref>`, and `restoreStash` puts it back with `git.StashRestore`. Never pop by position. A stash that won't restore is an error (exit 1) and stays in the list. `runRebaseWith` returns `errRebaseDeclined` when the user says no at a prompt: `wt rebase` exits 0 on it, and `submit` must stop before its push. Rebase refuses a detached HEAD and a worktree `checkMovable` rejects; `--all` skips them.

### Remote branches: look before overwriting or deleting
A tracking ref says what the last fetch saw, and any fetch moves it. `submit` pushes with `git.PushForceWithLease(remote, branch, true)`: it names the branch (a bare push follows `push.default`) and adds `--force-if-includes` (git 2.30), so the push is refused when the remote holds commits the branch never had; past that it asks with `ConfirmDiscard`, which `submit --force` answers. `rename` touches the remote only when the branch name changes, fetches the old remote branch first, and refuses if it has commits the local branch lacks. If the PR lookup fails it keeps the old remote branch: deleting it would close the PR.

### Hooks come only from global config
`[hooks]` run without being asked for, so `config.Load` drops them from a repo's `.wt.toml` (sets `RepoHooksIgnored`, and `warnRepoHooks` says so). Never let repo-local config run commands implicitly; `[init] commands` are fine because the user runs `wt init` or passes `-i`.

### Discarding work needs --force
`-y` answers prompts but never discards work. Prompts that would lose uncommitted changes, unpushed commits or remote commits use `ui.ConfirmDiscard(msg, force)`, which returns `ui.ErrNeedsForce` (exit 1) under `-y` or without a TTY. A declined prompt in an interactive terminal prints "Cancelled" and exits 0.

### Machine-readable output
Commands that agents call take `--output json` via `addOutputFlag`/`startOutput`/`printJSON` (output.go). In JSON mode `ui.JSON` is set: stdout gets only the JSON object, `IsTTY()` reports false so there are no prompts or spinners, and a needed confirmation becomes an error. `fetchPRData` (list.go) and `watch` write the PR cache that `wt prompt` reads.

### local_base: the local base branch as trunk
With `local_base = true`, `ctx.baseRef()` returns the local base branch (`main`) instead of `origin/main`, and `ctx.fetchBase()` fetches nothing. Never call `git.Fetch(Remote, BaseBranch)` or build `Remote + "/" + BaseBranch` for the trunk directly; use those two. `ctx.baseUnpushed()` counts commits on local main not on its remote (list, prompt, submit). A base-branch worktree still fast-forwards from its own remote branch, ff-only.

### The discard guard counts commits that exist only on the branch
`close`, `prune` and the dashboard ask before losing commits counted by `git.UnsavedCountIn(path, ctx.baseRef())`: commits on neither the trunk nor the upstream. Don't use `UnpushedCountIn` for this: it is 0 for a branch with no upstream. Label the count with `ctx.unsavedLabel()` ("unlanded" with local_base, else "unpushed").

### Scale: hundreds of worktrees, agents committing in them
Anything that looks at every worktree must hold up at 200 of them without costing a small workspace anything. The rules:
- Per-worktree git calls run through `forEachParallel` (list.go), each writing only its own slot so rows keep worktree order. Never loop over worktrees spawning git serially.
- Facts about branches come from one call for all of them: `git.BranchStats` gives ahead/behind and commit time via `for-each-ref`. It errors on git older than 2.41 or a base that doesn't resolve, and it describes branch tips, so `collectWorktreeInfos` falls back to the per-worktree calls then and for a detached HEAD.
- A repo with no commit-graph makes that one call walk all history (about 1s per 300k commits). When it runs past `slowBatch` and `git.HasCommitGraph()` is false, `batchTooSlow` (list.go) sends later calls in the process to the per-worktree path, and `wt list` prints a tip to write the graph. Don't skip the batch just because the graph is missing: in a small repo the batch is still the fast path.
- `git status` goes through `statusArgs` (status.go), which passes `--no-optional-locks`. Plain status takes `index.lock`, and a wt command reading a worktree would make a commit running there fail.
- GitHub quota is spent per branch (`github.SearchCount` searches per PR state), so anything that polls must scale its interval with it. The dashboard holds PR data in `dashPRs` (dash.go): every tick for a workspace that fits one search, less often as branches grow, with a new branch looked up alone right away. Don't call `fetchPRData` from a refresh loop directly. The dashboard fetches the base branch every `dashFetchInterval` (2 min) in the background, then `autoFastForwardBases` (dash.go) fast-forwards base worktrees that are clean, strictly behind and pass `checkMovable`; keep those guards, since people and agents work in the main checkout. The base row's Behind/Ahead count against its own remote branch, not the base.

Check changes here with `scripts/bench-worktrees.sh -b old/wt -b new/wt 1 5 50 200`.

### Configuration: zero-config with full override
`.wt.toml` is optional. Defaults: `base_branch = "main"`, `remote = "origin"`, `branch_prefix` = git username. Config is loaded from the main worktree root (not cwd). See `config.go` for all fields.

## External Dependencies

- **git** — required, called via `exec.Command`
- **gh** (GitHub CLI) — optional, enables PR status/safety checks
- **fzf** — optional, enables interactive picker in `wt switch`

## Go Dependencies

- `github.com/spf13/cobra` — CLI framework + shell completions
- `github.com/fatih/color` — terminal colors (respects NO_COLOR)
- `github.com/BurntSushi/toml` — config parsing
- `charm.land/bubbletea/v2` + `charm.land/lipgloss/v2` — TUI screens in `internal/tui/` (v2 API: `View()` returns `tea.View`, keys arrive as `tea.KeyPressMsg`)

## Build & Test

```sh
make build        # Build ./wt binary
make install      # go install to $GOPATH/bin
make test         # go test ./...
make lint         # golangci-lint
go vet ./...      # Static analysis
```

## Conventions

- One Cobra command per file in `internal/cmd/`
- New commands need a help icon in `commandIcons` (`root.go`); help styling lives in `usageTemplate` there. Pick emoji without a variation selector so columns stay aligned
- Commands should call `newContext()` first, then use `ctx.*` helpers
- User-facing errors: return `fmt.Errorf(...)` — Cobra prints them
- User-facing output: use `ui.Success()`, `ui.Error()`, `ui.Warn()`, `fmt.Println()`
- Agent call-to-action hints: use `ui.PrintCTA("wt next-cmd", ...)` — emits `cta: cmd1 | cmd2` only when stdout is non-TTY; no-ops in human terminal sessions
- Don't hardcode "staging", "main", or "origin" — use `ctx.Config.BaseBranch`, `ctx.Config.Remote`
- Git operations go through `internal/git/`, not raw `exec.Command`
- GitHub operations go through `internal/github/`, always check `IsAvailable()` first
- Interactive prompts use `ui.Confirm(message, defaultYes)` — defaultYes=true for safe operations (Y/n), false for destructive (y/N). Prompts that throw away work use `ui.ConfirmDiscard` instead (see "Discarding work needs --force")
- Parse `git status --porcelain` through `git.StatusPorcelainIn`, never through `Run`/`RunIn`: those trim output, which eats the leading space of the first status line. It passes `-z`, so paths with spaces or non-ASCII bytes come back unquoted
- A command that acts on the current worktree takes its root from `git.TopLevel()`, not `os.Getwd()`: the user may be in a subdirectory, or have come in through a symlink (git's paths are resolved; `$PWD` is not)
- `git.CurrentBranch` reports a detached HEAD as the string "HEAD" with no error. A command that pushes, renames or looks up a PR calls `git.BranchIn(dir)` instead: the branch under rebase mid-rebase, an error when HEAD is detached on purpose
- A worktree with no branch checked out is not always detached on purpose: git detaches HEAD for the length of a rebase. `git.RebaseStateIn(path)` says whether one is under way and which branch it is rebasing. `collectWorktreeInfos` uses it so the row keeps its branch and PR (`Rebasing` set); a truly detached row gets the `detachedBranch` placeholder, which `prBranches` keeps out of GitHub queries. Never start or abort a rebase in a worktree without checking it first, and don't delete the branch of a mid-rebase worktree: it still points at the pre-rebase commits
- State shared by all worktrees (the `wt switch -` target) goes in the common git dir; `git.SaveStateFile` writes to the current worktree's own git dir, which suits per-worktree state like the rebase stash marker
- A failed step exits non-zero even when earlier steps worked (rename's remote steps, a prune removal): say what was done and what is left, and don't roll back. Agents can't read a warning
- Run the binary by hand only with `CI=1` and a throwaway `HOME`: the update check calls api.github.com and wt writes caches under the real one
- Spinners draw nothing when stdout isn't a TTY; never print progress text that would leak into pipes
- Start a TUI screen with `runProgram` (`internal/tui/stderr.go`), never `tea.NewProgram(...).Run()`: on macOS a forked child can print libmalloc noise to fd 2 before Go redirects it, which lands on the screen
- TUI tests drive the model directly: `newDashModel(cfg)`, then `Update` with `tea.WindowSizeMsg` / `tea.KeyPressMsg`, and assert on `View().Content` (see `internal/tui/dash_test.go`)
- Auto-install uses `detectInstallCommand()` from `install.go` — update `knownLockfiles` there when adding new package managers

## Maintaining Documentation

When adding features, establishing new patterns, or making architectural decisions that future work should follow, update this file to reflect them. Examples: new conventions (e.g. how errors are displayed), new command files, new helpers in `internal/`, config fields, or external tool integrations. This file is the source of truth for how the codebase works — keep it accurate as things change.

Also keep the README updated when user-facing behavior changes — new commands, changed flags, new config options, updated installation steps, or revised usage examples.

## Distribution

- GoReleaser builds darwin/linux × amd64/arm64
- Homebrew formula auto-published to `mvwi/homebrew-tap` on tag push
- CI runs on push to main and PRs: test (ubuntu + macos), lint, build

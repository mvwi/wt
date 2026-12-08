```
                  █████
                 ▒▒███
 █████ ███ █████ ███████
▒▒███ ▒███▒▒███ ▒▒▒███▒
 ▒███ ▒███ ▒███   ▒███
 ▒▒███████████    ▒███ ███
  ▒▒████▒████     ▒▒█████
   ▒▒▒▒ ▒▒▒▒       ▒▒▒▒▒
```

*Worktrees without the irk thees.*

Git worktrees are the best way to work on multiple branches at the same time. No stashing, no context-switching, no waiting for dependencies to reinstall. Every branch gets its own directory, ready to go.

But the built-in commands make it hard to love them. Creating a worktree means juggling `git worktree add`, `git checkout -b`, and a path you have to remember. Switching between them means typing out full directory paths. Figuring out which ones still have open PRs, or which ones were merged three weeks ago and are just sitting there, means checking GitHub manually.

`wt` handles all of that. Create a worktree and branch in one command, or wrap an existing branch with `--from`. Switch without typing paths. Rebase and push with `wt submit`. PR status, CI checks, and code review show up right in your terminal, and when a PR merges, `wt prune` cleans everything up.

It's a thin layer over git. No special repo format, no lock-in. Your worktrees and branches are normal git. `wt` just makes them easier to manage. Remove it and everything still works.

Works without config. `wt list` pulls in PR status, CI, and code review from GitHub. Shell `cd` just works when you switch worktrees.

## How It Works

```sh
wt new sidebar-card       # Create worktree + branch
wt switch sidebar-card    # cd into it
wt init                   # Copy files, run commands from .wt.toml
# ...work on your feature...
wt submit                 # Rebase onto main + push (offers to watch PR)
wt list                   # See all worktrees with PR/CI/review status
# ...PR gets merged on GitHub...
wt prune                  # Clean up merged worktrees
```

## Use Cases

<details open>
<summary><b>Run multiple agent sessions in parallel</b></summary>

You want two agents working on different tasks at the same time. If they share a branch, they'll overwrite each other's files and fight over `git status`.

```sh
wt new auth-refactor --init    # Agent 1 gets its own worktree
wt new fix-pagination --init   # Agent 2 gets a separate one
```

Each agent works in complete isolation — its own directory, its own branch, its own node_modules. `--init` copies `.env` files, installs dependencies, and sets up AI config (`.claude`, `.cursorrules`) automatically. When they're done, push each independently, then `wt watch` for updates as CI runs.

</details>

<details>
<summary><b>Fix a bug without derailing your current work</b></summary>

You're deep in changes when you find an unrelated bug. The old way: stash your changes, make a new branch, fix the bug, switch back, pop the stash, and hope nothing broke (except your concentration). Or more likely, ignore it and tell yourself you'll fix it later.

```sh
wt new hotfix                  # New worktree from main — your feature branch is untouched
wt switch hotfix
# ...fix the bug...
wt submit                     # Rebase + push the fix
wt switch -                   # Back to your feature, exactly where you left off (or even better, farm this out to an agent to preserve your focus too)
```

Same thing works for addressing PR review comments on a different branch — `wt switch` to it, make the changes, `wt submit`, `wt switch -` back.

</details>

<details>
<summary><b>Move work you started on the wrong branch</b></summary>

You've been coding for 20 minutes before realizing you're on `main`. Or you started on `feature-a` but this really belongs in its own branch.

```sh
wt move new-feature            # Moves all uncommitted changes to another worktree
```

If the target doesn't exist, `wt move` offers to create it. The changes travel in a git stash, so they merge into the target's version of each file: symlinks, file modes, renames and deletions all arrive as they were. It asks before overwriting the target's own uncommitted changes to the same files. If the target's commits clash with yours, the files get conflict markers to resolve there, the stash is kept as a backup, and `wt move` exits 1. It refuses to move into or out of a worktree that is mid-rebase or mid-merge.

</details>

<details>
<summary><b>Set up a new worktree without the boilerplate</b></summary>

A new worktree is a bare directory. No `node_modules`, no `.env`, no generated files. Getting it into a working state means copying environment files, running the right install command, generating Prisma schemas, and setting up AI tool configs. Lots of manual effort relative to `git checkout -b`.

```sh
wt init                        # Auto-detects and handles everything
```

With zero configuration, `wt init` detects your package manager from lockfiles, copies `.env` files from main, copies AI config directories, and runs install with the right frozen-lockfile flags. Support out of the box for `pnpm`, `yarn`, `bun`, `npm`, `Go`, `Cargo`, `Bundler`, and `pip`. If you use Prisma, it finds your schema and generates. All of this is customizable in `.wt.toml` if the defaults aren't right.

</details>

<details>
<summary><b>Push and stop refreshing GitHub</b></summary>

You push your branch and alt-tab to GitHub, refreshing until CI goes green and reviewers approve. If a check fails, you might not notice for 10 minutes.

```sh
wt submit                     # Rebase onto main + push (never over commits you haven't had)
# "Watch PR status? [Y/n]"
wt watch                      # Live terminal dashboard, polls every 15s
```

`wt watch` shows CI checks and review status in a live-updating table. When everything resolves — or something fails — you get a desktop notification and a terminal bell. No more tab-switching.

</details>

## Install

**Homebrew:**
```sh
brew install mvwi/tap/wt
```

**Go:**
```sh
go install github.com/mvwi/wt/cmd/wt@latest
```

**Binary:** Download from [Releases](https://github.com/mvwi/wt/releases).

### Shell Setup

`wt` needs a thin shell wrapper so it can `cd` into worktrees for you. Add one line to your shell config:

**Fish** (`~/.config/fish/config.fish`):
```fish
wt init-shell fish | source
wt completion fish | source
```

**Bash** (`~/.bashrc`):
```bash
eval "$(wt init-shell bash)"
eval "$(wt completion bash)"
```

**Zsh** (`~/.zshrc`):
```zsh
eval "$(wt init-shell zsh)"
eval "$(wt completion zsh)"
```

## Commands

| Command | Aliases | Description |
|---------|---------|-------------|
| `wt` | | Show current worktree status (branch, sync, PR) |
| `wt new <name>` | `create` | Create worktree with feature branch |
| `wt init` | | Initialize worktree (auto-detects or uses config) |
| `wt list` | `ls` | Show all worktrees with PR status |
| `wt dash` | `dashboard` | Live worktree dashboard (TUI): a git graph of your branches over the table; `/` filters, `?` lists keys. Fetches the base branch every 2 minutes and fast-forwards a clean base worktree that is only behind its remote; the base row shows `⇣N` while it is behind |
| `wt switch [name]` | `sw`, `cd`, `checkout`, `co` | Switch to a worktree (fzf picker if no args, `-` for previous) |
| `wt rebase` | | Rebase current branch onto base branch (auto-installs deps if lockfile changed) |
| `wt submit` | | Rebase + push to remote |
| `wt move <name>` | `mv`, `teleport`, `tp` | Move uncommitted changes to another worktree |
| `wt close [name]` | `rm` | Close and clean up a worktree |
| `wt rename <name>` | `rn` | Rename worktree, branch, and remote |
| `wt prune` | | Clean up stale worktrees (merged/closed PRs) |
| `wt pull <branch> [name]` | | Pull a remote branch into a new worktree (`<remote>/<branch>` for another remote) |
| `wt pr <number>` | | Checkout a PR into a worktree |
| `wt open [name]` | | Open PR in browser |
| `wt watch [branch or PR]` | | Watch PR until mergeable or blocked |
| `wt edit [name]` | | Open a worktree in your editor |
| `wt prompt` | | Print a prompt segment for the current worktree (no network) |
| `wt skill` | | Print a SKILL.md that teaches AI agents to use wt |
| `wt feedback [message]` | | Open a GitHub issue for feedback |

Run `wt <command> --help` for detailed usage of any command.

Worktrees live next to the repo, in `../wt-<repo>/<name>`. `wt pr` works for PRs from forks too: they check out as `pr/<N>-<branch>`, and wt prints how to push back to the fork.

### Global flags

| Flag | Description |
|------|-------------|
| `--yes`, `-y` | Skip confirmation prompts (useful for scripts and agents). Never discards work: see `--force` |
| `-C <dir>` | Run as if started in `<dir>` |

### Notable command flags

| Flag | Commands | Description |
|------|----------|-------------|
| `--force`, `-f` | `close`, `move`, `submit` | Allow discarding uncommitted changes, unpushed commits or (`submit`) remote commits your branch never had. Without it, wt refuses (exit 1) when it can't ask |
| `--run "<cmd>"` | `new`, `pr`, `pull` | Run a command in the new worktree; wt exits with its code. E.g. `wt new fix-123 -i --run "claude 'fix issue 123'"` |
| `--edit`, `-e` | `new`, `pr`, `pull` | Open the new worktree in your editor |
| `--init`, `-i` | `new`, `pr`, `pull` | Run `wt init` after creating |
| `--output json` | `list`, `new`, `pr`, `pull`, `switch`, `close`, `submit` | Machine-readable output. Only JSON goes to stdout, and wt never prompts |
| `--dry-run` | `prune` | Preview what would be removed without removing anything |
| `--all` | `rebase` | Rebase all worktrees at once |
| `--merge` | `watch` | Auto-merge PR when ready |

`wt edit` picks `$WT_EDITOR`, then `$VISUAL`, then the first of `cursor`, `code`, `zed` on your PATH.

### When wt stops instead of guessing

- `wt submit` asks before it overwrites remote commits your branch never had, and without a terminal it refuses unless you pass `--force`. A remote branch that was deleted is pushed again.
- `wt rename` fetches the old remote branch first and refuses if it has commits you lack, or if the new remote name is taken. If it can't look up the PR it keeps the old remote branch and tells you the delete command. It refuses mid-rebase.
- `wt rebase` puts back its own stash, not the newest one, and exits 1 if it can't. It refuses a detached HEAD and an uncommitted merge, cherry-pick or revert; `--all` skips those worktrees.
- `wt close` and `wt prune` keep a branch that is a base branch, is mid-rebase, or gained commits after the check. A worktree git can't read (a broken index, a directory deleted by hand) needs `wt close --force`; `wt prune` skips it.
- `wt prune` exits 1 when a removal fails, and `--dry-run` changes nothing.
- `wt switch` with no name needs a terminal for the picker.
- A step that fails after earlier ones worked exits non-zero and says what is left to do.

### Prompt segment

`wt prompt` prints something like `login-form ⇡2 ⇣5 #123 ✓` for the current worktree, and nothing in the main checkout. It reads local git refs plus a PR/CI cache that `wt list`, `wt dash` and `wt watch` refresh, so it never touches the network.

Starship (`~/.config/starship.toml`):
```toml
[custom.wt]
command = "wt prompt"
when = true
format = "[$output]($style) "
```

Fish: add `echo -n (wt prompt)` to your `fish_prompt`.

## Configuration

All fields are optional. Config is layered: **defaults -> global -> repo**, each layer only overrides what it sets.

- **Global** (`~/.config/wt/config.toml`): applies to all repos
- **Repo** (`.wt.toml` in repo root): overrides global for that repo

<details>
<summary>Config reference and examples</summary>

```toml
# Base branch to create worktrees from and rebase onto.
# Default: "main". Common alternatives: "staging", "develop"
base_branch = "staging"

# Git remote name. Default: "origin"
remote = "origin"

# Prefix for new branch names: "<prefix>/<name>".
# Default: your git username's first name (e.g., "michael").
# Set to "" to disable prefixing entirely.
branch_prefix = "michael"

# Worktree directory naming.
# Default: nested layout "wt-<repo>/<name>" (e.g., "wt-myapp/sidebar").
# Set to override with flat layout: "<prefix><name>" (e.g., "wt-" → "wt-sidebar").
worktree_prefix = ""

# Days before a worktree with no open PR is flagged stale in `wt list`.
# Default: 7
stale_threshold = 14

# Auto-run install command after rebase when lockfile changes.
# Default: true
auto_install = false

# Treat the local base branch as the trunk, for landing branches on local
# main and pushing main later in batches. See "Local trunk" below.
# Default: false
local_base = true

[init]
# Files to copy from the main worktree (if missing in the new worktree).
# Without [init], auto-detected: .env, .env.local, .env.development, .env.test
copy_files = [".env", ".env.local"]

# Shell commands to run sequentially during init.
# Without [init], auto-detected from lockfile: pnpm/yarn/npm/go/cargo/bundler
commands = ["pnpm install", "npx prisma generate"]

# Directories cloned from the main worktree before commands run, using
# copy-on-write (APFS clonefile, or cp --reflink on Linux). A large
# node_modules clones in well under a second; install then only fixes the diff.
# Skipped with a note when the file system can't clone.
clone_dirs = ["node_modules"]

# Lines written into the worktree's env file (replaced if the key exists).
# Templates: {index} {port} {name} {branch} {repo}
env = { PORT = "{port}", COMPOSE_PROJECT_NAME = "{repo}-{name}" }
env_file = ".env"   # default
```

**Hooks** run shell commands at points in a worktree's life. They run without being asked for, so wt reads them only from your global config (`~/.config/wt/config.toml`), never from a repo's `.wt.toml`. Otherwise any repo you clone could run code on `wt new`. wt warns when it skips `[hooks]` in `.wt.toml`.

```toml
# ~/.config/wt/config.toml
[hooks]   # all repos
# Run via sh -c. A failing pre_close stops the close; post_* failures only warn.
post_new   = ["tmux new-window -d -c \"$WT_PATH\" -n \"$WT_NAME\""]  # cwd: new worktree (new, pr, pull)
post_close = []                                                      # cwd: main worktree

[repos.myapp.hooks]   # one repo
pre_close  = ["docker compose down"]                                 # cwd: worktree being closed
```

**Running worktrees side by side.** Each worktree gets a stable `WT_INDEX` (main is 0, others take the lowest free number; it survives renames and frees up on close). `WT_PORT` is `port_base + WT_INDEX`. Init commands and hooks get `WT_NAME`, `WT_PATH`, `WT_BRANCH`, `WT_MAIN`, `WT_REPO`, `WT_INDEX` and `WT_PORT`, so two dev servers or two docker stacks don't collide.

**Local trunk.** With `local_base = true`, wt treats local `main` (your `base_branch`) as the trunk instead of `origin/main`. Use it when you land branches on local main by fast-forward and push main yourself later, for example to save CI minutes.

- `wt new` and `wt move` branch from local main. `wt rebase` and `wt rebase --all` rebase onto it without fetching.
- `wt list`, `wt dash`, `wt switch`, `wt prompt` and bare `wt` count behind/ahead against local main.
- `wt list` shows how many commits local main is ahead of its remote (`main: 7 unpushed`, and `base.unpushed` in `--output json`). `wt prompt` adds `main⬆7`. The count uses the remote ref from your last fetch.
- `wt close`, `wt prune` and the dashboard treat commits on neither local main nor the branch's upstream as unlanded, and only `--force` discards them. A branch landed on local main closes without a prompt, and `wt prune` counts it as stale.
- `wt rebase` on main itself fetches and fast-forwards from the remote only when main is strictly behind. It never rebases or merges main. If main has diverged from its remote, it stops and tells you.
- `wt submit` refuses while local main has unpushed commits, since the PR would include them. Push main first.
- `wt pr`, `wt pull`, `wt watch`, `wt open` and `wt rename` work as usual; they deal with remote branches and PRs.

If a worktree has `.envrc`, `mise.toml`, `.mise.toml` or `.tool-versions`, wt reminds you to run `direnv allow` / `mise trust`. It never runs them for you.

### Global Config with Per-Repo Overrides

Set everything in `~/.config/wt/config.toml` so you don't need to commit config to repos:

```toml
# Defaults for all repos
base_branch = "main"

# Per-repo overrides (keyed by repo directory name)
[repos.platform]
base_branch = "staging"

[repos.legacy-app]
base_branch = "develop"
branch_prefix = "fix"
```

Precedence: **defaults -> global -> global per-repo -> .wt.toml**

A `.wt.toml` in a repo root always wins, but most users won't need one.

### Settings Reference

| Setting | Default | Effect |
|---------|---------|--------|
| `base_branch` | `"main"` | Branch used for `wt new`, `wt rebase`, `wt submit` |
| `remote` | `"origin"` | Remote for fetch/push operations |
| `branch_prefix` | git username | New branches: `<prefix>/<name>` |
| `worktree_prefix` | `"wt-<repo>/"` | Directory naming: nested `wt-<repo>/<name>` |
| `stale_threshold` | `7` | Days before worktree flagged stale in `wt list` |
| `auto_install` | `true` | Run install after rebase when lockfile changes |
| `port_base` | `3000` | `WT_PORT = port_base + WT_INDEX` |
| `init.copy_files` | `[]` | Files copied from main worktree if missing |
| `init.commands` | `[]` | Shell commands run during init |
| `init.clone_dirs` | `[]` | Directories cloned copy-on-write from the main worktree |
| `init.env` | `{}` | Key/template pairs written into `init.env_file` |
| `init.env_file` | `".env"` | File that `init.env` writes to |
| `hooks.post_new` | `[]` | Commands run after `new`, `pr`, `pull` (global config only) |
| `hooks.pre_close` | `[]` | Commands run before a worktree is removed (`close`, `prune`, dashboard close); failure aborts |
| `hooks.post_close` | `[]` | Commands run after a worktree is removed |

</details>

## AI Tools

`wt` works well with AI coding agents (Claude Code, Cursor, Aider, etc.) — agents with shell access can run `wt` commands directly.

- `wt skill` prints a SKILL.md built from the command tree, so it can't go stale. Install it for Claude Code with `mkdir -p ~/.claude/skills/wt && wt skill > ~/.claude/skills/wt/SKILL.md`
- One agent per worktree: `wt new fix-123 -i --run "claude 'fix issue 123'"`
- `--output json` on `list`, `new`, `pr`, `pull`, `switch`, `close` and `submit` prints only JSON to stdout and never prompts; a needed confirmation becomes an error
- `wt list --output toon` outputs token-efficient worktree and PR status (~50% fewer tokens than JSON)
- Commands emit `cta: cmd1 | cmd2` on stdout when piped (non-TTY), telling agents what to run next
- `-y` never discards work. `wt close` refuses to drop uncommitted changes or unpushed commits without `--force`, and `wt prune` skips worktrees that have either, so an agent can't lose work by accident. That holds for work that arrives late too: a commit or file that shows up after the check keeps its worktree or branch
- `wt init` auto-copies AI config (`.claude`, `.cursorrules`, `.cursor/rules`) to new worktrees

### LLM Instructions

Add the following to your AI tool's instructions file so it knows to use `wt` instead of raw git commands for worktree operations. Copy the block below into your `CLAUDE.md`, `.cursorrules`, `.github/copilot-instructions.md`, or equivalent:

<details open>
<summary>Copy-paste snippet</summary>

~~~markdown
## Worktree Management

This project uses `wt` (git worktree manager). Use `wt` commands instead of raw `git worktree` or `git checkout -b` commands.

Key commands:
- `wt new <name>` — create a new worktree + branch (add `--init` to install deps and copy env files)
- `wt switch <name>` — switch to another worktree (supports fuzzy matching)
- `wt list` — show all worktrees with PR, CI, and review status
- `wt rebase` — rebase current branch onto the base branch
- `wt submit` — rebase + push to remote
- `wt close [name]` — clean up a worktree when done
- `wt prune` — remove worktrees whose PRs were merged or closed

Use `wt submit` instead of `git push` — it rebases onto the base branch first, pushes only the current branch, and refuses to overwrite remote commits the branch never had. Use `wt rebase` instead of `git rebase` — it handles fetching and knows the configured base branch. Use `wt new <name> --init` to create fully set up worktrees with dependencies installed.

Run `wt <command> --help` for detailed usage of any command.
~~~

</details>

## Dependencies

- **git** (required)
- **gh** (GitHub CLI, optional): PR status in `wt list`, safety checks in `wt close`, remote rename in `wt rename`. Without it, `wt prune` falls back to branches merged into the base branch (it can't see squash merges)
- **fzf** (optional): interactive picker in `wt switch`

`wt` checks for new versions once daily and shows a notification when an update is available.

In a very large repo with no commit-graph, `wt list` runs slowly and prints a tip to write one: `git commit-graph write --reachable`.

## License

MIT

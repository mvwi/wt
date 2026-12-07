package git

import (
	"os"
	"slices"
	"strings"
)

// TopLevel returns the absolute path to the repository root.
func TopLevel() (string, error) {
	return Run("rev-parse", "--show-toplevel")
}

// GitDir returns the .git directory path (handles worktrees where .git is a file).
func GitDir() (string, error) {
	return Run("rev-parse", "--git-dir")
}

// Username returns the git user's first name, lowercased.
// e.g., "Michael Williams" → "michael"
func Username() (string, error) {
	name, err := Run("config", "user.name")
	if err != nil {
		return "", err
	}
	name = strings.ToLower(name)
	name = strings.ReplaceAll(name, " ", "-")
	parts := strings.SplitN(name, "-", 2)
	return parts[0], nil
}

// IsInsideWorkTree returns true if the current directory is inside a git repo.
func IsInsideWorkTree() bool {
	err := RunSilent("rev-parse", "--is-inside-work-tree")
	return err == nil
}

// IsInsideRepo returns true if the current directory is inside a git
// repository, bare or not.
func IsInsideRepo() bool {
	return RunSilent("rev-parse", "--git-dir") == nil
}

// IsBareRepo returns true if the current directory is inside a bare repository.
func IsBareRepo() bool {
	out, err := Run("rev-parse", "--is-bare-repository")
	return err == nil && out == "true"
}

// Fetch fetches a specific ref from a remote.
func Fetch(remote string, refs ...string) error {
	args := append([]string{"fetch", remote}, refs...)
	return RunSilent(args...)
}

// FetchAll fetches all refs from a remote.
func FetchAll(remote string) error {
	return RunSilent("fetch", remote)
}

// isDir returns true if the path exists and is a directory.
// HasCommitGraph reports whether the repo has a commit-graph file, which lets
// git count ahead/behind without opening every commit. A graph in an
// alternate object store is not seen.
func HasCommitGraph() bool {
	out, err := Run("rev-parse",
		"--git-path", "objects/info/commit-graph",
		"--git-path", "objects/info/commit-graphs/commit-graph-chain")
	if err != nil {
		return false
	}
	return slices.ContainsFunc(strings.Split(out, "\n"), fileExists)
}

func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// fileExists returns true if the path exists.
func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

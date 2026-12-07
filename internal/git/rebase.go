package git

import (
	"os"
	"path/filepath"
	"strings"
)

// Rebase runs `git rebase <onto>`, dropping git's hint noise.
func Rebase(onto string) error {
	return runQuiet(gitCmd("rebase", onto))
}

// RebaseIn runs rebase in a specific directory silently. Returns error on conflict.
func RebaseIn(dir, onto string) error {
	return RunSilentIn(dir, "rebase", onto)
}

// RebaseContinue continues an in-progress rebase and keeps each commit
// message as is. GIT_EDITOR beats core.editor, so set the env var.
func RebaseContinue() error {
	cmd := gitCmd("rebase", "--continue")
	cmd.Env = append(cmd.Env, "GIT_EDITOR=true")
	return runQuiet(cmd)
}

// RebaseAbort aborts an in-progress rebase.
func RebaseAbort() error {
	return RunPassthrough("rebase", "--abort")
}

// RebaseAbortIn aborts a rebase in a specific directory.
func RebaseAbortIn(dir string) {
	_ = RunSilentIn(dir, "rebase", "--abort")
}

// IsRebaseInProgress checks if a rebase is currently active.
func IsRebaseInProgress() (bool, error) {
	gitDir, err := GitDir()
	if err != nil {
		return false, err
	}
	return isDir(filepath.Join(gitDir, "rebase-merge")) || isDir(filepath.Join(gitDir, "rebase-apply")), nil
}

// MergeFF does a fast-forward merge.
func MergeFF(ref string) (string, error) {
	return Run("merge", "--ff-only", ref)
}

// MergeFFIn does a fast-forward merge in a specific directory.
func MergeFFIn(dir, ref string) error {
	return RunSilentIn(dir, "merge", "--ff-only", ref)
}

// PushForceWithLease pushes branch to remote with --force-with-lease. It
// names the branch because a bare push follows push.default, and "matching"
// would force every branch.
//
// The lease compares the remote with the tracking ref, which any fetch moves.
// With ifIncludes git also refuses unless the branch's reflog holds the
// tracking ref's commit: that is, unless the remote's commits were once part
// of this branch. Needs git 2.30; an older git fails the push.
func PushForceWithLease(remote, branch string, ifIncludes bool) error {
	args := []string{"push", "--force-with-lease"}
	if ifIncludes {
		args = append(args, "--force-if-includes")
	}
	return RunPassthrough(append(args, remote, branch)...)
}

// PushSetUpstream pushes and sets the upstream.
func PushSetUpstream(remote string) error {
	return RunPassthrough("push", "-u", remote, "HEAD")
}

// RebaseStateIn reports whether the worktree at dir is in the middle of a
// rebase, and which branch is being rebased ("" for a detached HEAD). Git
// detaches HEAD for the length of a rebase, so the branch is otherwise not
// readable from the worktree.
func RebaseStateIn(dir string) (inProgress bool, branch string) {
	out, err := RunIn(dir, "rev-parse", "--path-format=absolute",
		"--git-path", "rebase-merge", "--git-path", "rebase-apply")
	if err != nil {
		return false, ""
	}
	for stateDir := range strings.SplitSeq(out, "\n") {
		if !isDir(stateDir) {
			continue
		}
		name, _ := os.ReadFile(filepath.Join(stateDir, "head-name"))
		branch, _ = strings.CutPrefix(strings.TrimSpace(string(name)), "refs/heads/")
		if strings.Contains(branch, " ") { // "detached HEAD"
			branch = ""
		}
		return true, branch
	}
	return false, ""
}

// SaveStateFile writes the rebase state to a file in the git dir.
func SaveStateFile(name, content string) error {
	gitDir, err := GitDir()
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(gitDir, name), []byte(content), 0600)
}

// ReadStateFile reads a state file from the git dir.
func ReadStateFile(name string) (string, error) {
	gitDir, err := GitDir()
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(filepath.Join(gitDir, name))
	if err != nil {
		return "", err
	}
	return string(data), nil
}

// RemoveStateFile deletes a state file. Errors are ignored since
// leftover state files in .git/ are harmless.
func RemoveStateFile(name string) {
	gitDir, err := GitDir()
	if err != nil {
		return
	}
	_ = os.Remove(filepath.Join(gitDir, name))
}

// PotentialConflicts returns files modified on both HEAD and baseRef since they diverged.
// These files could potentially conflict during a rebase.
func PotentialConflicts(baseRef string) ([]string, error) {
	// Files changed on the base branch since divergence
	baseOut, err := Run("diff", "--name-only", "HEAD..."+baseRef)
	if err != nil {
		return nil, err
	}
	// Files changed on our branch since divergence
	oursOut, err := Run("diff", "--name-only", baseRef+"...HEAD")
	if err != nil {
		return nil, err
	}

	baseFiles := toSet(baseOut)
	var conflicts []string
	for line := range strings.SplitSeq(oursOut, "\n") {
		f := strings.TrimSpace(line)
		if f != "" && baseFiles[f] {
			conflicts = append(conflicts, f)
		}
	}
	return conflicts, nil
}

// toSet splits newline-delimited output into a set of non-empty strings.
func toSet(s string) map[string]bool {
	m := make(map[string]bool)
	for line := range strings.SplitSeq(s, "\n") {
		f := strings.TrimSpace(line)
		if f != "" {
			m[f] = true
		}
	}
	return m
}

// StateFileExists checks if a state file exists.
func StateFileExists(name string) bool {
	gitDir, err := GitDir()
	if err != nil {
		return false
	}
	return fileExists(filepath.Join(gitDir, name))
}

// DiffNameOnly returns filenames that changed between two refs.
func DiffNameOnly(ref1, ref2 string) ([]string, error) {
	return DiffNameOnlyIn("", ref1, ref2)
}

// DiffNameOnlyIn returns filenames that changed between two refs in a directory.
func DiffNameOnlyIn(dir, ref1, ref2 string) ([]string, error) {
	out, err := RunIn(dir, "diff", "--name-only", ref1, ref2)
	if err != nil {
		return nil, err
	}
	var files []string
	for line := range strings.SplitSeq(out, "\n") {
		f := strings.TrimSpace(line)
		if f != "" {
			files = append(files, f)
		}
	}
	return files, nil
}

// RevParseHead returns the current HEAD commit hash.
func RevParseHead() (string, error) {
	return Run("rev-parse", "HEAD")
}

// RevParseHeadIn returns the HEAD commit hash in a specific directory.
func RevParseHeadIn(dir string) (string, error) {
	return RunIn(dir, "rev-parse", "HEAD")
}

package git

import (
	"errors"
	"fmt"
	"strings"
)

// ErrStashGone is returned by StashRestore when the stash is no longer in
// the stash list: someone already popped or dropped it.
var ErrStashGone = errors.New("stash is no longer in the stash list")

// StashPush stashes uncommitted changes (including untracked files) with a
// message and returns the stash commit, "" when git found nothing to stash.
// The stash list is shared by every worktree, so callers must restore by
// this commit, never by position.
func StashPush(message string) (string, error) {
	before, _ := Run("rev-parse", "--verify", "--quiet", "refs/stash")
	if _, err := Run("stash", "push", "-u", "-m", message); err != nil {
		return "", err
	}
	after, _ := Run("rev-parse", "--verify", "--quiet", "refs/stash")
	if after == before {
		return "", nil
	}
	return after, nil
}

// StashRestore applies the stash commit made by StashPush and then drops
// that entry, wherever it now sits in the list. On failure the stash stays;
// the error carries git's stderr.
func StashRestore(stash string) error {
	if stashIndex(stash) < 0 {
		return ErrStashGone
	}
	// --index keeps staged changes staged. Git refuses it, before touching
	// the tree, when the staged part no longer applies; a plain apply then
	// still brings the changes back, unstaged.
	if _, err := Run("stash", "apply", "--index", stash); err != nil {
		if HasChanges() {
			return err
		}
		if _, err := Run("stash", "apply", stash); err != nil {
			return err
		}
	}
	if n := stashIndex(stash); n >= 0 {
		_ = RunSilent("stash", "drop", "-q", fmt.Sprintf("stash@{%d}", n))
	}
	return nil
}

// stashIndex is the position of a stash commit in the stash list, -1 if it
// is not there.
func stashIndex(stash string) int {
	out, err := Run("stash", "list", "--format=%H")
	if err != nil || out == "" {
		return -1
	}
	for i, sha := range strings.Split(out, "\n") {
		if sha == stash {
			return i
		}
	}
	return -1
}

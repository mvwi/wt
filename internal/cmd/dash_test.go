package cmd

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/mvwi/wt/internal/github"
)

// The dashboard refreshes git state every tick, but PR data only as often as
// the branch count allows, so GitHub quota per hour stays flat.
func TestDashPRsRefreshScalesWithBranches(t *testing.T) {
	var calls [][]string
	var fail error
	p := &dashPRs{fetch: func(branches []string) (open, merged, closed []github.PR, err error) {
		calls = append(calls, branches)
		for _, b := range branches {
			open = append(open, github.PR{Number: len(calls), HeadRefName: b})
		}
		return open, nil, nil, fail
	}}
	tick := func() { p.fetchedAt = p.fetchedAt.Add(-dashPRInterval) }

	t.Run("small workspace fetches on every tick", func(t *testing.T) {
		small := []string{"me/a", "me/b"}
		for range 3 {
			p.get(small)
			tick()
		}
		if len(calls) != 3 {
			t.Errorf("got %d fetches in 3 ticks, want 3", len(calls))
		}
		if p.age() != 0 {
			t.Errorf("age = %v, want 0 while PRs refresh with the table", p.age())
		}
	})

	many := make([]string, 200)
	for i := range many {
		many[i] = fmt.Sprintf("me/feature-branch-%03d", i)
	}
	interval := prRefreshInterval(many)
	if interval <= 5*dashPRInterval || interval > dashPRMaxInterval {
		t.Fatalf("interval for 200 branches = %v, want well above one tick and capped", interval)
	}

	t.Run("large workspace waits out its interval", func(t *testing.T) {
		calls = nil
		p.get(many) // due: the last fetch was a tick ago and covered other branches
		for range 5 {
			tick()
			p.get(many)
		}
		if len(calls) != 1 {
			t.Fatalf("got %d fetches in 5 ticks, want 1", len(calls))
		}
		if p.age() < 5*dashPRInterval {
			t.Errorf("age = %v, want at least 5 ticks", p.age())
		}

		p.fetchedAt = time.Now().Add(-interval)
		open, _, _ := p.get(many)
		if len(calls) != 2 || len(calls[1]) != len(many) {
			t.Fatalf("after the interval: got %d fetches, want a second full one", len(calls))
		}
		if pr := github.FindPRForBranch(open, many[0]); pr == nil || pr.Number != 2 {
			t.Errorf("data was not replaced by the second fetch: %+v", pr)
		}
	})

	t.Run("a new branch is looked up alone, at once", func(t *testing.T) {
		calls = nil
		held, _, _ := p.get(many)
		open, _, _ := p.get(append(many, "me/new"))
		if len(calls) != 1 || len(calls[0]) != 1 || calls[0][0] != "me/new" {
			t.Fatalf("got fetches %v, want one for me/new only", calls)
		}
		if github.FindPRForBranch(open, "me/new") == nil || github.FindPRForBranch(open, many[7]) == nil {
			t.Error("new branch's PR was not merged into the held data")
		}
		if len(held) != len(many) {
			t.Error("slice handed out earlier was modified")
		}
		p.get(append(many, "me/new"))
		if len(calls) != 1 {
			t.Error("the new branch was fetched again before the interval")
		}
	})

	t.Run("a failed refresh keeps the last good data", func(t *testing.T) {
		calls, fail = nil, errors.New("rate limited")
		p.fetchedAt = time.Now().Add(-interval)
		open, _, _ := p.get(many)
		if len(calls) != 1 {
			t.Fatalf("got %d fetches, want 1", len(calls))
		}
		if pr := github.FindPRForBranch(open, many[0]); pr == nil || pr.Number != 2 {
			t.Errorf("got %+v, want the PR from the last good fetch", pr)
		}
		p.get(many)
		if len(calls) != 1 {
			t.Error("a failed refresh must wait out the interval too, not retry every tick")
		}
	})
}

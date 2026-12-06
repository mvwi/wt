package tui

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"
)

func graphText(rows []graphRow) []string {
	var out []string
	for _, r := range rows {
		var b strings.Builder
		for _, c := range r.cells {
			b.WriteString(c.glyph)
		}
		out = append(out, strings.TrimRight(fmt.Sprintf("%-5s%s", r.label, b.String()), " "))
	}
	return out
}

var graphItems = []DashItem{
	{Path: "/r/wt", ShortName: "wt", IsBase: true},
	{Path: "/r/far", ShortName: "far", Behind: 3, Ahead: 2},
	{Path: "/r/near", ShortName: "near", Behind: 0, Ahead: 1},
	{Path: "/r/same", ShortName: "same", Behind: 3},
}

func TestBuildGraph(t *testing.T) {
	got := graphText(buildGraph(graphItems, math.MaxInt32, &graphItems[0]))
	want := []string{
		"wt   ●╌╌╌●", // commits between the fork and head that nothing forks from: dashed
		"near │   ╰─●",
		"far  ├─●─●", // "same" forks from the same commit, below
		"same ╰─○",
	}
	if !slices.Equal(got, want) {
		t.Errorf("graph:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// A branch too long for the width keeps at least one dot, so it never reads
// as "no commits", and counts the rest.
func TestBuildGraphLongBranch(t *testing.T) {
	items := []DashItem{{ShortName: "wt", IsBase: true}, {ShortName: "busy", Ahead: 30}}
	row := func(width int) string { return graphText(buildGraph(items, width, &items[0]))[1] }
	if got := row(16); got != "busy ╰─●─●─●─●─● +25" {
		t.Errorf("width 16: %q", got)
	}
	if got := row(4); got != "busy ╰─● +29" {
		t.Errorf("width 4: %q", got)
	}
}

func TestBuildGraphKeepsBaseNameWhenFiltered(t *testing.T) {
	base := DashItem{ShortName: "staging", IsBase: true}
	rows := buildGraph([]DashItem{{ShortName: "a", Behind: 1, Ahead: 1}}, math.MaxInt32, &base)
	if rows[0].label != "staging" {
		t.Errorf("main row label = %q, want staging", rows[0].label)
	}
}

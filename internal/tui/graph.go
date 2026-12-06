package tui

import (
	"cmp"
	"fmt"
	"slices"
)

// The dashboard's git graph: main runs left to right, oldest first, and each
// branch is a row that leaves main where it's based (Behind commits back from
// main's head), one dot per commit; its last dot takes its CI colour.

var laneColors = []string{"12", "13", "14", "11", "208", "141", "10", "75"}

const (
	mainColor = "250"
	graphStep = 4 // columns between commits on main that branches fork from
)

type graphCell struct {
	glyph string
	color string // 256-colour code; "" for a blank
}

type graphRow struct {
	path  string // the worktree on this row; "" for main when the base isn't listed
	label string
	color string
	cells []graphCell
}

// graphCIColor is a branch tip's colour: its open PR's CI state, or "" to keep the lane's.
func graphCIColor(it DashItem) string {
	if it.PR == nil || it.PR.State != "open" || it.PR.CI.Total == 0 {
		return ""
	}
	switch {
	case it.PR.CI.Fail > 0:
		return "9"
	case it.PR.CI.Pending > 0:
		return "11"
	}
	return "10"
}

// buildGraph lays out main and one row per branch. Branches nearest main's
// head go on top, so a fork line only ever passes rows that start to its
// right, and never crosses one. width is the columns the graph may use; a
// branch with more commits than fit ends in "+N". base names main's row; pass
// it even when a filter has left it out of items.
func buildGraph(items []DashItem, width int, base *DashItem) []graphRow {
	var lanes []DashItem
	for _, it := range items {
		if !it.IsBase {
			lanes = append(lanes, it)
		}
	}
	slices.SortStableFunc(lanes, func(a, b DashItem) int {
		return cmp.Or(cmp.Compare(a.Behind, b.Behind), cmp.Compare(a.ShortName, b.ShortName))
	})

	// Fork points, oldest (most behind) first; main's head is 0.
	forks := []int{0}
	for _, l := range lanes {
		if !slices.Contains(forks, l.Behind) {
			forks = append(forks, l.Behind)
		}
	}
	slices.SortFunc(forks, func(a, b int) int { return cmp.Compare(b, a) })
	col := func(p int) int { return slices.Index(forks, p) * graphStep }

	set := func(cells *[]graphCell, x int, c graphCell) {
		for len(*cells) <= x {
			*cells = append(*cells, graphCell{glyph: " "})
		}
		(*cells)[x] = c
	}

	var main []graphCell
	for i, p := range forks {
		set(&main, col(p), graphCell{"●", mainColor})
		if i+1 == len(forks) {
			break
		}
		next := forks[i+1]
		line := "─"
		if p-next > 1 { // commits in between that nothing forks from
			line = "╌"
		}
		for x := col(p) + 1; x < col(next); x++ {
			set(&main, x, graphCell{line, mainColor})
		}
	}
	top := graphRow{label: "main", color: mainColor, cells: main}
	if base != nil {
		top.path, top.label = base.Path, stripControl(base.ShortName)
	}
	rows := []graphRow{top}

	for l, it := range lanes {
		color := laneColors[l%len(laneColors)]
		x0 := col(it.Behind)
		var cells []graphCell
		set(&cells, x0, graphCell{"╰", color})
		x := x0 + 1
		room := width - x0 - 1 // after the fork glyph; each dot takes 2
		dots := it.Ahead
		if it.Ahead*2 > room {
			// As many as leave room for " +N", but always one, so it never reads as "no commits".
			dots = max(1, (room-5)/2)
		}
		for i := range max(dots, 1) {
			set(&cells, x, graphCell{"─", color})
			glyph, c := "○", color
			if dots > 0 {
				glyph = "●"
				if i == dots-1 {
					c = cmp.Or(graphCIColor(it), color)
				}
			}
			set(&cells, x+1, graphCell{glyph, c})
			x += 2
		}
		if it.Ahead > dots {
			set(&cells, x, graphCell{fmt.Sprintf(" +%d", it.Ahead-dots), "240"})
		}
		// The fork line up to main, through the rows above.
		for r := 1; r < len(rows); r++ {
			cs := &rows[r].cells
			switch {
			case x0 >= len(*cs) || (*cs)[x0].glyph == " ":
				set(cs, x0, graphCell{"│", color})
			case (*cs)[x0].glyph == "╰":
				(*cs)[x0].glyph = "├"
			}
		}
		rows = append(rows, graphRow{path: it.Path, label: stripControl(it.ShortName), color: color, cells: cells})
	}
	return rows
}

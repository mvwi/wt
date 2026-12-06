package tui

import (
	"fmt"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

// Change flashes: when a refresh changes a cell, its background lights up,
// holds, then fades out, so you see what moved without reading every row.

const (
	flashHold = 500 * time.Millisecond
	flashFade = time.Second
	flashTick = 50 * time.Millisecond
	fadeTo    = 0x1c1c1c
)

const (
	flashRed    = 0x7a1f26
	flashGreen  = 0x1f6a34
	flashYellow = 0x6a5a12
	flashBlue   = 0x1f417a
)

type dashFlash struct {
	color int // 0xrrggbb
	start time.Time
}

type flashTickMsg time.Time

func flashTickCmd() tea.Cmd {
	return tea.Tick(flashTick, func(t time.Time) tea.Msg { return flashTickMsg(t) })
}

// markChanges flashes the cells whose value changed between two refreshes.
func (m dashModel) markChanges(before, after []DashItem, now time.Time) {
	if m.flashes == nil { // a model not made by newDashModel
		return
	}
	old := map[string]DashItem{}
	for _, it := range before {
		old[it.Path] = it
	}
	mark := func(path, cell string, color int) {
		m.flashes[path+"|"+cell] = dashFlash{color: color, start: now}
	}
	for _, it := range after {
		prev, ok := old[it.Path]
		if !ok {
			mark(it.Path, "name", flashBlue)
			continue
		}
		if prev.DirtyCount != it.DirtyCount {
			mark(it.Path, "dirty", flashYellow)
		}
		// Falling behind happens to every row at once when the base moves: not news.
		if prev.Ahead != it.Ahead || it.Behind < prev.Behind {
			mark(it.Path, "sync", flashGreen)
		}
		// Ages grow on their own; one that drops means a new commit landed.
		if ageSeconds(it.Age) < ageSeconds(prev.Age) {
			mark(it.Path, "age", flashGreen)
		}
		a, b := prev.PR, it.PR
		if (a == nil) != (b == nil) || (a != nil && (a.State != b.State || a.Number != b.Number)) {
			mark(it.Path, "pr", flashBlue)
			continue
		}
		if a == nil {
			continue
		}
		if a.Review != b.Review {
			color := flashBlue
			switch {
			case b.Review.Changes > a.Review.Changes:
				color = flashRed
			case b.Review.Approved > a.Review.Approved:
				color = flashGreen
			}
			mark(it.Path, "review", color)
		}
		// Pending checks finishing move the meter; only a new failure or all-green flashes.
		allGreen := func(c DashCI) bool { return c.Total > 0 && c.Pass == c.Total }
		switch {
		case b.CI.Fail > a.CI.Fail:
			mark(it.Path, "ci", flashRed)
		case allGreen(b.CI) && !allGreen(a.CI):
			mark(it.Path, "ci", flashGreen)
		}
	}
}

// flashed gives s a cell's flash background, if it has one now.
func (m dashModel) flashed(path, cell, s string, now time.Time) string {
	f, ok := m.flashes[path+"|"+cell]
	if !ok {
		return s
	}
	t := now.Sub(f.start)
	if t >= flashHold+flashFade {
		return s
	}
	color := f.color
	if t > flashHold {
		color = mixRGB(f.color, fadeTo, easeOut(float64(t-flashHold)/float64(flashFade)))
	}
	return lipgloss.NewStyle().Background(lipgloss.Color(fmt.Sprintf("#%06x", color))).Render(s)
}

// pruneFlashes drops finished flashes and reports whether any are still running.
func (m dashModel) pruneFlashes(now time.Time) bool {
	for k, f := range m.flashes {
		if now.Sub(f.start) >= flashHold+flashFade {
			delete(m.flashes, k)
		}
	}
	return len(m.flashes) > 0
}

func easeOut(t float64) float64 { return 1 - (1-t)*(1-t)*(1-t) }

// mixRGB blends two 0xrrggbb colours, t of the way from a to b.
func mixRGB(a, b int, t float64) int {
	ch := func(shift int) int {
		x, y := float64((a>>shift)&0xff), float64((b>>shift)&0xff)
		return int(x+(y-x)*t+0.5) << shift
	}
	return ch(16) | ch(8) | ch(0)
}

// ageSeconds turns a relative age ("5m", "3d", "2mo") into seconds, for
// comparing; an unknown age counts as very old.
func ageSeconds(age string) int {
	units := map[string]int{"s": 1, "m": 60, "h": 3600, "d": 86400, "w": 604800, "mo": 2592000, "y": 31536000}
	n := 0
	i := 0
	for i < len(age) && age[i] >= '0' && age[i] <= '9' {
		n = n*10 + int(age[i]-'0')
		i++
	}
	u, ok := units[age[i:]]
	if i == 0 || !ok {
		return 1 << 40
	}
	return n * u
}

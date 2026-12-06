package tui

import (
	"fmt"
	"math"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// fitCell makes a table cell exactly width columns wide: the first of forms
// (longest first) that fits, or the last one cut to fit. A cell never pushes
// the columns after it out of line.
func fitCell(width int, forms ...string) string {
	for _, f := range forms {
		if lipgloss.Width(f) <= width {
			return padAnsi(f, width)
		}
	}
	if len(forms) == 0 {
		return strings.Repeat(" ", width)
	}
	return padAnsi(ansi.Truncate(forms[len(forms)-1], width, "…"), width)
}

// buildReviewForms gives the review cell longest first: a glyph per reviewer
// (✓✓✗◐), then counts (✗1 ✓2 ◐1), then counts run together (✗1✓2◐1).
// Changes requested lead the counted forms: if the cell is cut, that's what
// must still show.
func buildReviewForms(r DashReview) []string {
	type kind struct {
		n     int
		glyph string
		style lipgloss.Style
	}
	all := []kind{{r.Approved, "✓", dStyleGreen}, {r.Changes, "✗", dStyleRed}, {r.Pending, "◐", dStyleBlue}}
	var present, counted []kind
	for _, k := range all {
		if k.n > 0 {
			present = append(present, k)
		}
	}
	if len(present) == 0 {
		return []string{dStyleDim.Render("○")}
	}
	if r.Changes > 0 {
		counted = append(counted, all[1])
	}
	for _, k := range present {
		if k.glyph != "✗" {
			counted = append(counted, k)
		}
	}
	var glyphs, spaced, tight []string
	for _, k := range present {
		glyphs = append(glyphs, k.style.Render(strings.Repeat(k.glyph, k.n)))
	}
	for _, k := range counted {
		s := k.glyph
		if k.n > 1 {
			s += strconv.Itoa(k.n)
		}
		spaced = append(spaced, k.style.Render(s))
		tight = append(tight, k.style.Render(s))
	}
	return []string{strings.Join(glyphs, ""), strings.Join(spaced, " "), strings.Join(tight, "")}
}

var sparkLevels = []rune("▁▂▃▄▅▆▇█")

// sparkline draws commits per day as one bar each over a faint baseline,
// scaled to the busiest day; width columns, the newest day at the right.
func sparkline(values []int, width int, style lipgloss.Style) string {
	if len(values) > width {
		values = values[len(values)-width:]
	}
	top := 0
	for _, v := range values {
		top = max(top, v)
	}
	var b strings.Builder
	b.WriteString(dStyleFaint.Render(strings.Repeat("▁", width-len(values))))
	for _, v := range values {
		if v == 0 || top == 0 {
			b.WriteString(dStyleFaint.Render("▁"))
			continue
		}
		lvl := int(math.Round(float64(v) / float64(top) * float64(len(sparkLevels)-1)))
		b.WriteString(style.Render(string(sparkLevels[max(1, lvl)])))
	}
	return b.String()
}

var meterEighths = []string{"", "▏", "▎", "▍", "▌", "▋", "▊", "▉"}

// meterBar is a width-column bar filled to frac (0 to 1), in eighths of a cell.
func meterBar(frac float64, width int, style lipgloss.Style) string {
	frac = max(0, min(1, frac))
	eighths := int(math.Round(frac * float64(width*8)))
	full, part := eighths/8, eighths%8
	bar := strings.Repeat("█", full) + meterEighths[part]
	used := full
	if part > 0 {
		used++
	}
	return style.Render(bar) + dStyleFaint.Render(strings.Repeat("░", width-used))
}

// formatElapsed is how long a check has run: "42s", "3m05s".
func formatElapsed(d time.Duration) string {
	s := max(0, int(d.Seconds()))
	if s < 60 {
		return fmt.Sprintf("%ds", s)
	}
	return fmt.Sprintf("%dm%02ds", s/60, s%60)
}

// highlightMatch renders s in style with the first case-insensitive match of
// filter picked out.
func highlightMatch(s, filter string, style lipgloss.Style) string {
	lower := strings.ToLower(s)
	i := strings.Index(lower, strings.ToLower(filter))
	// Lowercasing can change a string's length; then indexes don't carry over.
	if filter == "" || i < 0 || len(lower) != len(s) {
		return style.Render(s)
	}
	j := min(len(s), i+len(strings.ToLower(filter)))
	return style.Render(s[:i]) + dStyleMatch.Render(s[i:j]) + style.Render(s[j:])
}

// safeURL reports whether u may go in a terminal hyperlink: http or https,
// printable ASCII only. A control byte (or a raw 0x80–0x9f byte, which some
// terminals read as one) could end the link's escape sequence early and
// smuggle in others. Check URLs come from whatever reports the status.
func safeURL(u string) bool {
	if u == "" {
		return false
	}
	for i := 0; i < len(u); i++ {
		if u[i] <= 0x20 || u[i] >= 0x7f {
			return false
		}
	}
	p, err := url.Parse(u)
	return err == nil && (p.Scheme == "https" || p.Scheme == "http") && p.Host != ""
}

// stripControl drops control characters, so text from outside can't send
// the terminal escape sequences.
func stripControl(s string) string {
	return strings.Map(func(r rune) rune {
		if isControl(r) {
			return -1
		}
		return r
	}, s)
}

func isControl(r rune) bool { return r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) }

// cleanBlock is stripControl for text that keeps its line breaks and tabs.
func cleanBlock(s string) string {
	return strings.Map(func(r rune) rune {
		if isControl(r) && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, s)
}

// Branch names, commit messages and PR text come from whoever wrote them;
// the clean* functions strip their control characters as they enter the
// dashboard, so none can draw escape sequences: links, images, colours.
// Paths stay as they are: they're keys, and git quotes control bytes in them.

func cleanItems(items []DashItem) []DashItem {
	out := slices.Clone(items)
	for i := range out {
		out[i].ShortName = stripControl(out[i].ShortName)
		out[i].Branch = stripControl(out[i].Branch)
	}
	return out
}

func cleanDetail(d DashDetail) DashDetail {
	d.PRTitle = stripControl(d.PRTitle)
	d.PRAuthor = stripControl(d.PRAuthor)
	d.PRBody = cleanBlock(d.PRBody)
	d.Commits = slices.Clone(d.Commits)
	for i := range d.Commits {
		d.Commits[i].Subject = stripControl(d.Commits[i].Subject)
	}
	d.Checks = slices.Clone(d.Checks)
	for i := range d.Checks {
		d.Checks[i].Name = stripControl(d.Checks[i].Name)
	}
	return d
}

func cleanCommitDetail(d DashCommitDetail) DashCommitDetail {
	d.Author = stripControl(d.Author)
	d.Subject = stripControl(d.Subject)
	d.Body = cleanBlock(d.Body)
	return d
}

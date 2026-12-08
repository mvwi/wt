package tui

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

func plain(s string) string { return ansi.Strip(s) }

// commitDash returns a dashboard with one worktree and one commit, focused on
// the commits pane, sized to width×height.
func commitDash(t *testing.T, body string, files int, width, height int) dashModel {
	t.Helper()
	noop := func(DashItem) (DashDetail, error) { return DashDetail{}, nil }
	noopCommit := func(string, string) (DashCommitDetail, error) { return DashCommitDetail{}, nil }
	m := newDashModel(DashConfig{
		Initial:           []DashItem{{Path: "/r/wt", ShortName: "wt", Branch: "feat/x", IsCurrent: true}},
		FetchDetail:       noop,
		FetchCommitDetail: noopCommit,
	})
	m.details["/r/wt"] = &dashDetailCache{data: DashDetail{
		Commits: []DashCommit{{Hash: "abc", Subject: "fix: thing", Age: "1m"}},
	}}
	cd := DashCommitDetail{Hash: "abc", Author: "me", Subject: "fix: thing", Body: body}
	for i := range files {
		cd.Files = append(cd.Files, DashCommitFile{Status: "M", Path: fmt.Sprintf("file%d.go", i), Adds: 1})
	}
	m.commitDetails["abc"] = &dashCommitDetailCache{data: cd}

	next, _ := m.Update(tea.WindowSizeMsg{Width: width, Height: height})
	next, _ = next.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	m = next.(dashModel)
	if m.focus != focusCommits {
		t.Fatal("tab did not focus the commits pane")
	}
	return m
}

func viewLines(m dashModel) []string {
	return strings.Split(plain(m.View().Content), "\n")
}

func TestDashCommitPanelFitsHeight(t *testing.T) {
	long := strings.Repeat("A long hard-wrapped commit body line that goes on.\n", 30)
	for _, h := range []int{18, 24, 40} {
		t.Run(fmt.Sprint(h), func(t *testing.T) {
			lines := viewLines(commitDash(t, long, 15, 80, h))
			if len(lines) > h {
				t.Fatalf("frame has %d lines, terminal has %d", len(lines), h)
			}
			if !strings.Contains(strings.Join(lines[:3], "\n"), "WORKTREES") {
				t.Errorf("worktree table clipped from the top:\n%s", strings.Join(lines, "\n"))
			}
			if !strings.Contains(lines[len(lines)-1], "esc back") {
				t.Errorf("footer missing, last line: %q", lines[len(lines)-1])
			}
		})
	}
}

func TestDashCommitPanelUncappedWhenRoomy(t *testing.T) {
	out := strings.Join(viewLines(commitDash(t, "Short body.", 2, 80, 60)), "\n")
	for _, want := range []string{"Short body.", "file0.go", "file1.go"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "…") || strings.Contains(out, "more") {
		t.Errorf("trimmed despite room:\n%s", out)
	}
}

func TestFitCommitPanel(t *testing.T) {
	n := func(k int, p string) []string {
		var s []string
		for i := range k {
			s = append(s, fmt.Sprintf("%s%d", p, i))
		}
		return s
	}
	tests := []struct {
		name                string
		body, files         int
		room                int
		wantBody, wantFiles int
		wantMore            string
	}{
		{"fits", 3, 2, 7, 3, 2, ""},
		{"trim body", 10, 2, 7, 3, 2, ""},
		{"drop body, keep files", 10, 4, 5, 0, 4, ""},
		{"trim files", 10, 10, 5, 0, 4, "+7 more"},
		{"only more line", 0, 5, 2, 0, 1, "+5 more"},
		{"no files, tiny room", 5, 0, 1, 0, 0, ""},
		{"no room", 5, 5, 0, 0, 0, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body, files := fitCommitPanel(n(tt.body, "b"), n(tt.files, "f"), tt.room)
			if len(body) != tt.wantBody || len(files) != tt.wantFiles {
				t.Fatalf("got %d body, %d files; want %d, %d", len(body), len(files), tt.wantBody, tt.wantFiles)
			}
			if tt.wantMore != "" && plain(files[len(files)-1]) != tt.wantMore {
				t.Errorf("last file row = %q, want %q", plain(files[len(files)-1]), tt.wantMore)
			}
			used := len(body) + len(files)
			if len(body) > 0 {
				used++
			}
			if len(files) > 0 {
				used++
			}
			if used > max(tt.room, 0) {
				t.Errorf("uses %d lines, room is %d", used, tt.room)
			}
		})
	}
}

func TestReflowBody(t *testing.T) {
	in := "The pin made GOTOOLCHAIN fall back to the\nminimum, so releases shipped old.\n\n- item one\n- item two\n  continued\n\nSigned-off-by: me\nRefs: #12"
	want := "The pin made GOTOOLCHAIN fall back to the minimum, so releases shipped old.\n\n- item one\n- item two\n  continued\n\nSigned-off-by: me\nRefs: #12"
	if got := reflowBody(in); got != want {
		t.Errorf("reflowBody:\n got %q\nwant %q", got, want)
	}
}

func TestDashKeys(t *testing.T) {
	m := commitDash(t, "", 0, 80, 30)

	next, _ := m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if next.(dashModel).focus != focusWorktrees {
		t.Error("esc did not return focus to worktrees")
	}

	next, _ = m.Update(tea.KeyPressMsg{Code: 's', Text: "s"})
	if got := next.(dashModel).switchTo; got != "/r/wt" {
		t.Errorf("s: switchTo = %q, want /r/wt", got)
	}

	_, cmd := m.Update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
	if cmd == nil {
		t.Fatal("ctrl+c returned no command")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Error("ctrl+c did not quit")
	}
}

func TestDashViewUsesAltScreen(t *testing.T) {
	if !commitDash(t, "", 0, 80, 30).View().AltScreen {
		t.Error("dashboard should render in the alt screen")
	}
}

func TestBuildChecksLineFailingFirst(t *testing.T) {
	checks := []DashCheck{
		{Name: "lint", State: "pass"},
		{Name: "build", State: "pass"},
		{Name: "e2e", State: "pending"},
		{Name: "unit", State: "fail"},
	}
	got := plain(buildChecksLine(checks, 20, time.Now()))
	if !strings.HasPrefix(got, "✗ unit · ◐ e2e") {
		t.Errorf("buildChecksLine = %q, want failing then pending first", got)
	}
	if checks[0].Name != "lint" {
		t.Errorf("buildChecksLine reordered the caller's slice")
	}
}

func TestLayoutFooterFitsWidth(t *testing.T) {
	m := dashModel{items: []DashItem{{Path: "/a", Branch: "feat"}}}
	for _, width := range []int{40, 60, 78, 120} {
		lines := layoutFooter(footerKeys(m), dStyleDim.Render("updated 3s ago"), width)
		joined := plain(strings.Join(lines, "\n"))
		for _, l := range lines {
			if w := lipgloss.Width(l); w > width {
				t.Errorf("width %d: line %q is %d wide", width, plain(l), w)
			}
		}
		for _, want := range []string{"q quit", "? help", "updated 3s ago"} {
			if !strings.Contains(joined, want) {
				t.Errorf("width %d: footer %q lacks %q", width, joined, want)
			}
		}
	}
}

func TestEnterWithoutCommitsShowsNote(t *testing.T) {
	m := dashModel{
		items:   []DashItem{{Path: "/a", Branch: "feat"}},
		details: map[string]*dashDetailCache{"/a": {}},
	}
	next, _ := m.handleWorktreesKey("enter")
	dm := next.(dashModel)
	if dm.focus != focusWorktrees || dm.flash == "" {
		t.Errorf("focus=%v flash=%q, want worktrees focus and a note", dm.focus, dm.flash)
	}
}

func TestHelpOverlayToggles(t *testing.T) {
	m := dashModel{items: []DashItem{{Path: "/a", Branch: "feat"}}}
	next, _ := m.Update(tea.KeyPressMsg{Code: '?', Text: "?"})
	dm := next.(dashModel)
	if !dm.showHelp || !strings.Contains(plain(dm.View().Content), "GLYPHS") {
		t.Fatalf("? did not open help")
	}
	next, _ = dm.Update(tea.KeyPressMsg{Code: 'x', Text: "x"})
	if next.(dashModel).showHelp {
		t.Errorf("any key should close help")
	}
}

// prDash is a dashboard of a base row and two branches, one with an open PR,
// sized to width×height.
func prDash(t *testing.T, width, height int) dashModel {
	t.Helper()
	m := newDashModel(DashConfig{Initial: []DashItem{
		{Path: "/r/main", ShortName: "wt", Branch: "main", IsBase: true},
		{Path: "/r/auth", ShortName: "auth-fix", Branch: "me/auth-fix", Age: "2h", Behind: 1, Ahead: 2, PR: &DashPR{
			Number: 7, URL: "https://example.test/pull/7", State: "open",
			Review: DashReview{Pending: 1}, CI: DashCI{Pass: 2, Pending: 2, Total: 4},
		}},
		{Path: "/r/search", ShortName: "search", Branch: "me/search", Age: "3d", Behind: 3, Ahead: 1},
	}})
	next, _ := m.Update(tea.WindowSizeMsg{Width: width, Height: height})
	return next.(dashModel)
}

func dashPress(t *testing.T, m dashModel, keys ...string) dashModel {
	t.Helper()
	for _, k := range keys {
		var msg tea.KeyPressMsg
		switch k {
		case "esc":
			msg = tea.KeyPressMsg{Code: tea.KeyEscape}
		case "enter":
			msg = tea.KeyPressMsg{Code: tea.KeyEnter}
		case "backspace":
			msg = tea.KeyPressMsg{Code: tea.KeyBackspace}
		default:
			r := []rune(k)[0]
			msg = tea.KeyPressMsg{Code: r, Text: k}
		}
		next, _ := m.Update(msg)
		m = next.(dashModel)
	}
	return m
}

func lineIndex(lines []string, re string) int {
	rx := regexp.MustCompile(re)
	return slices.IndexFunc(lines, rx.MatchString)
}

func TestDashGraphOverTable(t *testing.T) {
	m := prDash(t, 130, 30)
	lines := viewLines(m)
	head := lineIndex(lines, `head\s*$`)
	if head < 0 || !strings.Contains(lines[head], "●") {
		t.Fatalf("no main row in the graph:\n%s", strings.Join(lines, "\n"))
	}
	if lineIndex(lines[head:], `Name\s+Branch\s+Activity`) < 0 {
		t.Errorf("the table doesn't follow the graph")
	}
	// A click on a branch's graph row selects it; a second click switches.
	y := lineIndex(lines, `^\s+search\s+[│├╰]`)
	next, _ := m.Update(tea.MouseClickMsg{X: 4, Y: y, Button: tea.MouseLeft})
	m = next.(dashModel)
	if it, _ := m.current(); it.ShortName != "search" {
		t.Fatalf("click on the graph selected %q, want search", it.ShortName)
	}
	next, cmd := m.Update(tea.MouseClickMsg{X: 4, Y: y, Button: tea.MouseLeft})
	if next.(dashModel).switchTo != "/r/search" || cmd == nil {
		t.Errorf("double-click didn't switch")
	}
	// d hides the graph.
	m = dashPress(t, m, "d")
	if lineIndex(viewLines(m), `head\s*$`) >= 0 {
		t.Errorf("d left the graph up")
	}
}

func TestDashWheelMovesCursor(t *testing.T) {
	m := prDash(t, 130, 30)
	next, _ := m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelDown})
	if next.(dashModel).cursor != 1 {
		t.Errorf("wheel down: cursor %d, want 1", next.(dashModel).cursor)
	}
}

func TestDashFilter(t *testing.T) {
	m := dashPress(t, prDash(t, 130, 30), "/", "s", "e", "a")
	if !m.filtering || len(m.rows()) != 1 || m.rows()[0].ShortName != "search" {
		t.Fatalf("filter %q shows %d rows", m.filter, len(m.rows()))
	}
	m = dashPress(t, m, "enter")
	if m.filtering || !strings.Contains(strings.Join(viewLines(m), "\n"), "/sea  1 of 3") {
		t.Errorf("enter should keep the filter and say so in the title")
	}
	m = dashPress(t, m, "esc")
	if m.filter != "" || len(m.rows()) != 3 {
		t.Errorf("esc should clear the filter")
	}
	if it, _ := m.current(); it.ShortName != "search" {
		t.Errorf("clearing the filter moved the cursor to %q", it.ShortName)
	}
}

func TestDashCopyAndOpen(t *testing.T) {
	m := dashPress(t, prDash(t, 130, 30), "j")
	next, cmd := m.Update(tea.KeyPressMsg{Code: 'y', Text: "y"})
	if next.(dashModel).flash != "copied me/auth-fix" || cmd == nil {
		t.Errorf("y: flash %q", next.(dashModel).flash)
	}
	var opened string
	m.open = func(url string) error { opened = url; return nil }
	_, cmd = m.Update(tea.KeyPressMsg{Code: 'o', Text: "o"})
	if cmd == nil {
		t.Fatal("o returned no command")
	}
	cmd()
	if opened != "https://example.test/pull/7" {
		t.Errorf("o opened %q", opened)
	}
}

func TestReviewForms(t *testing.T) {
	got := buildReviewForms(DashReview{Approved: 7, Changes: 2, Pending: 4})
	for i := range got {
		got[i] = plain(got[i])
	}
	want := []string{"✓✓✓✓✓✓✓✗✗◐◐◐◐", "✗2 ✓7 ◐4", "✗2✓7◐4"}
	if !slices.Equal(got, want) {
		t.Errorf("review forms = %q, want %q", got, want)
	}
}

// A cell that overflows its column takes a shorter form or is cut; it never
// pushes the columns after it.
func TestDashCellsKeepColumnsAligned(t *testing.T) {
	m := newDashModel(DashConfig{Initial: []DashItem{
		{Path: "/r/a", ShortName: "a", PR: &DashPR{Number: 1, State: "open", CI: DashCI{Pass: 4, Total: 4}}},
		{Path: "/r/b", ShortName: "b", Behind: 1234, Ahead: 5678, DirtyCount: 123456, Unpushed: 19, PR: &DashPR{
			Number: 123456, State: "open", Review: DashReview{Approved: 12, Changes: 3, Pending: 15}, CI: DashCI{Pass: 120, Total: 120},
		}},
	}})
	m.showGraph = false
	next, _ := m.Update(tea.WindowSizeMsg{Width: 140, Height: 20})
	lines := viewLines(next.(dashModel))
	ok := lines[lineIndex(lines, `^\s+(▸ )?\s*a\s`)]
	row := lines[lineIndex(lines, `^\s+(▸ )?\s*b\s`)]
	col := func(l, cell string) int {
		before, _, found := strings.Cut(l, cell)
		if !found {
			t.Fatalf("no %q in %q", cell, l)
		}
		return lipgloss.Width(before)
	}
	if col(row, "✓ 120") != col(ok, "✓ 4") {
		t.Errorf("CI cells start at columns %d and %d:\n%s\n%s", col(row, "✓ 120"), col(ok, "✓ 4"), ok, row)
	}
	if strings.Contains(row, "⬆") || !strings.Contains(row, "✗3✓12◐15") {
		t.Errorf("want the short review form and no unpushed marker:\n%s", row)
	}
}

func TestDashLongListScrolls(t *testing.T) {
	var items []DashItem
	for i := range 20 {
		items = append(items, DashItem{Path: fmt.Sprint("/r/", i), ShortName: fmt.Sprint("wt-", i), Branch: fmt.Sprint("me/wt-", i), Age: "1d"})
	}
	m := newDashModel(DashConfig{Initial: items})
	m.showGraph = false
	next, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 24})
	m = next.(dashModel)
	if !strings.Contains(strings.Join(viewLines(m), "\n"), "↓") {
		t.Fatal("no ↓ more line")
	}
	for range 15 {
		m = dashPress(t, m, "j")
	}
	lines := viewLines(m)
	s := strings.Join(lines, "\n")
	if !strings.Contains(s, "wt-15") || !strings.Contains(s, "↑") || len(lines) > 24 || !strings.Contains(s, "q quit") {
		t.Errorf("cursor row, ↑ line or footer missing, or too tall (%d lines):\n%s", len(lines), s)
	}
}

func TestMarkChanges(t *testing.T) {
	m := newDashModel(DashConfig{})
	before := []DashItem{{Path: "/a", Age: "5m", Behind: 1, PR: &DashPR{State: "open", CI: DashCI{Pass: 1, Pending: 1, Total: 2}}}}
	after := []DashItem{{Path: "/a", Age: "6m", Behind: 2, PR: &DashPR{State: "open", CI: DashCI{Pass: 2, Total: 2}}}, {Path: "/b"}}
	m.markChanges(before, after, time.Now())
	var got []string
	for k := range m.flashes {
		got = append(got, k)
	}
	slices.Sort(got)
	// An older age and falling behind aren't news; going green and a new row are.
	if want := []string{"/a|ci", "/b|name"}; !slices.Equal(got, want) {
		t.Errorf("flashes = %v, want %v", got, want)
	}
	if m.pruneFlashes(time.Now().Add(2 * time.Second)) {
		t.Errorf("flashes outlived their fade")
	}
}

func TestSafeURL(t *testing.T) {
	for u, want := range map[string]bool{
		"https://github.com/o/r/pull/7":   true,
		"http://ci.example/run/1":         true,
		"":                                false,
		"javascript:alert(1)":             false,
		"file:///etc/passwd":              false,
		"https://x.test/\x1b]8;;evil\x07": false,
		"https://x.test/\x1b[2J":          false,
		"https://x.test/\x9b2J":           false, // a raw 8-bit CSI byte
		"https://x.test/é":                false, // not ASCII: no link
	} {
		if got := safeURL(u); got != want {
			t.Errorf("safeURL(%q) = %v, want %v", u, got, want)
		}
	}
	if got := stripControl("unit\x1b[31m\x07"); got != "unit[31m" {
		t.Errorf("stripControl = %q", got)
	}
}

func TestHighlightMatchOddCase(t *testing.T) {
	// "İ" grows when lowercased; highlighting must not slice past the end.
	if got := plain(highlightMatch("İİx", "x", dStylePlain)); got != "İİx" {
		t.Errorf("highlightMatch = %q", got)
	}
}

// Text from branches, commits and PRs can't reach the terminal with escape
// sequences in it: a commit subject could otherwise plant its own link.
func TestDashStripsControlFromOutsideText(t *testing.T) {
	evil := "x\x1b]8;;file:///etc/passwd\x1b\\y\u009b2J"
	m := newDashModel(DashConfig{
		Initial:     []DashItem{{Path: "/r/a", ShortName: "a" + evil, Branch: "me/" + evil}},
		FetchDetail: func(DashItem) (DashDetail, error) { return DashDetail{}, nil },
	})
	next, _ := m.Update(detailLoadedMsg{path: "/r/a", data: DashDetail{
		PRTitle: evil, PRBody: "line\n" + evil, Commits: []DashCommit{{Hash: "abc", Subject: evil}},
	}})
	m = next.(dashModel)
	next, _ = m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	m = next.(dashModel)
	if m.items[0].Branch != "me/"+evil {
		t.Errorf("the branch was rewritten; close and rebase would hand git the wrong name")
	}
	out := m.View().Content
	if strings.Contains(out, "file:///etc/passwd\x1b") || strings.Contains(out, "\u009b") {
		t.Errorf("control characters reached the screen:\n%q", out)
	}
	if d := m.details["/r/a"].data; d.PRBody != "line\nx]8;;file:///etc/passwd\\y2J" {
		t.Errorf("PRBody = %q: newlines should stay, control characters go", d.PRBody)
	}
}

func TestDashErrorsAndCopyStripControl(t *testing.T) {
	m := newDashModel(DashConfig{Initial: []DashItem{{Path: "/r/a", ShortName: "a", Branch: "me/a\u009b2J"}}})
	m.rebases["/r/a"] = &dashRebaseState{phase: "running"}
	next, _ := m.Update(dashRebaseDoneMsg{path: "/r/a", err: fmt.Errorf("conflict in x\x1b]8;;evil\x07")})
	m = next.(dashModel)
	if strings.ContainsAny(m.rebases["/r/a"].errMsg, "\x1b\x07") {
		t.Errorf("errMsg kept control characters: %q", m.rebases["/r/a"].errMsg)
	}
	next, cmd := m.Update(tea.KeyPressMsg{Code: 'y', Text: "y"})
	if cmd != nil || !strings.HasPrefix(next.(dashModel).flash, "won't copy") {
		t.Errorf("copied a branch with control characters: flash %q", next.(dashModel).flash)
	}
}

func TestStatusLineShowsPRAgeOnlyWhenSlower(t *testing.T) {
	m := newDashModel(DashConfig{})
	if got := plain(buildStatusLine(m)); strings.Contains(got, "PRs") {
		t.Errorf("no PRAge: got %q", got)
	}
	age := 20 * time.Second
	m = newDashModel(DashConfig{PRAge: func() time.Duration { return age }})
	if got := plain(buildStatusLine(m)); strings.Contains(got, "PRs") {
		t.Errorf("PR data under a minute old: got %q", got)
	}
	age = 3*time.Minute + 40*time.Second
	if got := plain(buildStatusLine(m)); !strings.HasSuffix(got, "· PRs 3m ago") {
		t.Errorf("got %q, want it to end with the PR age", got)
	}
	for _, width := range []int{40, 78} {
		for _, l := range layoutFooter(footerKeys(m), buildStatusLine(m), width) {
			if w := lipgloss.Width(l); w > width {
				t.Errorf("width %d: line %q is %d wide", width, plain(l), w)
			}
		}
	}
}

func TestLoadingWaveRunsOnlyWhileShown(t *testing.T) {
	m := prDash(t, 120, 30)
	it, _ := m.current()

	// A background refresh of the focused row shows no loading note: no ticker.
	m.detailLoading[it.Path] = true
	next, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m = next.(dashModel)
	if m.waving {
		t.Fatalf("a refresh with nothing on screen should not start the wave")
	}

	m.flash = loadingFlash
	next, cmd := m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m = next.(dashModel)
	if !m.waving || cmd == nil {
		t.Fatalf("a loading note should start the wave ticker")
	}
	before := m.wave()
	next, _ = m.Update(waveTickMsg{})
	m = next.(dashModel)
	if m.wave() == before || !strings.Contains(plain(m.View().Content), loadingFlash) {
		t.Errorf("tick should advance the wave and keep the note")
	}

	// Another row's detail arriving leaves the note; the focused row's clears it.
	next, _ = m.Update(detailLoadedMsg{path: "/elsewhere"})
	m = next.(dashModel)
	if m.flash != loadingFlash {
		t.Errorf("another row's detail cleared the note")
	}
	next, _ = m.Update(detailLoadedMsg{path: it.Path})
	next, cmd = next.(dashModel).Update(waveTickMsg{})
	m = next.(dashModel)
	if m.waving || cmd != nil || m.flash != "" {
		t.Errorf("wave should stop and the note clear once loading ends: waving=%v flash=%q", m.waving, m.flash)
	}
}

func TestBuildSyncBaseRow(t *testing.T) {
	if got := ansi.Strip(buildSync(DashItem{IsBase: true})); got != "—" {
		t.Errorf("base in sync with its remote = %q, want —", got)
	}
	if got := ansi.Strip(buildSync(DashItem{IsBase: true, Behind: 3})); got != "⇣3" {
		t.Errorf("base behind its remote = %q, want ⇣3", got)
	}
}

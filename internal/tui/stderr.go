package tui

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime/debug"

	tea "charm.land/bubbletea/v2"
	"golang.org/x/sys/unix"
)

// runProgram runs a screen with stderr kept off the terminal. Start every
// screen through it.
func runProgram(m tea.Model) (tea.Model, error) {
	logPath, restore := guardStderr()
	defer restore()

	final, err := tea.NewProgram(m).Run()
	if logPath != "" && errors.Is(err, tea.ErrProgramPanic) {
		err = fmt.Errorf("%w (stack trace in %s)", err, logPath)
	}
	return final, err
}

// guardStderr points fd 2 at /dev/null, and os.Stderr and crash traces at a log
// file, until restore is called. After macOS runs low on memory, libmalloc
// prints a MallocStackLogging line to fd 2 in every forked child, before Go has
// set up the child's own stderr. Those lines stay out of the log because the
// dashboard forks all day. On any failure stderr stays as it is and logPath is "".
func guardStderr() (logPath string, restore func()) {
	noop := func() {}

	dir, err := os.UserCacheDir()
	if err != nil {
		return "", noop
	}
	path := filepath.Join(dir, "wt", "tui.log")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", noop
	}
	log, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return "", noop
	}
	null, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		_ = log.Close()
		return "", noop
	}
	defer func() { _ = null.Close() }()

	saved, err := unix.FcntlInt(2, unix.F_DUPFD_CLOEXEC, 3)
	if err != nil {
		_ = log.Close()
		return "", noop
	}
	if err := unix.Dup2(int(null.Fd()), 2); err != nil {
		_ = unix.Close(saved)
		_ = log.Close()
		return "", noop
	}
	stderr := os.Stderr
	os.Stderr = log
	_ = debug.SetCrashOutput(log, debug.CrashOptions{})

	return path, func() {
		_ = debug.SetCrashOutput(nil, debug.CrashOptions{})
		os.Stderr = stderr
		_ = unix.Dup2(saved, 2)
		_ = unix.Close(saved)
		_ = log.Close()
	}
}

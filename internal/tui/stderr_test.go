package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

func TestGuardStderr(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, "cache"))

	// Stand in for the terminal on fd 2.
	term, err := os.Create(filepath.Join(home, "term"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = term.Close() }()
	orig, err := unix.Dup(2)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = unix.Dup2(orig, 2)
		_ = unix.Close(orig)
	}()
	if err := unix.Dup2(int(term.Fd()), 2); err != nil {
		t.Fatal(err)
	}

	logPath, restore := guardStderr()
	if logPath == "" {
		restore()
		t.Fatal("guard did not start")
	}
	_, _ = unix.Write(2, []byte("malloc noise\n"))
	fmt.Fprintln(os.Stderr, "panic trace")
	restore()
	fmt.Fprintln(os.Stderr, "after")

	for path, want := range map[string]string{
		term.Name(): "after\n",
		logPath:     "panic trace\n",
	} {
		got, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != want {
			t.Errorf("%s = %q, want %q", filepath.Base(path), got, want)
		}
	}
}

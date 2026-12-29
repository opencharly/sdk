package ospackage

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/opencharly/spec/hostenv"
	"github.com/opencharly/spec/spec"
)

// TestAPackageManagerThatFailsIsAnError: none of these says that the host has the packages, or that it lacks them.
func TestAPackageManagerThatFailsIsAnError(t *testing.T) {
	read := managers["pac"].read
	ended, end := context.WithCancel(t.Context())
	end()
	for name, c := range map[string]struct {
		ctx  context.Context
		m    manager
		want string
	}{
		"it is not there":            {t.Context(), manager{command: []string{"/nowhere/pacman"}, read: read}, "/nowhere/pacman"},
		"it complains":               {t.Context(), manager{command: []string{"/bin/sh", "-c", "echo no database >&2; exit 127"}, read: read}, "no database"},
		"it complains and warns":     {t.Context(), manager{command: []string{"/bin/sh", "-c", "echo warning: old >&2; echo error: no database >&2; echo bash; exit 127"}, read: read}, "no database"},
		"it is killed":               {t.Context(), manager{command: []string{"/bin/sh", "-c", "kill -9 $$"}, read: read}, "killed"},
		"it ends with an odd status": {t.Context(), manager{command: []string{"/bin/sh", "-c", "exit 3"}, read: read}, "status 3"},
		"nobody waits for it":        {ended, manager{command: []string{"/bin/sh", "-c", "exit 0"}, read: read}, context.Canceled.Error()},
	} {
		if lacks, err := c.m.lacks(c.ctx, nil); err == nil || !strings.Contains(err.Error(), c.want) || lacks != nil {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
	}
	short, stop := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer stop()
	if _, err := (manager{command: []string{"/bin/sh", "-c", "exec sleep 60"}, read: read}).lacks(short, nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("a call that ends while it is asked: %v", err)
	}
}

// TestAWarningIsNoFailure: pacman, on a host that never fetched an index, answers as it does on any other one.
func TestAWarningIsNoFailure(t *testing.T) {
	m := manager{command: []string{"/bin/sh", "-c", `echo "warning: database file for 'core' does not exist (use '-Sy' to download)" >&2; echo tree; exit 127`}, read: managers["pac"].read}
	if lacks, err := m.lacks(t.Context(), nil); err != nil || !lacks("tree") || lacks("bash") {
		t.Errorf("%v", err)
	}
}

// TestOnlyTheStatusOfAnAnswerIsAnAnswer: each package manager ends in its own way where it lacks a package.
func TestOnlyTheStatusOfAnAnswerIsAnAnswer(t *testing.T) {
	const lacksTwo = "no package provides a\nbash-5.3\nno package provides b\n"
	for _, c := range []struct {
		format, out string
		status      int
		ok          bool
		lacks, has  string
	}{
		{"pac", "", 0, true, "", "a"}, {"pac", "a\n", 127, true, "a", "b"}, {"pac", "a\n", 1, false, "", ""},
		{"deb", "installed\tmawk\tawk (= 1), x\nconfig-files\told\t\n", 0, true, "old", "awk"}, {"deb", "", 1, false, "", ""},
		{"rpm", lacksTwo, 2, true, "b", "bash"}, {"rpm", lacksTwo, 1, false, "", ""}, {"rpm", "", 1, false, "", ""},
	} {
		lacks, ok := managers[c.format].read(c.out, c.status)
		if ok != c.ok || ok && (c.lacks != "" && !lacks(c.lacks) || lacks(c.has)) {
			t.Errorf("%s, status %d, %q: %t", c.format, c.status, c.out, ok)
		}
	}
}

// TestWhatMissingAsks: a system whose package manager nobody knows is an error, also when nothing is asked for; a failure
// names the system; and no names are no question.
func TestWhatMissingAsks(t *testing.T) {
	host, err := hostenv.DetectHostDistro()
	if err != nil {
		t.Skip(err)
	}
	was := managers
	t.Cleanup(func() { managers = was })
	names := []spec.OsPackage{"bash"}
	managers = map[string]manager{host.FormatHint(): {command: []string{"/nowhere/pacman"}}}
	if missing, err := Missing(t.Context(), nil); err != nil || missing != nil {
		t.Errorf("no names: %v, %v", missing, err)
	}
	if missing, err := Missing(t.Context(), names); err == nil || !strings.Contains(err.Error(), host.ID) || missing != nil {
		t.Errorf("no package manager: %v, %v", missing, err)
	}
	managers = nil
	for _, names := range [][]spec.OsPackage{nil, names} {
		if missing, err := Missing(t.Context(), names); err == nil || !strings.Contains(err.Error(), "cannot be asked for") || missing != nil {
			t.Errorf("a system nobody knows, %v: %v, %v", names, missing, err)
		}
	}
}

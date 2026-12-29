// Package ospackage knows the package managers. It asks the one of this host which packages it has: a command reports
// what the plugins need and this host lacks, or installs it (D-STORE-9). And it says what a package repository is on a
// system (D-IR-1).
package ospackage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strings"

	"github.com/opencharly/spec/hostenv"
	"github.com/opencharly/spec/spec"
)

// Missing is those of names that no installed package of this host is or provides, in their order.
func Missing(ctx context.Context, names []spec.OsPackage) ([]spec.OsPackage, error) {
	host, err := hostenv.DetectHostDistro()
	if err != nil {
		return nil, err
	}
	m, ok := managers[host.FormatHint()]
	if !ok {
		return nil, fmt.Errorf("the packages of the system %q cannot be asked for", host.ID)
	}
	if len(names) == 0 {
		return nil, nil
	}
	lacks, err := m.lacks(ctx, names)
	if err != nil {
		return nil, fmt.Errorf("the packages of the system %q: %w", host.ID, err)
	}
	return slices.DeleteFunc(slices.Clone(names), func(name spec.OsPackage) bool { return !lacks(string(name)) }), nil
}

// manager is how a package manager is asked. It is named by its path, because a plugin has no PATH (D-PROTO-2).
type manager struct {
	command []string
	named   bool // it is asked about the names; without that it lists what the host has
	// read says of a name whether the host lacks it, from what the package manager printed and the status it ended with.
	read func(out string, status int) (lacks func(string) bool, ok bool)
}

// managers has the package manager of each package format.
var managers = map[string]manager{
	"pac": {[]string{"/usr/bin/pacman", "-T", "--"}, true, func(out string, status int) (func(string) bool, bool) {
		return in(strings.Fields(out)), status == 0 || status == 127 // 127: it lacks those it prints
	}},
	"deb": {[]string{"/usr/bin/dpkg-query", "-W", "-f", "${db:Status-Status}\t${Package}\t${Provides}\n"}, false, func(out string, status int) (func(string) bool, bool) {
		has := in(installedByDpkg(out))
		return func(name string) bool { return !has(name) }, status == 0
	}},
	"rpm": {[]string{"/usr/bin/rpm", "-q", "--whatprovides", "--"}, true, func(out string, status int) (func(string) bool, bool) {
		var lacks []string
		for line := range strings.Lines(out) {
			if name, ok := strings.CutPrefix(strings.TrimSpace(line), "no package provides "); ok {
				lacks = append(lacks, name)
			}
		}
		return in(lacks), status == len(lacks) // it ends with how many it lacks
	}},
}

// lacks runs the package manager, whose words are those of the C locale.
func (m manager) lacks(ctx context.Context, names []spec.OsPackage) (func(string) bool, error) {
	args := slices.Clone(m.command[1:])
	if m.named {
		for _, name := range names {
			args = append(args, string(name))
		}
	}
	cmd := exec.CommandContext(ctx, m.command[0], args...)
	cmd.Env = []string{"LC_ALL=C"}
	var said bytes.Buffer
	cmd.Stderr = &said
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	exit, ended := errors.AsType[*exec.ExitError](err)
	status := 0
	if ended && exit.Exited() && !complains(said.String()) {
		status = exit.ExitCode()
	} else if err != nil {
		return nil, fmt.Errorf("%s: %w: %s", m.command[0], err, bytes.TrimSpace(said.Bytes()))
	}
	lacks, ok := m.read(string(out), status)
	if !ok {
		return nil, fmt.Errorf("%s ended with status %d", m.command[0], status)
	}
	return lacks, nil
}

// complains is whether a package manager says more than warnings. A database that rpm cannot read has, by its answer,
// none of the packages. pacman warns on a host that never fetched an index, and does not need one to answer.
func complains(said string) bool {
	for line := range strings.Lines(said) {
		if !strings.HasPrefix(line, "warning: ") {
			return true
		}
	}
	return false
}

// installedByDpkg are the names of the installed packages and of what they provide.
func installedByDpkg(out string) []string {
	var names []string
	for line := range strings.Lines(out) {
		field := strings.Split(strings.TrimSuffix(line, "\n"), "\t")
		if len(field) != 3 || field[0] != "installed" {
			continue
		}
		names = append(names, field[1])
		for provided := range strings.SplitSeq(field[2], ",") { // `name` or `name (= version)`
			if name, _, _ := strings.Cut(strings.TrimSpace(provided), " "); name != "" {
				names = append(names, name)
			}
		}
	}
	return names
}

func in(names []string) func(string) bool {
	set := map[string]bool{}
	for _, name := range names {
		set[name] = true
	}
	return func(name string) bool { return set[name] }
}

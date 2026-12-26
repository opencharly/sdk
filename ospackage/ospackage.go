// Package ospackage asks the package manager of this host which packages it has. A command reports what the plugins need
// and this host lacks, or installs it (D-STORE-9).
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
	ask, ok := managers[host.FormatHint()]
	if !ok {
		return nil, fmt.Errorf("the packages of the system %q cannot be asked for", host.ID)
	}
	if len(names) == 0 {
		return nil, nil
	}
	lacks, err := ask(ctx, names)
	if err != nil {
		return nil, fmt.Errorf("the packages of the system %q: %w", host.ID, err)
	}
	return slices.DeleteFunc(slices.Clone(names), func(name spec.OsPackage) bool { return !lacks(string(name)) }), nil
}

// managers ask the package manager of each package format, and say of a name whether the host lacks it.
var managers = map[string]func(context.Context, []spec.OsPackage) (func(string) bool, error){
	"pac": func(ctx context.Context, names []spec.OsPackage) (func(string) bool, error) {
		out, status, err := ask(ctx, names, "/usr/bin/pacman", "-T", "--")
		if err == nil && status != 0 && status != 127 { // 127: it lacks those it prints
			err = fmt.Errorf("pacman ended with status %d", status)
		}
		return in(strings.Fields(out)), err
	},
	"deb": func(ctx context.Context, _ []spec.OsPackage) (func(string) bool, error) {
		out, status, err := ask(ctx, nil, "/usr/bin/dpkg-query", "-W", "-f", "${db:Status-Status}\t${Package}\t${Provides}\n")
		if err == nil && status != 0 {
			err = fmt.Errorf("dpkg-query ended with status %d", status)
		}
		has := in(installedByDpkg(out))
		return func(name string) bool { return !has(name) }, err
	},
	"rpm": func(ctx context.Context, names []spec.OsPackage) (func(string) bool, error) {
		out, status, err := ask(ctx, names, "/usr/bin/rpm", "-q", "--whatprovides", "--")
		var lacks []string
		for line := range strings.Lines(out) {
			if name, ok := strings.CutPrefix(strings.TrimSpace(line), "no package provides "); ok {
				lacks = append(lacks, name)
			}
		}
		if err == nil && status != len(lacks) { // it ends with how many it lacks
			err = fmt.Errorf("rpm ended with status %d", status)
		}
		return in(lacks), err
	},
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

// ask runs a package manager, whose words are those of the C locale, and gives what it prints and its status. It is named
// by its path, because a plugin has no PATH (D-PROTO-2).
func ask(ctx context.Context, names []spec.OsPackage, program string, args ...string) (string, int, error) {
	for _, name := range names {
		args = append(args, string(name))
	}
	cmd := exec.CommandContext(ctx, program, args...)
	cmd.Env = []string{"LC_ALL=C"}
	var said bytes.Buffer
	cmd.Stderr = &said
	out, err := cmd.Output()
	exit, ended := errors.AsType[*exec.ExitError](err)
	switch {
	case ctx.Err() != nil:
		return "", 0, ctx.Err()
	case ended && exit.Exited() && said.Len() == 0:
		return string(out), exit.ExitCode(), nil
	case err != nil:
		return "", 0, fmt.Errorf("%s: %w: %s", program, err, bytes.TrimSpace(said.Bytes()))
	}
	return string(out), 0, nil
}

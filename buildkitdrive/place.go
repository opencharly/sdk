package buildkitdrive

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strings"
)

// Place is where a plugin runs the daemon and its client. A plugin has an empty environment (D-PROTO-2), so it asks core
// for these directories (D-PROTO-24): the home of the user, and charly's cache and runtime root.
type Place struct{ Home, Cache, Runtime string }

// programDirs is where a host has its programs. rootlesskit looks for newuidmap there, and the daemon for runc.
var programDirs = []string{"/usr/local/bin", "/usr/local/sbin", "/usr/bin", "/usr/sbin", "/bin", "/sbin"}

// env is the environment of the daemon and its client. Without a USER the daemon takes itself for one of root, and puts
// a socket into /run.
func (p Place) env() ([]string, error) {
	account, err := user.Current()
	if err != nil {
		return nil, fmt.Errorf("buildkitdrive: %w", err)
	}
	return []string{"HOME=" + p.Home, "USER=" + account.Username, "PATH=" + strings.Join(programDirs, ":"), "XDG_RUNTIME_DIR=" + p.Runtime}, nil
}

func program(name string) (string, error) {
	for _, dir := range programDirs {
		at := filepath.Join(dir, name)
		if info, err := os.Stat(at); err == nil && info.Mode().IsRegular() && info.Mode()&0o111 != 0 {
			return at, nil
		}
	}
	return "", fmt.Errorf("buildkitdrive: this host has no program %s", name)
}

// Run is the Runner of the place.
func (p Place) Run(ctx context.Context, name string, args ...string) (string, error) {
	at, err := program(name)
	if err != nil {
		return "", err
	}
	env, err := p.env()
	if err != nil {
		return "", err
	}
	cmd := exec.CommandContext(ctx, at, args...)
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	if err != nil {
		return string(out), fmt.Errorf("%s: %w: %s", name, err, strings.TrimSpace(string(out)))
	}
	return string(out), nil
}

// StateRoot is the state root of the daemon of this place, on the disk of charly's cache.
func (p Place) StateRoot() string { return filepath.Join(p.Cache, DirName) }

// Ensure is Ensure for the daemon of this place.
func (p Place) Ensure(ctx context.Context, opts DaemonOptions) (*Daemon, error) {
	for _, dir := range []string{p.Home, p.Cache, p.Runtime} {
		if !filepath.IsAbs(dir) {
			return nil, errors.New("buildkitdrive: a place has an absolute home, cache and runtime directory")
		}
	}
	if err := os.MkdirAll(p.Runtime, 0o700); err != nil {
		return nil, fmt.Errorf("buildkitdrive: socket dir: %w", err)
	}
	if err := os.MkdirAll(p.StateRoot(), 0o755); err != nil {
		return nil, fmt.Errorf("buildkitdrive: state root: %w", err)
	}
	wrapper, err := program(RootlesskitBinary)
	if err != nil {
		return nil, err
	}
	env, err := p.env()
	if err != nil {
		return nil, err
	}
	return ensure(ctx, p, filepath.Join(p.Runtime, SocketName), p.StateRoot(), opts, func(ctx context.Context, logPath string, args []string) error {
		return launch(ctx, wrapper, env, logPath, args)
	})
}

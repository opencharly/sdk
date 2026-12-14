package deploykit

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"time"

	"go.yaml.in/yaml/v4"

	"github.com/opencharly/sdk/kit"
	"github.com/opencharly/spec/lock"
	"github.com/opencharly/spec/spec"
)

// volume_pull.go — the D-PULL-1 executor: filling a volume from its `pull:` list, in order,
// wherever an entry is not yet satisfied. A pull row is one arm of #PullAlt — a download, a
// tool's command, or a pinned source placed under a sub-path. Filling is no-clobber and
// serialized under the volume node's lock (D-VOL-4): a later configuration never overwrites a
// file that is already there, and the first writer fills while every other mount waits on the
// volume's readiness (D-LAW-5). `background: true` rows run after the volume exists, and the
// lock is held until they complete, so a reader never sees a half-filled volume.

// PullArm names the one arm a #Pull row carries (D-PULL-1).
type PullArm string

const (
	PullURL     PullArm = "url"
	PullCommand PullArm = "command"
	PullSource  PullArm = "source"
)

// pullArmFields returns the yaml field names the arm's generated struct carries besides its own arm
// key, read from spec.PullAlt's yaml tags. The accepted sibling set therefore tracks the schema's
// generated type with no second, hand-kept list (D-LAW-4).
func pullArmFields(arm PullArm) []string {
	alt := reflect.TypeOf(spec.PullAlt{})
	for i := 0; i < alt.NumField(); i++ {
		f := alt.Field(i)
		if yamlFieldName(f) != string(arm) {
			continue
		}
		var out []string
		for j := 0; j < f.Type.NumField(); j++ {
			name := yamlFieldName(f.Type.Field(j))
			if name != "" && name != string(arm) {
				out = append(out, name)
			}
		}
		return out
	}
	return nil
}

func yamlFieldName(f reflect.StructField) string {
	name, _, _ := strings.Cut(f.Tag.Get("yaml"), ",")
	return name
}

func pullArmField(arm PullArm, key string) bool {
	for _, f := range pullArmFields(arm) {
		if f == key {
			return true
		}
	}
	return false
}

// DecodePull decodes one authored #Pull row into the CUE-generated spec.PullAlt and names its arm.
// The authored row is FLAT (schema/default.cue #PullAlt, D-PULL-1): the arm key holds its value and
// the row's other keys are that arm's fields — `{url: "https://…", to: models, sha256: …}`. The
// generated Go type nests each arm under its own key (`PullAlt.Url.Url`), so this normalises the
// authored row into that shape, then applies the schema's defaults and enforces the closed arm and
// per-arm field sets at the boundary. The nested authored form `{url: {url: …}}` is not a #PullAlt
// row — the schema refuses it — so it is refused here too.
func DecodePull(p spec.Pull) (spec.PullAlt, PullArm, error) {
	if len(p) == 0 {
		return spec.PullAlt{}, "", fmt.Errorf("pull: the entry is empty")
	}
	var arm PullArm
	for key := range p {
		switch PullArm(key) {
		case PullURL, PullCommand, PullSource:
			if arm != "" && arm != PullArm(key) {
				return spec.PullAlt{}, "", fmt.Errorf("pull: the entry carries two arms (%s and %s)", arm, key)
			}
			arm = PullArm(key)
		}
	}
	if arm == "" {
		return spec.PullAlt{}, "", fmt.Errorf("pull: the entry carries no arm (want url, command or source)")
	}
	value, ok := p[string(arm)].(string)
	if !ok {
		return spec.PullAlt{}, "", fmt.Errorf("pull %s: the arm's value must be a string (the authored row is flat: {%s: <string>, …}); the nested {%s: {%s: …}} form is not a #PullAlt row", arm, arm, arm, arm)
	}
	fields := map[string]any{string(arm): value}
	for key, v := range p {
		if key == string(arm) {
			continue
		}
		if !pullArmField(arm, key) {
			return spec.PullAlt{}, "", fmt.Errorf("pull %s: unknown key %q (the %s arm carries %s)", arm, key, arm, strings.Join(pullArmFields(arm), ", "))
		}
		fields[key] = v
	}
	raw, err := yaml.Marshal(map[string]any{string(arm): fields})
	if err != nil {
		return spec.PullAlt{}, "", fmt.Errorf("pull: encode %s arm: %w", arm, err)
	}
	var alt spec.PullAlt
	if err := yaml.Unmarshal(raw, &alt); err != nil {
		return spec.PullAlt{}, "", fmt.Errorf("pull: decode %s arm: %w", arm, err)
	}
	switch arm {
	case PullURL:
		if alt.Url.Url == "" {
			return spec.PullAlt{}, "", fmt.Errorf("pull: the url arm names no url")
		}
		if err := validateRelPath(string(alt.Url.To)); err != nil {
			return spec.PullAlt{}, "", fmt.Errorf("pull url %q: to: %w", alt.Url.Url, err)
		}
		if alt.Url.Sha256 != "" && !isSHA256(string(alt.Url.Sha256)) {
			return spec.PullAlt{}, "", fmt.Errorf("pull url %q: sha256 %q is not 64 hex characters", alt.Url.Url, alt.Url.Sha256)
		}
	case PullCommand:
		if alt.Command.Command == "" {
			return spec.PullAlt{}, "", fmt.Errorf("pull: the command arm names no command")
		}
		if _, _, err := decodeGuard(alt.Command.Guard); err != nil {
			return spec.PullAlt{}, "", fmt.Errorf("pull command %q: %w", alt.Command.Command, err)
		}
		if alt.Command.Timeout == "" {
			alt.Command.Timeout = "60s" // #PullAlt's schema default
		}
		if d, err := time.ParseDuration(alt.Command.Timeout); err != nil || d <= 0 {
			return spec.PullAlt{}, "", fmt.Errorf("pull command %q: timeout %q is not a positive duration", alt.Command.Command, alt.Command.Timeout)
		}
	case PullSource:
		if alt.Source.Source == "" {
			return spec.PullAlt{}, "", fmt.Errorf("pull: the source arm names no source")
		}
		if err := validateRelPath(string(alt.Source.To)); err != nil {
			return spec.PullAlt{}, "", fmt.Errorf("pull source %q: to: %w", alt.Source.Source, err)
		}
	}
	return alt, arm, nil
}

// PullStore is a volume that is not a host directory: the rows write into a staging directory,
// VolumeRoot, and the store moves what they write into the volume.
type PullStore interface {
	// Prepare readies the staging directory; it is called once, under the volume node lock.
	Prepare() error
	// Holds reports whether the volume holds rel, a path relative to it.
	Holds(ctx context.Context, rel string) (bool, error)
	// Commit moves the staged files into the volume, never replacing one. It is called under the
	// volume node lock, after each synchronous row and once after the background rows.
	Commit(ctx context.Context) error
}

// PullEnv is the host/venue seam the executor drives. The zero value for a seam means "not
// wired": an entry that needs it fails loudly rather than silently skipping its fill.
type PullEnv struct {
	// VolumeRoot is the host directory the rows write: the volume's content, or with a Store its
	// staging directory.
	VolumeRoot string
	// Store is nil when VolumeRoot is the volume itself.
	Store PullStore
	// MountPath is the mount point's guest path, used to evaluate a guard's `creates:` path.
	MountPath string
	// LockRoot is the state root the volume node lock lives under.
	LockRoot string
	// LockWait bounds the wait for the volume node lock; zero uses the shared lock's default.
	LockWait time.Duration
	// Fetch opens a pull URL. nil uses FetchURL (http/https/file).
	Fetch func(ctx context.Context, rawURL, secret string) (io.ReadCloser, error)
	// ResolveSecret resolves a url arm's `secret:` to its credential value.
	ResolveSecret func(name string) (string, error)
	// RunCommand runs a command arm (and an `unless:` guard) in the venue. runAs is the row's
	// optional `run_as:`; the caller applies it.
	RunCommand func(ctx context.Context, command, runAs string) (stdout, stderr string, exit int, err error)
	// WaitService is the declared readiness condition for a command's `after:` names.
	WaitService func(ctx context.Context, service string) error
	// ResolveSource maps a source arm's ref to a local path. nil uses LocalSourceResolver.
	ResolveSource func(ctx context.Context, ref string) (string, error)
	// Logf reports a skip or a fill; nil is silent.
	Logf func(format string, args ...any)
}

// VolumePullRequest is one volume's fill.
type VolumePullRequest struct {
	// VolumeName is the realized volume name (D-VOL-3), which keys the node lock.
	VolumeName string
	// Entries are the authored pull rows, in order.
	Entries []spec.Pull
	// Env is the host/venue seam.
	Env PullEnv
}

// VolumePullRun is the handle to a fill. Wait is the volume's readiness condition when
// background rows are in flight: it returns when every background row completed, and the
// volume node lock is held until then.
type VolumePullRun struct {
	done chan struct{}
	mu   sync.Mutex
	errs []error
}

// Wait blocks until every background row completed, or the context ends. It returns the first
// background failure after all of them finished.
func (r *VolumePullRun) Wait(ctx context.Context) error {
	if r == nil {
		return nil
	}
	select {
	case <-r.done:
	case <-ctx.Done():
		return ctx.Err()
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return errors.Join(r.errs...)
}

func (r *VolumePullRun) record(err error) {
	if err == nil {
		return
	}
	r.mu.Lock()
	r.errs = append(r.errs, err)
	r.mu.Unlock()
}

// RunVolumePull fills a volume from its pull rows (D-PULL-1). It decodes every row first, then
// takes the volume node lock, runs the synchronous rows in order, and launches the background
// rows after the volume exists. The returned run is never nil when the lock was taken, so a
// caller can wait for background completion even after a synchronous failure.
func RunVolumePull(ctx context.Context, req VolumePullRequest) (*VolumePullRun, error) {
	if req.VolumeName == "" {
		return nil, fmt.Errorf("volume pull: the realized volume name is empty")
	}
	if req.Env.VolumeRoot == "" {
		return nil, fmt.Errorf("volume pull %q: VolumeRoot is empty", req.VolumeName)
	}
	if req.Env.LockRoot == "" {
		return nil, fmt.Errorf("volume pull %q: LockRoot is empty", req.VolumeName)
	}
	if req.Env.Fetch == nil {
		req.Env.Fetch = FetchURL
	}
	if req.Env.ResolveSource == nil {
		req.Env.ResolveSource = LocalSourceResolver
	}
	if req.Env.Logf == nil {
		req.Env.Logf = func(string, ...any) {}
	}

	type decoded struct {
		alt spec.PullAlt
		arm PullArm
	}
	entries := make([]decoded, 0, len(req.Entries))
	for _, p := range req.Entries {
		alt, arm, err := DecodePull(p)
		if err != nil {
			return nil, err
		}
		entries = append(entries, decoded{alt: alt, arm: arm})
	}

	lockPath := filepath.Join(req.Env.LockRoot, "volume", kit.SanitizeDeployName(req.VolumeName)+".lock")
	var release func() error
	var err error
	if req.Env.LockWait > 0 {
		release, err = lock.AcquireFileLockWithin(lockPath, true, req.Env.LockWait)
	} else {
		release, err = lock.AcquireFileLock(lockPath, true)
	}
	if err != nil {
		return nil, fmt.Errorf("volume pull %q: volume node lock: %w", req.VolumeName, err)
	}

	run := &VolumePullRun{done: make(chan struct{})}
	exec := &pullExecutor{env: req.Env}
	if req.Env.Store != nil {
		if err := req.Env.Store.Prepare(); err != nil {
			return nil, errors.Join(fmt.Errorf("volume pull %q: %w", req.VolumeName, err), release())
		}
	}

	var background []decoded
	var syncErr error
	for _, e := range entries {
		if e.arm == PullCommand && e.alt.Command.Background {
			background = append(background, e)
			continue
		}
		if err := exec.runEntry(ctx, e.alt, e.arm); err != nil {
			syncErr = err
			break
		}
		if err := exec.commit(ctx); err != nil {
			syncErr = fmt.Errorf("volume pull %q: %w", req.VolumeName, err)
			break
		}
	}
	// ready releases the lock and reports the run complete.
	ready := func() {
		_ = release()
		close(run.done)
	}
	if syncErr != nil || len(background) == 0 {
		// After a failure the volume is not ready, so the deferred rows do not start.
		ready()
		return run, syncErr
	}

	var wg sync.WaitGroup
	for _, e := range background {
		wg.Add(1)
		go func(e decoded) {
			defer wg.Done()
			run.record(exec.runEntry(ctx, e.alt, e.arm))
		}(e)
	}
	go func() {
		defer ready()
		wg.Wait()
		run.record(exec.commit(ctx))
	}()
	return run, nil
}

// commit moves what the rows wrote into the volume.
func (e *pullExecutor) commit(ctx context.Context) error {
	if e.env.Store == nil {
		return nil
	}
	return e.env.Store.Commit(ctx)
}

// inVolume names dest, a path under VolumeRoot, as the reader knows it: the host path, or with a
// Store the path inside the volume.
func (e *pullExecutor) inVolume(dest string) string {
	if e.env.Store == nil {
		return dest
	}
	rel, err := filepath.Rel(e.env.VolumeRoot, dest)
	if err != nil {
		return dest
	}
	return filepath.ToSlash(rel)
}

// holds reports whether the volume holds the file a row would write at dest, a path under
// VolumeRoot.
func (e *pullExecutor) holds(ctx context.Context, dest string) (bool, error) {
	if e.env.Store == nil {
		return fileExists(dest)
	}
	rel, err := filepath.Rel(e.env.VolumeRoot, dest)
	if err != nil {
		return false, err
	}
	return e.env.Store.Holds(ctx, filepath.ToSlash(rel))
}

// pullExecutor holds the normalized seam.
type pullExecutor struct {
	env PullEnv
}

func (e *pullExecutor) runEntry(ctx context.Context, alt spec.PullAlt, arm PullArm) error {
	switch arm {
	case PullURL:
		return e.pullURL(ctx, alt)
	case PullSource:
		return e.pullSource(ctx, alt)
	case PullCommand:
		return e.pullCommand(ctx, alt)
	}
	return fmt.Errorf("volume pull: unknown arm %q", arm)
}

func (e *pullExecutor) pullURL(ctx context.Context, alt spec.PullAlt) error {
	rawURL := string(alt.Url.Url)
	secret := ""
	if alt.Url.Secret != "" {
		if e.env.ResolveSecret == nil {
			return fmt.Errorf("pull url %q names secret %q but no ResolveSecret is wired", rawURL, alt.Url.Secret)
		}
		val, err := e.env.ResolveSecret(string(alt.Url.Secret))
		if err != nil {
			return fmt.Errorf("pull url %q: resolve secret %q: %w", rawURL, alt.Url.Secret, err)
		}
		secret = val
	}
	if alt.Url.Extract {
		dir, err := e.extractTarget(string(alt.Url.To))
		if err != nil {
			return fmt.Errorf("pull url %q: %w", rawURL, err)
		}
		body, err := e.env.Fetch(ctx, rawURL, secret)
		if err != nil {
			return fmt.Errorf("pull url %q: %w", rawURL, err)
		}
		defer func() { _ = body.Close() }()
		return e.extractURL(body, rawURL, dir, string(alt.Url.Sha256))
	}
	dest, err := e.fileTarget(rawURL, string(alt.Url.To))
	if err != nil {
		return fmt.Errorf("pull url %q: %w", rawURL, err)
	}
	if exists, err := e.holds(ctx, dest); err != nil {
		return err
	} else if exists {
		e.env.Logf("pull url %s: %s is already present, skipped", rawURL, e.inVolume(dest))
		return nil
	}
	body, err := e.env.Fetch(ctx, rawURL, secret)
	if err != nil {
		return fmt.Errorf("pull url %q: %w", rawURL, err)
	}
	defer func() { _ = body.Close() }()
	return placeReader(body, dest, string(alt.Url.Sha256))
}

func (e *pullExecutor) pullSource(ctx context.Context, alt spec.PullAlt) error {
	ref := string(alt.Source.Source)
	src, err := e.env.ResolveSource(ctx, ref)
	if err != nil {
		return fmt.Errorf("pull source %q: %w", ref, err)
	}
	info, err := os.Stat(src)
	if err != nil {
		return fmt.Errorf("pull source %q: %w", ref, err)
	}
	to := string(alt.Source.To)
	if info.IsDir() {
		dest := e.env.VolumeRoot
		if to != "" {
			dest, err = resolveRelPath(e.env.VolumeRoot, to)
			if err != nil {
				return fmt.Errorf("pull source %q: %w", ref, err)
			}
		}
		n, err := copyTreeNoClobber(src, dest)
		if err != nil {
			return fmt.Errorf("pull source %q: %w", ref, err)
		}
		e.env.Logf("pull source %s: %d file(s) added under %s", ref, n, dest)
		return nil
	}
	var dest string
	if to != "" {
		dest, err = resolveRelPath(e.env.VolumeRoot, to)
		if err != nil {
			return fmt.Errorf("pull source %q: %w", ref, err)
		}
	} else {
		dest = filepath.Join(e.env.VolumeRoot, filepath.Base(src))
	}
	added, err := copyFileNoClobber(src, dest, info.Mode().Perm())
	if err != nil {
		return fmt.Errorf("pull source %q: %w", ref, err)
	}
	if !added {
		e.env.Logf("pull source %s: %s is already present, skipped", ref, dest)
	}
	return nil
}

func (e *pullExecutor) pullCommand(ctx context.Context, alt spec.PullAlt) error {
	creates, unless, err := decodeGuard(alt.Command.Guard)
	if err != nil {
		return fmt.Errorf("pull command %q: %w", alt.Command.Command, err)
	}
	timeout, err := time.ParseDuration(alt.Command.Timeout)
	if err != nil {
		return fmt.Errorf("pull command %q: timeout %q: %w", alt.Command.Command, alt.Command.Timeout, err)
	}
	cmdCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	if creates != "" {
		guest, err := hostPathForGuest(e.env.VolumeRoot, e.env.MountPath, creates)
		if err != nil {
			return err
		}
		if exists, err := e.holds(cmdCtx, guest); err != nil {
			return err
		} else if exists {
			e.env.Logf("pull command %q: guard creates %s holds, skipped", alt.Command.Command, creates)
			return nil
		}
	}
	if unless != "" {
		_, _, exit, err := e.runCommand(cmdCtx, unless, string(alt.Command.Run_as))
		if err != nil {
			return fmt.Errorf("pull command %q: unless %q: %w", alt.Command.Command, unless, err)
		}
		if exit == 0 {
			e.env.Logf("pull command %q: guard unless %q holds, skipped", alt.Command.Command, unless)
			return nil
		}
	}
	for _, svc := range alt.Command.After {
		if e.env.WaitService == nil {
			return fmt.Errorf("pull command %q waits after %q but no WaitService is wired", alt.Command.Command, svc)
		}
		if err := e.env.WaitService(cmdCtx, string(svc)); err != nil {
			return fmt.Errorf("pull command %q: wait for service %q: %w", alt.Command.Command, svc, err)
		}
	}
	stdout, stderr, exit, err := e.runCommand(cmdCtx, string(alt.Command.Command), string(alt.Command.Run_as))
	if err != nil {
		return fmt.Errorf("pull command %q: %w", alt.Command.Command, err)
	}
	if exit != 0 {
		if detail := strings.TrimSpace(stderr); detail != "" {
			return fmt.Errorf("pull command %q exited %d: %s", alt.Command.Command, exit, detail)
		}
		if detail := strings.TrimSpace(stdout); detail != "" {
			return fmt.Errorf("pull command %q exited %d: %s", alt.Command.Command, exit, detail)
		}
		return fmt.Errorf("pull command %q exited %d", alt.Command.Command, exit)
	}
	return nil
}

func (e *pullExecutor) runCommand(ctx context.Context, command, runAs string) (string, string, int, error) {
	if e.env.RunCommand == nil {
		return "", "", 0, fmt.Errorf("no RunCommand is wired")
	}
	return e.env.RunCommand(ctx, command, runAs)
}

// fileTarget resolves a url arm's destination: `to` when set, else the URL's last path segment.
func (e *pullExecutor) fileTarget(rawURL, to string) (string, error) {
	if to != "" {
		return resolveRelPath(e.env.VolumeRoot, to)
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return "", fmt.Errorf("parse url: %w", err)
	}
	name := path.Base(u.Path)
	if name == "." || name == "/" || name == "" {
		return "", fmt.Errorf("the url has no file name; set to (relative to the volume)")
	}
	return filepath.Join(e.env.VolumeRoot, name), nil
}

// extractTarget resolves an extracting url arm's destination directory.
func (e *pullExecutor) extractTarget(to string) (string, error) {
	if to == "" {
		return e.env.VolumeRoot, nil
	}
	return resolveRelPath(e.env.VolumeRoot, to)
}

// FetchURL is the default pull fetch: a local path, a file:// path, or an http(s) URL. A URL
// arm's `secret:` value is sent as a bearer credential; a caller with a different scheme wires
// its own Fetch.
func FetchURL(ctx context.Context, rawURL, secret string) (io.ReadCloser, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, fmt.Errorf("parse url: %w", err)
	}
	switch u.Scheme {
	case "":
		return os.Open(rawURL)
	case "file":
		return os.Open(u.Path)
	case "http", "https":
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
		if err != nil {
			return nil, fmt.Errorf("build request: %w", err)
		}
		if secret != "" {
			req.Header.Set("Authorization", "Bearer "+secret)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return nil, fmt.Errorf("fetch: %w", err)
		}
		if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
			_ = resp.Body.Close()
			return nil, fmt.Errorf("fetch %s: HTTP %s", rawURL, resp.Status)
		}
		return resp.Body, nil
	default:
		return nil, fmt.Errorf("unsupported url scheme %q", u.Scheme)
	}
}

// LocalSourceResolver is the default source resolver: a real local path, or a file:// URL. A
// source node's own resolution belongs to the deploy target, which wires its own resolver.
func LocalSourceResolver(_ context.Context, ref string) (string, error) {
	if strings.HasPrefix(ref, "file://") {
		u, err := url.Parse(ref)
		if err != nil {
			return "", fmt.Errorf("parse source %q: %w", ref, err)
		}
		return u.Path, nil
	}
	if filepath.IsAbs(ref) {
		return ref, nil
	}
	return "", fmt.Errorf("source %q is not a local path; the deploy target must resolve a source node", ref)
}

// placeReader writes body to dest without overwriting an existing file, verifying the pinned
// digest when one is given. A partial or mismatched file is removed, so a failed fill never
// looks satisfied.
func placeReader(body io.Reader, dest, wantSHA string) error {
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return fmt.Errorf("create %s: %w", filepath.Dir(dest), err)
	}
	out, err := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if errors.Is(err, fs.ErrExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("create %s: %w", dest, err)
	}
	h := sha256.New()
	_, copyErr := io.Copy(io.MultiWriter(out, h), body)
	closeErr := out.Close()
	if copyErr != nil || closeErr != nil {
		_ = os.Remove(dest)
		if copyErr != nil {
			return fmt.Errorf("write %s: %w", dest, copyErr)
		}
		return fmt.Errorf("close %s: %w", dest, closeErr)
	}
	got := hex.EncodeToString(h.Sum(nil))
	if wantSHA != "" && !strings.EqualFold(got, wantSHA) {
		_ = os.Remove(dest)
		return fmt.Errorf("%s: sha256 %s does not match the pinned %s", dest, got, wantSHA)
	}
	return nil
}

// copyFileNoClobber copies src to dst only when dst does not exist. It reports whether it
// added the file.
func copyFileNoClobber(src, dst string, mode fs.FileMode) (bool, error) {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return false, fmt.Errorf("create %s: %w", filepath.Dir(dst), err)
	}
	in, err := os.Open(src)
	if err != nil {
		return false, fmt.Errorf("open %s: %w", src, err)
	}
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if errors.Is(err, fs.ErrExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("create %s: %w", dst, err)
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		_ = os.Remove(dst)
		return false, fmt.Errorf("write %s: %w", dst, err)
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(dst)
		return false, fmt.Errorf("close %s: %w", dst, err)
	}
	return true, nil
}

// copyTreeNoClobber copies the regular files of srcDir into dstDir, never overwriting a file
// already present, and returns how many it added.
func copyTreeNoClobber(srcDir, dstDir string) (int, error) {
	added := 0
	err := filepath.WalkDir(srcDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(srcDir, p)
		if err != nil {
			return err
		}
		dst := filepath.Join(dstDir, rel)
		if d.IsDir() {
			return os.MkdirAll(dst, 0o755)
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("%s is not a regular file", p)
		}
		ok, err := copyFileNoClobber(p, dst, info.Mode().Perm())
		if err != nil {
			return err
		}
		if ok {
			added++
		}
		return nil
	})
	return added, err
}

// hostPathForGuest maps a guard's absolute guest path to the volume's host root. A path
// outside the mount point cannot be evaluated locally, so it fails loudly rather than guessing.
func hostPathForGuest(volumeRoot, mountPath, guestPath string) (string, error) {
	if mountPath == "" {
		return "", fmt.Errorf("guard creates %q: the mount's guest path is required to evaluate it", guestPath)
	}
	mount := path.Clean(mountPath)
	guest := path.Clean(guestPath)
	if guest == mount {
		return volumeRoot, nil
	}
	prefix := mount + "/"
	if !strings.HasPrefix(guest, prefix) {
		return "", fmt.Errorf("guard creates %q is outside mount point %q", guestPath, mountPath)
	}
	return resolveRelPath(volumeRoot, strings.TrimPrefix(guest, prefix))
}

// resolveRelPath joins a #RelPath to root, refusing an absolute path or one that escapes root.
func resolveRelPath(root, rel string) (string, error) {
	if rel == "" {
		return root, nil
	}
	if path.IsAbs(rel) || strings.HasPrefix(rel, "$") || strings.HasPrefix(rel, "~") {
		return "", fmt.Errorf("%q is not a relative path under the volume", rel)
	}
	clean := path.Clean(rel)
	if clean == ".." || strings.HasPrefix(clean, "../") {
		return "", fmt.Errorf("%q escapes the volume", rel)
	}
	return filepath.Join(root, filepath.FromSlash(clean)), nil
}

func validateRelPath(rel string) error {
	_, err := resolveRelPath("", rel)
	return err
}

func fileExists(p string) (bool, error) {
	_, err := os.Stat(p)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return false, err
}

// decodeGuard splits a pull command's #Guard (D-IR-2's idempotence pair).
func decodeGuard(g spec.Guard) (creates, unless string, err error) {
	if len(g) != 1 {
		return "", "", fmt.Errorf("guard must name exactly one of creates or unless (got %d keys)", len(g))
	}
	for key, value := range g {
		s, ok := value.(string)
		if !ok {
			return "", "", fmt.Errorf("guard %q must be a string, got %T", key, value)
		}
		switch key {
		case "creates":
			creates = s
		case "unless":
			unless = s
		default:
			return "", "", fmt.Errorf("guard has unknown key %q (want creates or unless)", key)
		}
	}
	if creates == "" && unless == "" {
		return "", "", fmt.Errorf("guard is empty")
	}
	return creates, unless, nil
}

func isSHA256(s string) bool {
	if len(s) != 64 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

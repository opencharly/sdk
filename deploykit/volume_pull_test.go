package deploykit

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/opencharly/sdk/download"
	"github.com/opencharly/sdk/storekit"
	"github.com/opencharly/spec/spec"
	"go.yaml.in/yaml/v4"
)

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// urlPull, commandPull and sourcePull build the AUTHORED flat #Pull row (schema/default.cue
// #PullAlt, D-PULL-1): the arm key holds its value and the row's other keys are that arm's
// fields, never a nested `{url: {url: …}}` body.
func urlPull(rawURL, to, wantSHA string) spec.Pull {
	m := map[string]any{"url": rawURL}
	if to != "" {
		m["to"] = to
	}
	if wantSHA != "" {
		m["sha256"] = wantSHA
	}
	return spec.Pull(m)
}

func commandPull(command, guardKey, guardValue string, extra map[string]any) spec.Pull {
	m := map[string]any{"command": command, "guard": map[string]any{guardKey: guardValue}}
	for k, v := range extra {
		m[k] = v
	}
	return spec.Pull(m)
}

func sourcePull(ref, to string) spec.Pull {
	m := map[string]any{"source": ref}
	if to != "" {
		m["to"] = to
	}
	return spec.Pull(m)
}

func testPullEnv(volumeRoot, lockRoot, mountPath string) PullEnv {
	return PullEnv{VolumeRoot: volumeRoot, LockRoot: lockRoot, MountPath: mountPath, LockWait: 5 * time.Second,
		CacheRoot: filepath.Join(lockRoot, "cache"), RuntimeRoot: filepath.Join(lockRoot, "run")}
}

// shellRunner is a real venue command runner: it runs the command through `sh -c` and reports
// its own exit code, so a guard and a command are exercised at their real boundary.
func shellRunner() func(context.Context, string, string) (string, string, int, error) {
	return func(ctx context.Context, command, _ string) (string, string, int, error) {
		cmd := exec.CommandContext(ctx, "sh", "-c", command)
		var stdout, stderr bytes.Buffer
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		err := cmd.Run()
		if err == nil {
			return stdout.String(), stderr.String(), 0, nil
		}
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return stdout.String(), stderr.String(), exitErr.ExitCode(), nil
		}
		return stdout.String(), stderr.String(), -1, err
	}
}

func shq(s string) string { return "'" + strings.ReplaceAll(s, "'", `'"'"'`) + "'" }

func TestDecodePull_Arms(t *testing.T) {
	alt, arm, err := DecodePull(urlPull("https://example.org/a.bin", "data/a.bin", sha256Hex([]byte("x"))))
	if err != nil {
		t.Fatalf("DecodePull(url): %v", err)
	}
	if arm != PullURL || alt.Url.Url != "https://example.org/a.bin" || string(alt.Url.To) != "data/a.bin" {
		t.Fatalf("url decode = arm %q alt %+v", arm, alt)
	}

	alt, arm, err = DecodePull(commandPull("echo hi", "creates", "/models/ready", nil))
	if err != nil {
		t.Fatalf("DecodePull(command): %v", err)
	}
	if arm != PullCommand || alt.Command.Command != "echo hi" {
		t.Fatalf("command decode = arm %q alt %+v", arm, alt)
	}

	alt, arm, err = DecodePull(sourcePull("models", "models"))
	if err != nil {
		t.Fatalf("DecodePull(source): %v", err)
	}
	if arm != PullSource || alt.Source.Source != "models" || string(alt.Source.To) != "models" {
		t.Fatalf("source decode = arm %q alt %+v", arm, alt)
	}
}

// TestDecodePull_AuthoredFlatShape decodes the authored rows exactly as schema/default.cue
// #PullAlt (and spec's own #Pull shape test) writes them — the arm key holding a string, its
// fields as siblings — into the generated spec.PullAlt.
func TestDecodePull_AuthoredFlatShape(t *testing.T) {
	const sha = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

	alt, arm, err := DecodePull(spec.Pull{
		"url": "https://example.com/model.bin", "sha256": sha, "to": "models",
		"secret": "hf-token", "extract": true,
	})
	if err != nil {
		t.Fatalf("url arm: %v", err)
	}
	if arm != PullURL || alt.Url.Url != "https://example.com/model.bin" ||
		string(alt.Url.Sha256) != sha || string(alt.Url.To) != "models" ||
		string(alt.Url.Secret) != "hf-token" || !alt.Url.Extract {
		t.Fatalf("url arm = %q %+v", arm, alt.Url)
	}

	alt, arm, err = DecodePull(spec.Pull{
		"command": "ollama pull llama3", "guard": map[string]any{"unless": "test -d /data/llama3"},
		"after": []any{"ollama"}, "background": true, "timeout": "10m", "run_as": "ollama",
	})
	if err != nil {
		t.Fatalf("command arm: %v", err)
	}
	if arm != PullCommand || string(alt.Command.Command) != "ollama pull llama3" ||
		alt.Command.Guard.Unless != "test -d /data/llama3" || len(alt.Command.After) != 1 ||
		string(alt.Command.After[0]) != "ollama" || !alt.Command.Background ||
		alt.Command.Timeout != "10m" || string(alt.Command.Run_as) != "ollama" {
		t.Fatalf("command arm = %q %+v", arm, alt.Command)
	}

	alt, arm, err = DecodePull(spec.Pull{"source": "ollama", "to": "models"})
	if err != nil {
		t.Fatalf("source arm: %v", err)
	}
	if arm != PullSource || string(alt.Source.Source) != "ollama" || string(alt.Source.To) != "models" {
		t.Fatalf("source arm = %q %+v", arm, alt.Source)
	}
}

// TestDecodePull_FromAuthoredYAML is the loader-shaped input: an authored document's `pull:` rows
// decode to flat spec.Pull maps, which DecodePull must accept (the deploy config path hands over
// exactly these).
func TestDecodePull_FromAuthoredYAML(t *testing.T) {
	const doc = `
volume:
  pull:
    - url: "https://example.com/model.bin"
      to: models
      extract: true
    - command: "ollama pull llama3"
      guard:
        creates: /data/models/llama3
      after: [ollama]
      background: true
      timeout: 10m
    - source: ollama
      to: models
`
	var got struct {
		Volume struct {
			Pull []spec.Pull `yaml:"pull"`
		} `yaml:"volume"`
	}
	if err := yaml.Unmarshal([]byte(doc), &got); err != nil {
		t.Fatalf("unmarshal authored document: %v", err)
	}
	if len(got.Volume.Pull) != 3 {
		t.Fatalf("decoded %d rows, want 3", len(got.Volume.Pull))
	}
	want := []PullArm{PullURL, PullCommand, PullSource}
	for i, row := range got.Volume.Pull {
		_, arm, err := DecodePull(row)
		if err != nil {
			t.Fatalf("row %d: %v", i, err)
		}
		if arm != want[i] {
			t.Fatalf("row %d arm = %q, want %q", i, arm, want[i])
		}
	}
}

// TestDecodePull_ArmFieldsTrackTheGeneratedType proves the accepted sibling set is read from
// spec.PullAlt's yaml tags: every derived field is accepted, and a bogus one is refused.
func TestDecodePull_ArmFieldsTrackTheGeneratedType(t *testing.T) {
	for _, arm := range []PullArm{PullURL, PullCommand, PullSource} {
		fields := pullArmFields(arm)
		if len(fields) == 0 {
			t.Fatalf("%s: no sibling fields derived from spec.PullAlt", arm)
		}
		for _, f := range fields {
			if !pullArmField(arm, f) {
				t.Fatalf("%s: derived field %q not accepted", arm, f)
			}
		}
		if pullArmField(arm, "bogus") {
			t.Fatalf("%s: accepted an unknown field", arm)
		}
		if pullArmField(arm, string(arm)) {
			t.Fatalf("%s: treats its own arm key as a sibling field", arm)
		}
	}
}

func TestDecodePull_RejectsMalformedRows(t *testing.T) {
	for _, tc := range []struct {
		name string
		p    spec.Pull
	}{
		{"empty", spec.Pull{}},
		{"two arms", spec.Pull{"url": "https://x/y", "source": "s"}},
		{"unknown arm", spec.Pull{"http": "https://x/y"}},
		{"url names no url", spec.Pull{"url": ""}},
		{"url bad sha", urlPull("https://x/y", "y", "not-a-digest")},
		{"url absolute to", urlPull("https://x/y", "/etc/passwd", "")},
		{"url escaping to", urlPull("https://x/y", "../y", "")},
		{"url with a field the arm does not carry", spec.Pull{"url": "https://x/y", "lease": "sole"}},
		{"command with a url-arm field", spec.Pull{"command": "true", "guard": map[string]any{"creates": "/x"}, "sha256": "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"}},
		{"command names no command", spec.Pull{"command": "", "guard": map[string]any{"creates": "/x"}}},
		{"command without guard", spec.Pull{"command": "echo hi"}},
		{"command bad timeout", commandPull("echo hi", "creates", "/x", map[string]any{"timeout": "soon"})},
		{"source names no source", spec.Pull{"source": ""}},
		{"the nested authored form", spec.Pull{"url": map[string]any{"url": "https://x/y"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, err := DecodePull(tc.p); err == nil {
				t.Fatal("want an error")
			}
		})
	}
}

func TestRunVolumePull_URLLocalFileAndNoClobber(t *testing.T) {
	volumeRoot, lockRoot := t.TempDir(), t.TempDir()
	payload := []byte("artifact bytes")
	src := filepath.Join(t.TempDir(), "artifact.bin")
	if err := os.WriteFile(src, payload, 0o644); err != nil {
		t.Fatalf("write source: %v", err)
	}
	env := testPullEnv(volumeRoot, lockRoot, "/models")
	req := VolumePullRequest{
		VolumeName: "charly-models",
		Entries:    []spec.Pull{urlPull("file://"+src, "data/artifact.bin", sha256Hex(payload))},
		Env:        env,
	}
	run, err := RunVolumePull(context.Background(), req)
	if err != nil {
		t.Fatalf("RunVolumePull(): %v", err)
	}
	if err := run.Wait(context.Background()); err != nil {
		t.Fatalf("Wait(): %v", err)
	}
	dest := filepath.Join(volumeRoot, "data", "artifact.bin")
	got, err := os.ReadFile(dest)
	if err != nil {
		t.Fatalf("read filled file: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("filled content = %q, want %q", got, payload)
	}

	// Overwrite the source: a second fill must not replace the file already in the volume.
	if err := os.WriteFile(src, []byte("replacement"), 0o644); err != nil {
		t.Fatalf("rewrite source: %v", err)
	}
	if _, err := RunVolumePull(context.Background(), req); err != nil {
		t.Fatalf("second RunVolumePull(): %v", err)
	}
	got, err = os.ReadFile(dest)
	if err != nil {
		t.Fatalf("read after second fill: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("a filled volume was refilled: %q", got)
	}
}

func TestRunVolumePull_HTTPNoClobber(t *testing.T) {
	volumeRoot, lockRoot := t.TempDir(), t.TempDir()
	payload := []byte("downloaded once")
	var hits int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		_, _ = w.Write(payload)
	}))
	defer server.Close()

	req := VolumePullRequest{
		VolumeName: "charly-models",
		Entries:    []spec.Pull{urlPull(server.URL+"/base.bin", "base.bin", sha256Hex(payload))},
		Env:        testPullEnv(volumeRoot, lockRoot, "/models"),
	}
	if _, err := RunVolumePull(context.Background(), req); err != nil {
		t.Fatalf("first fill: %v", err)
	}
	if _, err := RunVolumePull(context.Background(), req); err != nil {
		t.Fatalf("second fill: %v", err)
	}
	if got := atomic.LoadInt32(&hits); got != 1 {
		t.Fatalf("the server was hit %d times; a satisfied entry must not be refetched", got)
	}
}

// A second volume takes the file from the store, and the server is asked again only on a refresh (D-STORE-5).
func TestRunVolumePull_ASecondVolumeDownloadsNothing(t *testing.T) {
	var hits int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprintf(w, "answer %d", atomic.AddInt32(&hits, 1))
	}))
	defer server.Close()
	cache := t.TempDir()
	for _, tc := range []struct {
		volume  string
		refresh bool
		want    string
	}{{"first", false, "answer 1"}, {"second", false, "answer 1"}, {"third", true, "answer 2"}} {
		env := testPullEnv(t.TempDir(), t.TempDir(), "/models")
		env.Refresh, env.CacheRoot = tc.refresh, cache
		if _, err := RunVolumePull(context.Background(), VolumePullRequest{
			VolumeName: tc.volume, Entries: []spec.Pull{urlPull(server.URL+"/base.bin", "", "")}, Env: env,
		}); err != nil {
			t.Fatal(err)
		}
		if got, err := os.ReadFile(filepath.Join(env.VolumeRoot, "base.bin")); err != nil || string(got) != tc.want {
			t.Errorf("volume %s has %q, %v, want %q", tc.volume, got, err, tc.want)
		}
	}
}

// TestRunVolumePull_ADamagedStoredFileIsNotCopied: the volume does not get the file, and the error is
// download.ErrDamaged.
func TestRunVolumePull_ADamagedStoredFileIsNotCopied(t *testing.T) {
	t.Setenv("CHARLY_CACHE_HOME", t.TempDir())
	t.Setenv("CHARLY_RUNTIME_DIR", t.TempDir())
	content := []byte("weights")
	src := filepath.Join(t.TempDir(), "model.bin")
	if err := os.WriteFile(src, content, 0o600); err != nil {
		t.Fatal(err)
	}
	row := urlPull("file://"+src, "models/", sha256Hex(content))
	cache := t.TempDir()
	pull := func(root string) error {
		env := testPullEnv(root, t.TempDir(), "/data")
		env.CacheRoot = cache
		_, err := RunVolumePull(t.Context(), VolumePullRequest{VolumeName: "models", Entries: []spec.Pull{row}, Env: env})
		return err
	}
	if err := pull(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	store, err := storekit.OpenIn(cache, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	blob, err := store.BlobPath("sha256:" + sha256Hex(content))
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(os.Chmod(blob, 0o600), os.WriteFile(blob, []byte("damaged"), 0o600)); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := pull(root); !errors.Is(err, download.ErrDamaged) {
		t.Errorf("the pull answers %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "models", "model.bin")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the volume has the file: %v", err)
	}
}

func TestRunVolumePull_DigestMismatchLeavesNoFile(t *testing.T) {
	volumeRoot, lockRoot := t.TempDir(), t.TempDir()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("actual"))
	}))
	defer server.Close()
	_, err := RunVolumePull(context.Background(), VolumePullRequest{
		VolumeName: "charly-models",
		Entries:    []spec.Pull{urlPull(server.URL+"/x.bin", "x.bin", sha256Hex([]byte("expected")))},
		Env:        testPullEnv(volumeRoot, lockRoot, "/models"),
	})
	if err == nil {
		t.Fatal("a digest mismatch must fail the fill")
	}
	if _, statErr := os.Stat(filepath.Join(volumeRoot, "x.bin")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("a mismatched file was left behind: %v", statErr)
	}
}

func TestRunVolumePull_ExtractNoClobber(t *testing.T) {
	volumeRoot, lockRoot := t.TempDir(), t.TempDir()
	first := tarGzBytes(t, map[string]string{"a.txt": "one", "sub/b.txt": "two"})
	second := tarGzBytes(t, map[string]string{"a.txt": "changed", "sub/c.txt": "three"})
	archive := first
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(archive)
	}))
	defer server.Close()
	req := VolumePullRequest{
		VolumeName: "charly-models",
		Entries: []spec.Pull{{
			"url": server.URL + "/models.tar.gz", "to": "models", "extract": true, "sha256": sha256Hex(first),
		}},
		Env: testPullEnv(volumeRoot, lockRoot, "/models"),
	}
	if _, err := RunVolumePull(context.Background(), req); err != nil {
		t.Fatalf("first extract: %v", err)
	}
	if got, _ := os.ReadFile(filepath.Join(volumeRoot, "models", "a.txt")); string(got) != "one" {
		t.Fatalf("a.txt = %q", got)
	}
	if got, _ := os.ReadFile(filepath.Join(volumeRoot, "models", "sub", "b.txt")); string(got) != "two" {
		t.Fatalf("sub/b.txt = %q", got)
	}

	// A later configuration's archive adds a new file but never replaces an existing one.
	archive = second
	req.Entries[0] = spec.Pull{"url": server.URL + "/models.tar.gz", "to": "models", "extract": true, "sha256": sha256Hex(second)}
	if _, err := RunVolumePull(context.Background(), req); err != nil {
		t.Fatalf("second extract: %v", err)
	}
	if got, _ := os.ReadFile(filepath.Join(volumeRoot, "models", "a.txt")); string(got) != "one" {
		t.Fatalf("extract overwrote a.txt: %q", got)
	}
	if got, _ := os.ReadFile(filepath.Join(volumeRoot, "models", "sub", "c.txt")); string(got) != "three" {
		t.Fatalf("extract did not add sub/c.txt: %q", got)
	}
}

func TestRunVolumePull_ZipExtract(t *testing.T) {
	volumeRoot, lockRoot := t.TempDir(), t.TempDir()
	archive := zipBytes(t, map[string]string{"z.txt": "zipped"})
	src := filepath.Join(t.TempDir(), "a.zip")
	if err := os.WriteFile(src, archive, 0o644); err != nil {
		t.Fatalf("write zip: %v", err)
	}
	_, err := RunVolumePull(context.Background(), VolumePullRequest{
		VolumeName: "charly-models",
		Entries: []spec.Pull{{
			"url": "file://" + src, "to": "z", "extract": true, "sha256": sha256Hex(archive),
		}},
		Env: testPullEnv(volumeRoot, lockRoot, "/models"),
	})
	if err != nil {
		t.Fatalf("zip extract: %v", err)
	}
	if got, _ := os.ReadFile(filepath.Join(volumeRoot, "z", "z.txt")); string(got) != "zipped" {
		t.Fatalf("z/z.txt = %q", got)
	}
}

func TestRunVolumePull_CommandGuardAndAfter(t *testing.T) {
	volumeRoot, lockRoot := t.TempDir(), t.TempDir()
	ready := filepath.Join(volumeRoot, "ready")
	var ran int32
	var waited []string
	env := testPullEnv(volumeRoot, lockRoot, "/models")
	env.RunCommand = func(ctx context.Context, command, runAs string) (string, string, int, error) {
		atomic.AddInt32(&ran, 1)
		return shellRunner()(ctx, command, runAs)
	}
	env.WaitService = func(_ context.Context, service string) error {
		waited = append(waited, service)
		return nil
	}
	req := VolumePullRequest{
		VolumeName: "charly-models",
		Entries: []spec.Pull{commandPull(
			fmt.Sprintf("touch %s", shq(ready)), "creates", "/models/ready",
			map[string]any{"after": []any{"db"}},
		)},
		Env: env,
	}
	if _, err := RunVolumePull(context.Background(), req); err != nil {
		t.Fatalf("first run: %v", err)
	}
	if got := atomic.LoadInt32(&ran); got != 1 {
		t.Fatalf("the command ran %d times, want once", got)
	}
	if len(waited) != 1 || waited[0] != "db" {
		t.Fatalf("after: waited for %v, want [db]", waited)
	}
	if _, err := RunVolumePull(context.Background(), req); err != nil {
		t.Fatalf("second run: %v", err)
	}
	if got := atomic.LoadInt32(&ran); got != 1 {
		t.Fatalf("the command re-ran although its creates guard holds (%d runs)", got)
	}
}

func TestRunVolumePull_CommandUnlessGuard(t *testing.T) {
	volumeRoot, lockRoot := t.TempDir(), t.TempDir()
	ready := filepath.Join(volumeRoot, "ready")
	if err := os.WriteFile(ready, []byte("x"), 0o644); err != nil {
		t.Fatalf("write ready: %v", err)
	}
	var ran int32
	env := testPullEnv(volumeRoot, lockRoot, "/models")
	env.RunCommand = func(ctx context.Context, command, runAs string) (string, string, int, error) {
		atomic.AddInt32(&ran, 1)
		return shellRunner()(ctx, command, runAs)
	}
	req := VolumePullRequest{
		VolumeName: "charly-models",
		Entries:    []spec.Pull{commandPull(fmt.Sprintf("touch %s", shq(ready)), "unless", fmt.Sprintf("test -f %s", shq(ready)), nil)},
		Env:        env,
	}
	if _, err := RunVolumePull(context.Background(), req); err != nil {
		t.Fatalf("run: %v", err)
	}
	if got := atomic.LoadInt32(&ran); got != 1 {
		t.Fatalf("the unless guard probe ran %d times, want once and the fill skipped", got)
	}
}

func TestRunVolumePull_SourceOCILayout(t *testing.T) {
	volumeRoot, lockRoot := t.TempDir(), t.TempDir()
	src := filepath.Join(t.TempDir(), "oci")
	if err := os.MkdirAll(filepath.Join(src, "blobs", "sha256"), 0o755); err != nil {
		t.Fatalf("create layout: %v", err)
	}
	blob := []byte("manifest bytes")
	blobName := sha256Hex(blob)
	if err := os.WriteFile(filepath.Join(src, "blobs", "sha256", blobName), blob, 0o644); err != nil {
		t.Fatalf("write blob: %v", err)
	}
	if err := os.WriteFile(filepath.Join(src, "oci-layout"), []byte(`{"imageLayoutVersion":"1.0.0"}`), 0o644); err != nil {
		t.Fatalf("write oci-layout: %v", err)
	}
	env := testPullEnv(volumeRoot, lockRoot, "/models")
	env.ResolveSource = func(_ context.Context, ref string) (string, error) { return src, nil }
	req := VolumePullRequest{
		VolumeName: "charly-models",
		Entries:    []spec.Pull{sourcePull("models@v1", "layout")},
		Env:        env,
	}
	if _, err := RunVolumePull(context.Background(), req); err != nil {
		t.Fatalf("source fill: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(volumeRoot, "layout", "blobs", "sha256", blobName))
	if err != nil {
		t.Fatalf("read copied blob: %v", err)
	}
	if !bytes.Equal(got, blob) {
		t.Fatalf("copied blob = %q", got)
	}

	// A second source fill adds nothing and never replaces the copied blob.
	if err := os.WriteFile(filepath.Join(src, "blobs", "sha256", blobName), []byte("changed"), 0o644); err != nil {
		t.Fatalf("rewrite blob: %v", err)
	}
	if _, err := RunVolumePull(context.Background(), req); err != nil {
		t.Fatalf("second source fill: %v", err)
	}
	got, _ = os.ReadFile(filepath.Join(volumeRoot, "layout", "blobs", "sha256", blobName))
	if !bytes.Equal(got, blob) {
		t.Fatalf("source fill overwrote an existing file: %q", got)
	}
}

func TestRunVolumePull_SerializesUnderTheVolumeLock(t *testing.T) {
	volumeRoot, lockRoot := t.TempDir(), t.TempDir()
	ready := filepath.Join(volumeRoot, "ready")
	release := make(chan struct{})
	firstEntered := make(chan struct{})
	secondEntered := make(chan struct{})
	var entries int32
	env := testPullEnv(volumeRoot, lockRoot, "/models")
	env.RunCommand = func(ctx context.Context, command, runAs string) (string, string, int, error) {
		if atomic.AddInt32(&entries, 1) == 1 {
			close(firstEntered)
			select {
			case <-release:
			case <-ctx.Done():
				return "", "", -1, ctx.Err()
			}
		} else {
			select {
			case <-secondEntered:
			default:
				close(secondEntered)
			}
		}
		return shellRunner()(ctx, command, runAs)
	}
	req := VolumePullRequest{
		VolumeName: "charly-models",
		Entries:    []spec.Pull{commandPull(fmt.Sprintf("touch %s", shq(ready)), "creates", "/models/ready", nil)},
		Env:        env,
	}
	firstDone := make(chan error, 1)
	go func() {
		_, err := RunVolumePull(context.Background(), req)
		firstDone <- err
	}()
	select {
	case <-firstEntered:
	case <-time.After(5 * time.Second):
		t.Fatal("the first fill never reached its command")
	}

	secondDone := make(chan error, 1)
	go func() {
		_, err := RunVolumePull(context.Background(), req)
		secondDone <- err
	}()
	select {
	case <-secondEntered:
		t.Fatal("the second fill entered its command while the first held the volume node lock")
	case <-time.After(300 * time.Millisecond):
	}

	close(release)
	if err := <-firstDone; err != nil {
		t.Fatalf("first fill: %v", err)
	}
	if err := <-secondDone; err != nil {
		t.Fatalf("second fill: %v", err)
	}
	if got := atomic.LoadInt32(&entries); got != 1 {
		t.Fatalf("the guarded command ran %d times under two concurrent fills, want once", got)
	}
}

func TestRunVolumePull_BackgroundHoldsTheVolumeLock(t *testing.T) {
	volumeRoot, lockRoot := t.TempDir(), t.TempDir()
	ready := filepath.Join(volumeRoot, "ready")
	release := make(chan struct{})
	env := testPullEnv(volumeRoot, lockRoot, "/models")
	env.RunCommand = func(ctx context.Context, command, runAs string) (string, string, int, error) {
		select {
		case <-release:
		case <-ctx.Done():
			return "", "", -1, ctx.Err()
		}
		return shellRunner()(ctx, command, runAs)
	}
	req := VolumePullRequest{
		VolumeName: "charly-models",
		Entries: []spec.Pull{commandPull(
			fmt.Sprintf("touch %s", shq(ready)), "creates", "/models/ready",
			map[string]any{"background": true},
		)},
		Env: env,
	}
	run, err := RunVolumePull(context.Background(), req)
	if err != nil {
		t.Fatalf("RunVolumePull(): %v", err)
	}
	select {
	case <-run.done:
		t.Fatal("the run finished before the background row completed")
	case <-time.After(100 * time.Millisecond):
	}

	// The volume is not ready while the background row runs: a second fill must not start.
	fillSrc := filepath.Join(t.TempDir(), "fill.bin")
	if err := os.WriteFile(fillSrc, []byte("fill"), 0o644); err != nil {
		t.Fatalf("write fill source: %v", err)
	}
	blockedEnv := testPullEnv(volumeRoot, lockRoot, "/models")
	blockedEnv.LockWait = 300 * time.Millisecond
	_, err = RunVolumePull(context.Background(), VolumePullRequest{
		VolumeName: "charly-models",
		Entries:    []spec.Pull{urlPull("file://"+fillSrc, "x", "")},
		Env:        blockedEnv,
	})
	if err == nil {
		t.Fatal("a second fill took the volume node lock while a background row held it")
	}
	if !strings.Contains(err.Error(), "volume node lock") {
		t.Fatalf("the second fill failed for another reason: %v", err)
	}

	close(release)
	if err := run.Wait(context.Background()); err != nil {
		t.Fatalf("background Wait(): %v", err)
	}

	// After completion the fill is satisfied and the lock is free.
	run, err = RunVolumePull(context.Background(), req)
	if err != nil {
		t.Fatalf("fill after the background completed: %v", err)
	}
	if err := run.Wait(context.Background()); err != nil {
		t.Fatalf("Wait() after the background completed: %v", err)
	}
}

func TestRunVolumePull_SeamAndValidationErrors(t *testing.T) {
	volumeRoot, lockRoot := t.TempDir(), t.TempDir()
	base := testPullEnv(volumeRoot, lockRoot, "/models")

	if _, err := RunVolumePull(context.Background(), VolumePullRequest{Entries: nil, Env: base}); err == nil {
		t.Error("empty volume name: want an error")
	}
	if _, err := RunVolumePull(context.Background(), VolumePullRequest{VolumeName: "v", Env: PullEnv{LockRoot: lockRoot}}); err == nil {
		t.Error("empty volume root: want an error")
	}
	if _, err := RunVolumePull(context.Background(), VolumePullRequest{VolumeName: "v", Env: PullEnv{VolumeRoot: volumeRoot}}); err == nil {
		t.Error("empty lock root: want an error")
	}

	secretEnv := base
	if _, err := RunVolumePull(context.Background(), VolumePullRequest{
		VolumeName: "v",
		Entries:    []spec.Pull{{"url": "https://x/y", "secret": "token"}},
		Env:        secretEnv,
	}); err == nil {
		t.Error("a secret with no resolver: want an error")
	}

	afterEnv := base
	if _, err := RunVolumePull(context.Background(), VolumePullRequest{
		VolumeName: "v",
		Entries:    []spec.Pull{commandPull("echo hi", "creates", "/models/x", map[string]any{"after": []any{"db"}})},
		Env:        afterEnv,
	}); err == nil {
		t.Error("an after with no WaitService: want an error")
	}

	guardEnv := base
	guardEnv.RunCommand = shellRunner()
	if _, err := RunVolumePull(context.Background(), VolumePullRequest{
		VolumeName: "v",
		Entries:    []spec.Pull{commandPull("echo hi", "creates", "/elsewhere/x", nil)},
		Env:        guardEnv,
	}); err == nil {
		t.Error("a guard creates outside the mount point: want an error")
	}

	// A different mount point maps its own guard path: /models/x is outside /data.
	otherMountEnv := testPullEnv(volumeRoot, lockRoot, "/data")
	otherMountEnv.RunCommand = shellRunner()
	if _, err := RunVolumePull(context.Background(), VolumePullRequest{
		VolumeName: "v",
		Entries:    []spec.Pull{commandPull("echo hi", "creates", "/models/x", nil)},
		Env:        otherMountEnv,
	}); err == nil {
		t.Error("a guard under another mount point: want an error")
	}

	if _, err := RunVolumePull(context.Background(), VolumePullRequest{
		VolumeName: "v",
		Entries:    []spec.Pull{urlPull("https://x/", "", "")},
		Env:        base,
	}); err == nil {
		t.Error("a url with no file name and no to: want an error")
	}
}

func TestCopyFileNoClobber(t *testing.T) {
	dest := filepath.Join(t.TempDir(), "data.bin")
	if err := os.WriteFile(dest, []byte("original"), 0o644); err != nil {
		t.Fatalf("write destination: %v", err)
	}
	src := filepath.Join(t.TempDir(), "replacement")
	if err := os.WriteFile(src, []byte("replacement"), 0o644); err != nil {
		t.Fatal(err)
	}
	if added, err := copyFileNoClobber(src, dest, 0o644); err != nil || added {
		t.Fatalf("copyFileNoClobber over an existing file = %v, %v", added, err)
	}
	got, err := os.ReadFile(dest)
	if err != nil {
		t.Fatalf("read destination: %v", err)
	}
	if string(got) != "original" {
		t.Fatalf("copyFileNoClobber overwrote an existing file: %q", got)
	}
}

func tarGzBytes(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, content := range files {
		hdr := &tar.Header{Name: name, Mode: 0o644, Size: int64(len(content)), Typeflag: tar.TypeReg}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatalf("tar header %s: %v", name, err)
		}
		if _, err := tw.Write([]byte(content)); err != nil {
			t.Fatalf("tar body %s: %v", name, err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("tar close: %v", err)
	}
	if err := gz.Close(); err != nil {
		t.Fatalf("gzip close: %v", err)
	}
	return buf.Bytes()
}

func zipBytes(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zip entry %s: %v", name, err)
		}
		if _, err := io.WriteString(w, content); err != nil {
			t.Fatalf("zip body %s: %v", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
	return buf.Bytes()
}

// D-PULL-1, D-PROTO-8: a pull's command has the timeout it writes as its deadline, and 60s when it writes none.
func TestAPullCommandHasItsTimeout(t *testing.T) {
	for written, want := range map[string]time.Duration{"": time.Minute, "10m": 10 * time.Minute} {
		env := testPullEnv(t.TempDir(), t.TempDir(), "/models")
		var left time.Duration
		env.RunCommand = func(ctx context.Context, _, _ string) (string, string, int, error) {
			deadline, _ := ctx.Deadline()
			left = time.Until(deadline)
			return "", "", 0, os.WriteFile(filepath.Join(env.VolumeRoot, "ready"), nil, 0o600)
		}
		extra := map[string]any{}
		if written != "" {
			extra["timeout"] = written
		}
		run, err := RunVolumePull(t.Context(), VolumePullRequest{VolumeName: "charly-models", Entries: []spec.Pull{commandPull("fill", "creates", "/models/ready", extra)}, Env: env})
		if err != nil {
			t.Fatal(err)
		}
		if err := run.Wait(t.Context()); err != nil {
			t.Fatal(err)
		}
		if left > want || left < want-30*time.Second {
			t.Errorf("timeout %q: the command has %v left, want %v", written, left, want)
		}
	}
}

// TestRunVolumePull_AURLRowWithoutItsRootsFails: a url row fails when either root is missing.
func TestRunVolumePull_AURLRowWithoutItsRootsFails(t *testing.T) {
	for name, drop := range map[string]func(*PullEnv){
		"cache":   func(e *PullEnv) { e.CacheRoot = "" },
		"runtime": func(e *PullEnv) { e.RuntimeRoot = "" },
	} {
		env := testPullEnv(t.TempDir(), t.TempDir(), "/data")
		drop(&env)
		_, err := RunVolumePull(t.Context(), VolumePullRequest{VolumeName: "v", Entries: []spec.Pull{urlPull("https://example.invalid/f", "", "")}, Env: env})
		if err == nil || !strings.Contains(err.Error(), "are not both absolute") {
			t.Errorf("without the %s root the pull answers %v", name, err)
		}
	}
}

// TestRunVolumePull_AURLRowReadsNoRootOfTheEnvironment (D-PROTO-24): a plugin starts without an environment, so the
// roots it hands in are all a fill has.
func TestRunVolumePull_AURLRowReadsNoRootOfTheEnvironment(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("x")) }))
	defer server.Close()
	env := testPullEnv(t.TempDir(), t.TempDir(), "/data")
	for _, name := range []string{"HOME", "XDG_CACHE_HOME", "XDG_RUNTIME_DIR", "CHARLY_CACHE_HOME", "CHARLY_CACHE_DIR", "CHARLY_RUNTIME_DIR"} {
		t.Setenv(name, "")
	}
	if _, err := RunVolumePull(t.Context(), VolumePullRequest{VolumeName: "v", Entries: []spec.Pull{urlPull(server.URL+"/f", "", "")}, Env: env}); err != nil {
		t.Fatal(err)
	}
}

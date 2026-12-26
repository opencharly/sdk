// Package buildcache builds the program of a plugin from its source, and builds it once.
//
// The key of a program has the plugin's name and a digest of what it is built from: the plugin's module and each
// directory its go.mod has in the place of a module, its go.sum, the toolchain and the platform (D-STORE-4). So an edit
// in them is seen, and nothing is asked about dates. Two directories with the same name and content have the same key,
// wherever they stand. What only a setting of the environment leads to is covered as buildEnvKeys and goflagsIdentity
// say.
//
// The program is a file of the store, and what charly runs is a hard link to it beside the store. The lock that
// lets one process build while others wait is in the runtime directory.
//
// keyVersion is part of each key. Whoever changes what the key is made of has to raise it, or programs stored
// under another meaning are found.
package buildcache

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/opencharly/sdk/storekit"
)

// Media type of a plugin-build payload. RFC 6838 conformant and opencharly-namespaced, so an
// entry is self-describing without claiming to be a runnable container image.
const MediaTypePluginBinary = "application/vnd.opencharly.plugin.binary.v1"

// buildLockWait bounds the wait for another process that builds the same plugin.
const buildLockWait = 30 * time.Minute

// viewDirName is the directory of the built binaries below the cache root, beside the store.
const viewDirName = "plugin"

// keyVersion is the deliberate CACHE-WIDE INVALIDATION LEVER — see the package doc. Bump it when
// the key's composition changes, and only then.
const keyVersion = "charly-plugin-build-key-v2"

// buildEnvKeys are the settings of go in the key, as `go env` names them, so a build with another value of one never
// takes this one's program. GOWORK is none of them: every build runs with GOWORK=off (buildEnvFor). For a plugin that
// uses cgo, the compilers count by their names, not by their versions, and files that a flag of theirs names are not
// read.
var buildEnvKeys = []string{
	"GOOS", "GOARCH", "GO386", "GOAMD64", "GOARM", "GOARM64", "GOMIPS", "GOMIPS64", "GOPPC64", "GORISCV64", "GOWASM",
	"GOFLAGS", "GO111MODULE", "GOEXPERIMENT", "GOFIPS140", "CGO_ENABLED", "CC", "CXX", "FC", "AR", "PKG_CONFIG", "GCCGO",
	"CGO_CFLAGS", "CGO_CPPFLAGS", "CGO_CXXFLAGS", "CGO_FFLAGS", "CGO_LDFLAGS",
}

// Key is D-STORE-4's input set for one plugin binary. Its String() IS the store key.
type Key struct {
	// Plugin is WHICH plugin this binary is for, derived from the candy's LEAF name — never a path.
	//
	// It is in the key because D-STORE-4's inputs identify the BYTES, not the BUILT UNIT: without it, two
	// DIFFERENT plugins that are built from one directory, or from directories with one name and the same
	// content, have one key, so one would OVERWRITE the other's entry.
	//
	// The leaf name is used rather than the full candy key (which may be an @github ref with
	// slashes) and rather than the source PATH (which would put a location in the identity): the
	// leaf is the same keying a baked plugin binary's filename uses, so the cache and the baked
	// route agree on what a plugin is called.
	Plugin string
	// ModuleSource digests the plugin's own source tree and each directory its go.mod has in the place of a module.
	// CONTENT, not a path: two worktrees whose directories have the same name and content key alike, and an edit
	// that nobody committed counts, which a key made of the commit would miss.
	ModuleSource string
	// GoSum digests the module's go.sum. It is inside ModuleSource's traversal too, but D-STORE-4
	// names it explicitly, so it is carried as its own labelled component: a reader auditing the
	// key against the design should not have to infer it from a directory hash.
	GoSum string
	// Toolchain is the version of the Go that builds in the source directory, as `go env GOVERSION` names it there: a
	// go.mod may choose another than the one on the PATH.
	Toolchain string
	// BuildEnv is the platform and the settings of the build: a value for each of buildEnvKeys.
	BuildEnv map[string]string
}

// Components returns the key's components in a STABLE, deterministic order, so the canonical key
// string is reproducible and can be audited against the design without recomputing anything.
func (k Key) Components() []string {
	comps := make([]string, 0, 5+len(buildEnvKeys))
	comps = append(comps,
		"key_version="+keyVersion,
		"plugin="+k.Plugin,
		"module_source="+k.ModuleSource,
		"go_sum="+k.GoSum,
		"toolchain="+k.Toolchain,
	)
	for _, name := range buildEnvKeys {
		comps = append(comps, "env_"+strings.ToLower(name)+"="+k.BuildEnv[name])
	}
	return comps
}

// String is the key of the store: the plugin's name and the digest of all components (D-LAW-7).
func (k Key) String() string {
	sum := sha256.Sum256([]byte(strings.Join(k.Components(), "\n")))
	return "plugin/" + k.Plugin + "@sha256:" + hex.EncodeToString(sum[:])
}

// Request is one build-cache operation.
type Request struct {
	// SrcDir is the plugin candy's resolved source directory — its own Go module (go.mod plus a
	// main serving via the plugin SDK).
	SrcDir string
	// Name is the plugin candy key, for diagnostics and the entry's identity. It may be an
	// @github ref with slashes, so it is never used as a path component; the view filename uses
	// its LEAF name, the same keying a baked plugin binary uses.
	Name string
}

// Result is the outcome of Build.
type Result struct {
	// ViewPath is what the caller execs: a hardlink of the payload blob, same inode.
	ViewPath string
	// Digest is the payload blob's content address.
	Digest string
	// Hit reports that the key was already present, so NO `go build` ran. This is the observable
	// a caller keys on: a hit is the ABSENCE of work, never a success exit,
	// because a success exit is also produced by a cache that does nothing at all.
	Hit bool
	// Key is the store key this build was published under.
	Key string
}

// Build resolves D-STORE-4's key for req, serves the entry from the store on a HIT without
// running `go build`, and on a MISS compiles the provider binary, publishes it as a
// content-addressed payload blob, records the keyed entry, and returns a hardlink view.
func Build(ctx context.Context, req Request) (Result, error) {
	store, err := storekit.Open()
	if err != nil {
		return Result{}, fmt.Errorf("plugin %q: opening the build store: %w", req.Name, err)
	}

	key, err := ComputeKey(ctx, req.SrcDir, req.Name)
	if err != nil {
		return Result{}, fmt.Errorf("plugin %q: the key of the build: %w", req.Name, err)
	}
	keyStr := key.String()

	viewPath, verr := viewPathFor(req.Name, keyStr)
	if verr != nil {
		return Result{}, verr
	}

	// Serialize concurrent builds of the SAME key, under the RUNTIME root — never inside the
	// store tree (homes rule; storekit guards the store side). Two builders of the same input set
	// serialize here; different input sets never contend.
	release, lockErr := storekit.LockKey(keyStr, buildLockWait)
	if lockErr != nil {
		return Result{}, fmt.Errorf("plugin %q: acquire build lock: %w", req.Name, lockErr)
	}
	defer func() { _ = release() }()

	// HIT — under the lock, so a concurrent builder of the same key cannot observe a
	// half-published view. No `go build` on this path.
	if digest, ok := cached(store, keyStr, viewPath); ok {
		return Result{ViewPath: viewPath, Digest: digest, Hit: true, Key: keyStr}, nil
	}

	target, buildDir := buildTarget(req.SrcDir)
	if err := os.MkdirAll(buildDir, 0o755); err != nil {
		return Result{}, fmt.Errorf("plugin %q: build dir %s: %w", req.Name, buildDir, err)
	}
	staging, serr := storekit.StagingRoot()
	if serr != nil {
		return Result{}, fmt.Errorf("plugin %q: %w", req.Name, serr)
	}
	work, serr := os.MkdirTemp(staging, "build-*")
	if serr != nil {
		return Result{}, fmt.Errorf("plugin %q: %w", req.Name, serr)
	}
	defer func() { _ = os.RemoveAll(work) }()
	built := filepath.Join(work, "plugin")
	cmd := exec.CommandContext(ctx, "go", "build", "-buildvcs=false", "-trimpath", "-o", built, target)
	cmd.Dir = req.SrcDir
	cmd.Env = buildEnvFor(os.Environ())
	if out, berr := cmd.CombinedOutput(); berr != nil {
		return Result{}, fmt.Errorf("plugin %q: go build in %s: %w\n%s", req.Name, req.SrcDir, berr, out)
	}

	written, werr := store.Writing()
	if werr != nil {
		return Result{}, fmt.Errorf("plugin %q: %w", req.Name, werr)
	}
	defer func() { _ = written() }()
	payloadDigest, perr := store.AddFile(built, "")
	if perr != nil {
		return Result{}, fmt.Errorf("plugin %q: publish payload blob: %w", req.Name, perr)
	}

	// Publish the view as a HARDLINK of the payload blob, which is executable. A link failure
	// is a hard error by design (no copy fallback).
	if err := linkView(store, payloadDigest, viewPath); err != nil {
		return Result{}, fmt.Errorf("plugin %q: link view %s: %w", req.Name, viewPath, err)
	}
	// PutEntry writes the record and the manifest of the entry, and names the manifest in the index. The annotations go
	// into the record, so they are outside the program and its digest (D-STORE-6).
	if _, eerr := store.PutEntry(storekit.Entry{
		Key:       keyStr,
		MediaType: MediaTypePluginBinary,
		Payload:   payloadDigest,
		Annotations: map[string]string{
			"ai.opencharly.plugin.name":       filepath.Base(req.SrcDir),
			"ai.opencharly.build.toolchain":   key.Toolchain,
			"ai.opencharly.build.go_sum":      key.GoSum,
			"ai.opencharly.build.key_version": keyVersion,
		},
	}); eerr != nil {
		return Result{}, fmt.Errorf("plugin %q: record entry: %w", req.Name, eerr)
	}

	return Result{ViewPath: viewPath, Digest: payloadDigest, Hit: false, Key: keyStr}, nil
}

// cached returns the program the store has under a key, with its view in place. A program that is damaged, or has no
// view and can get none, counts as none and is built again.
func cached(store *storekit.Store, key, viewPath string) (string, bool) {
	entry, ok, err := store.LookupEntry(key)
	if err != nil || !ok || entry.Payload == "" {
		return "", false
	}
	if whole, err := store.Intact(entry.Payload); err != nil || !whole {
		return "", false
	}
	return entry.Payload, linkView(store, entry.Payload, viewPath) == nil
}

// ComputeKey derives D-STORE-4's key from a plugin candy's resolved source directory AND the
// plugin's identity.
//
// The name is REQUIRED, see Key.Plugin.
func ComputeKey(ctx context.Context, srcDir, name string) (Key, error) {
	roots, err := sourceRoots(ctx, srcDir)
	if err != nil {
		return Key{}, err
	}
	h := sha256.New()
	fmt.Fprintf(h, "%s\n", keyVersion)
	for _, root := range roots {
		// The root's own PATH is deliberately NOT hashed, only its name and its content, so two worktrees whose
		// directories have the same name and content key alike.
		fmt.Fprintf(h, "root:%s\n", filepath.Base(root))
		if herr := hashDirContent(h, root); herr != nil {
			return Key{}, fmt.Errorf("hashing %s: %w", root, herr)
		}
	}
	goSum, err := hashFile(filepath.Join(srcDir, "go.sum"))
	if err != nil {
		return Key{}, err
	}
	// go itself says what it builds with, so what `go env -w` keeps in a file counts as well.
	var settings map[string]string
	if err := askGo(ctx, srcDir, &settings, append([]string{"env", "-json", "GOVERSION"}, buildEnvKeys...)...); err != nil {
		return Key{}, err
	}
	return Key{
		Plugin:       SafePluginBinName(filepath.Base(name)),
		ModuleSource: hex.EncodeToString(h.Sum(nil)),
		GoSum:        goSum,
		Toolchain:    settings["GOVERSION"],
		BuildEnv:     envComponents(srcDir, settings),
	}, nil
}

// sourceRoots returns srcDir and each directory that its go.mod has in the place of a module. The go.mod of such a
// module replaces nothing in this build, so go does not read its replacements, and neither does this. A directory under
// development has edits nobody committed: what is in it counts, not its version.
func sourceRoots(ctx context.Context, srcDir string) ([]string, error) {
	top, err := filepath.Abs(srcDir)
	if err != nil {
		return nil, err
	}
	var module struct {
		Replace []struct {
			New struct{ Path, Version string }
		}
	}
	if err := askGo(ctx, top, &module, "mod", "edit", "-json", "go.mod"); err != nil {
		return nil, err
	}
	roots := []string{top}
	for _, replace := range module.Replace {
		dir := replace.New.Path
		if replace.New.Version != "" {
			continue // another module, which go.sum pins
		}
		if !filepath.IsAbs(dir) {
			dir = filepath.Join(top, dir)
		}
		if !slices.Contains(roots, dir) {
			roots = append(roots, dir)
		}
	}
	return roots, nil
}

// askGo runs a command of go in a directory, as a build there would run it, and reads the JSON it prints.
func askGo(ctx context.Context, dir string, into any, args ...string) error {
	ask := exec.CommandContext(ctx, "go", args...)
	ask.Dir, ask.Env = dir, buildEnvFor(os.Environ())
	said, err := ask.Output()
	if exit, ok := errors.AsType[*exec.ExitError](err); ok {
		err = fmt.Errorf("%w: %s", err, bytes.TrimSpace(exit.Stderr))
	}
	if err == nil {
		err = json.Unmarshal(said, into)
	}
	if err != nil {
		return fmt.Errorf("go %s in %s: %w", strings.Join(args[:2], " "), dir, err)
	}
	return nil
}

// hashDirContent feeds every directory and regular file under root into h: its path below root, and the bytes of a file.
// Go compiles what is behind a link, so a link to a file counts as that file, and a link to a directory as its text and
// what is in the directory, wherever that stands. Each directory is read once and has a number, which stands for it
// where it is met again. A link to nothing counts as its text, and what the user cannot read as its path: the build says so if it
// needs it. The mode of a file stays out: `go build` does not read it, and a view from the store does not have it.
//
// .git is skipped, the directory and the file that a worktree or a submodule has in its place: it says nothing about the
// bytes the compiler reads, and the file names a place on this host. A submodule bump still invalidates, because it
// rewrites the WORKING TREE this walk hashes.
func hashDirContent(h io.Writer, root string) error {
	top, err := filepath.EvalSymlinks(root)
	if err != nil {
		return err
	}
	return hashTree(h, top, map[string]int{})
}

// hashTree is hashDirContent for a root without a link in its path. seen has the number of each directory that was read.
func hashTree(h io.Writer, root string, seen map[string]int) error {
	return filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		rel, relErr := filepath.Rel(root, path)
		if relErr != nil {
			return relErr
		}
		if errors.Is(err, fs.ErrPermission) {
			fmt.Fprintf(h, "unreadable %s\n", rel)
			return nil
		}
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == ".git" {
				return filepath.SkipDir
			}
			n, read := seen[path]
			if !read {
				n = len(seen)
				seen[path] = n
			}
			fmt.Fprintf(h, "D %s %d\n", rel, n)
			if read {
				return filepath.SkipDir
			}
			return nil
		}
		switch {
		case d.Name() == ".git":
		case d.Type()&os.ModeSymlink != 0:
			return hashLink(h, path, rel, seen)
		case d.Type().IsRegular():
			sum, err := hashFile(path)
			if errors.Is(err, fs.ErrPermission) {
				sum, err = "unreadable", nil
			}
			if err != nil {
				return err
			}
			fmt.Fprintf(h, "F %s %s\n", rel, sum)
		}
		return nil
	})
}

func hashLink(h io.Writer, path, rel string, seen map[string]int) error {
	text, err := os.Readlink(path)
	if errors.Is(err, fs.ErrPermission) {
		fmt.Fprintf(h, "unreadable %s\n", rel)
		return nil
	}
	if err != nil {
		return err
	}
	there, err := os.Stat(path)
	if err == nil && there.Mode().IsRegular() {
		if sum, err := hashFile(path); err == nil {
			fmt.Fprintf(h, "F %s %s\n", rel, sum)
			return nil
		} else if !errors.Is(err, fs.ErrPermission) {
			return err
		}
	}
	fmt.Fprintf(h, "L %s %s\n", rel, text)
	if err != nil || !there.IsDir() {
		return nil
	}
	behind, err := filepath.EvalSymlinks(path)
	if err != nil {
		return err
	}
	if err := hashTree(h, behind, seen); err != nil {
		return err
	}
	fmt.Fprintln(h, "end") // so a file there never counts as one beside the link
	return nil
}

// hashFile digests one file's bytes; a missing file hashes as empty rather than erroring, so a
// plugin module without a go.sum still keys deterministically.
func hashFile(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return "", nil
		}
		return "", err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

// envComponents takes the settings of the key out of what go said.
//
// GOFLAGS may carry PATHS, and a key with a machine-specific path makes the same input at two
// locations key differently, so it goes through goflagsIdentity.
func envComponents(srcDir string, settings map[string]string) map[string]string {
	out := make(map[string]string, len(buildEnvKeys))
	for _, key := range buildEnvKeys {
		out[key] = settings[key]
	}
	out["GOFLAGS"] = goflagsIdentity(srcDir, out["GOFLAGS"])
	return out
}

// goflagsIdentity renders GOFLAGS as a CONTENT identity: every flag and value is kept verbatim,
// EXCEPT that an absolute path of an existing FILESYSTEM ENTRY is replaced by that entry's
// content identity. A relative value stays, with the content of the entry it names in srcDir beside it.
//
// The rule is "an absolute path of something that exists contributes its content, never its location", applied MECHANICALLY
// to any flag — not to the handful of flags we happen to know about today (`-overlay`, `-modfile`,
// `-pkgdir`). A future Go release adding another path-valued flag is therefore covered without an edit
// here, which is the whole point of stating it as a rule rather than a list.
//
// A FILE contributes its content digest; a DIRECTORY contributes a TREE digest (the path
// and content hashDirContent uses for the module source, with no absolute path in it) —
// because `go build` accepts directory-valued flags that change the build (`-pkgdir` holds compiled
// packages), and a directory left verbatim would re-embed a path through the very rule meant to remove
// them.
//
// The trigger is deliberately conservative: only a `-flag=value` form whose value EXISTS ON DISK gets
// a content identity. A value that does not exist is left verbatim, so its location is in the key: that can
// only cost a needless rebuild, never a wrong hit. A file that
// exists but cannot be read is named (`unreadable:<digest>`), never silently dropped, and what cannot be read in a
// directory counts by its path below it. What such a file names in turn is not read: neither the files of an `-overlay` nor the directories that a `-modfile` replaces modules with.
func goflagsIdentity(srcDir, value string) string {
	v := strings.TrimSpace(value)
	if v == "" {
		return ""
	}
	fields := goflagsFields(v)
	out := make([]string, 0, len(fields))
	for _, f := range fields {
		name, val, ok := strings.Cut(f, "=")
		if !ok || !strings.HasPrefix(name, "-") || val == "" {
			out = append(out, f)
			continue
		}
		// go build runs in srcDir. A relative value holds no place of its own, so it stays beside its content: it may be
		// a word, such as a build tag, that a directory there has for a name.
		if !filepath.IsAbs(val) {
			name, val = f+"@", filepath.Join(srcDir, val)
		}
		st, err := os.Stat(val)
		if err != nil {
			out = append(out, f)
			continue
		}
		identity, ierr := pathContentIdentity(val, st.IsDir())
		if ierr != nil {
			sum := sha256.Sum256([]byte(val))
			out = append(out, name+"=unreadable:"+hex.EncodeToString(sum[:8]))
			continue
		}
		out = append(out, name+"="+identity)
	}
	for i, field := range out {
		out[i] = strconv.Quote(field) // so it stays clear where a flag with a space in it ends
	}
	return strings.Join(out, " ")
}

// goflagsFields splits GOFLAGS as go does: at spaces, but a flag that begins with a quote goes to the next such quote.
func goflagsFields(v string) (fields []string) {
	const space = " \t\r\n"
	for v = strings.Trim(v, space); v != ""; v = strings.Trim(v, space) {
		if quote := v[0]; quote == '\'' || quote == '"' {
			field, rest, _ := strings.Cut(v[1:], string(quote))
			fields, v = append(fields, field), rest
			continue
		}
		end := strings.IndexAny(v, space)
		if end < 0 {
			end = len(v)
		}
		fields, v = append(fields, v[:end]), v[end:]
	}
	return fields
}

// pathContentIdentity renders an existing filesystem entry as a CONTENT identity with nothing but
// content in it: a file by its content digest, a directory by a TREE digest over its entries (relative
// path and content, by hashDirContent).
//
// NO NAME PARTICIPATES, not even the basename. A directory's name is location, not content: including
// it would make `-pkgdir=/a/foo` and `-pkgdir=/b/bar` with byte-identical trees key differently — a
// false miss. A caller wanting the name for diagnostics can take it from the path it already holds.
//
// It does NOT go through the store to reuse its tree idiom, deliberately: computing a cache KEY must
// have NO SIDE EFFECT, and the store's tree primitive PUBLISHES into the store. A key computation that
// wrote blobs nothing asked for would populate the store from a pure lookup — invisible to any test
// that only inspects the returned key.
func pathContentIdentity(path string, isDir bool) (string, error) {
	if !isDir {
		data, err := os.ReadFile(path)
		if err != nil {
			return "", err
		}
		sum := sha256.Sum256(data)
		return "content:" + hex.EncodeToString(sum[:16]), nil
	}
	h := sha256.New()
	if err := hashDirContent(h, path); err != nil {
		return "", err
	}
	return "tree:" + hex.EncodeToString(h.Sum(nil)[:16]), nil
}

// buildEnvFor is the environment a plugin build runs under. It forces GOWORK=off: an
// out-of-process plugin binary builds STANDALONE in the candy's own module, never in a repo
// workspace, so a repo-root go.work listing only the COMPILED-IN plugin candies cannot reject a
// non-member candy directory.
func buildEnvFor(env []string) []string {
	out := make([]string, 0, len(env)+1)
	for _, e := range env {
		if strings.HasPrefix(e, "GOWORK=") {
			continue
		}
		out = append(out, e)
	}
	return append(out, "GOWORK=off")
}

// buildTarget picks the build target: the conventional ./cmd/serve shim when the candy has one
// (the importable provider package sits at the candy root for the in-proc placement; the shim
// wraps it for the out-of-process one), else the candy root for a candy that has not adopted the
// shim layout.
func buildTarget(srcDir string) (target, buildDir string) {
	if st, err := os.Stat(filepath.Join(srcDir, "cmd", "serve")); err == nil && st.IsDir() {
		return "./cmd/serve", srcDir
	}
	return ".", srcDir
}

// SafePluginBinName flattens a candy key (which may be an @github ref with slashes/colons) to a
// single filesystem-safe component. Exported because
// sdk/deploykit/bake_plugins.go needs the same flattening for the baked binary's filename.
func SafePluginBinName(name string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '-':
			return r
		}
		return '_'
	}, name)
}

// viewPathFor returns the path of a plugin's binary, beside the store. Its name has the last part of the plugin's
// name, as a key may be a reference with slashes.
func viewPathFor(name, key string) (string, error) {
	dir, err := storekit.CacheSubdir(viewDirName)
	if err != nil {
		return "", fmt.Errorf("plugin %q: %w", name, err)
	}
	leaf := SafePluginBinName(filepath.Base(name))
	sum := sha256.Sum256([]byte(key))
	return filepath.Join(dir, leaf+"-"+hex.EncodeToString(sum[:8])), nil
}

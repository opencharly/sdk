package deploykit

import (
	"context"
	"crypto/rand"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/opencharly/sdk/kit"
	specexec "github.com/opencharly/spec/exec"
	"github.com/opencharly/spec/spec"
)

// containerExec hands the walk's calls to the executor a deployment uses.
type containerExec struct {
	kit.DeployExecutor
	nested *specexec.NestedExecutor
}

func (e containerExec) RunSystem(ctx context.Context, script string, _ []byte) error {
	return e.nested.RunSystem(ctx, script, spec.EmitOpts{})
}

func (e containerExec) RunUser(ctx context.Context, script string, _ []byte) error {
	return e.nested.RunUser(ctx, script, spec.EmitOpts{})
}

func (e containerExec) RunCapture(ctx context.Context, script string) (string, string, int, error) {
	return e.nested.RunCapture(ctx, script)
}

func (e containerExec) PutFile(ctx context.Context, dest string, body []byte, mode uint32, root bool) error {
	dir, err := os.MkdirTemp("", "put")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	local := filepath.Join(dir, "body")
	if err := os.WriteFile(local, body, 0o600); err != nil {
		return err
	}
	return e.nested.PutFile(ctx, local, dest, mode, root, spec.EmitOpts{})
}

// ownerBase is a box whose user has neither the usual name nor the usual id, whose ~/.ssh is
// private, and which holds an archive carrying the ids of a user it does not have.
// Its last step is a here-document, the form of every step charly emits, so an engine too old for
// that form fails here and not in the comparison.
const ownerBase = `FROM docker.io/library/alpine:3.22
RUN apk add -q sudo curl tar && adduser -D -u 1234 dev && adduser -D -H -u 4000 app && chmod 0755 /home/dev && echo 'dev ALL=(ALL) NOPASSWD: ALL' > /etc/sudoers.d/dev
RUN install -d -m0700 -o dev -g dev /home/dev/.ssh && printf payload > /srv/payload
RUN sh <<'EOF'
set -e
mkdir -p /srv/shared
echo x > /srv/shared/kept
mkdir /tmp/a
echo x > /tmp/a/inner
tar -C /tmp/a --owner=4242 --group=4242 -czf /srv/a.tar.gz .
chmod 0644 /srv/*
EOF
`

// TestFilesBelongToTheSameAccountBuiltAndLive applies one candy by a real image build and by the
// live walk on a real container, and compares whose every path is, and its mode (D-IR-3, D-IR-8).
func TestFilesBelongToTheSameAccountBuiltAndLive(t *testing.T) {
	ctx := context.Background()
	if _, err := exec.LookPath("podman"); err != nil {
		t.Skip("podman is not installed")
	}
	id := strings.ToLower(rand.Text())
	base, built, live := "localhost/owner-base-"+id, "localhost/owner-built-"+id, "owner-live-"+id
	t.Cleanup(func() {
		_ = exec.Command("podman", "rm", "-f", "-t0", live).Run()
		_ = exec.Command("podman", "rmi", "-f", built, base).Run()
	})
	dir := t.TempDir()
	build := func(tag, containerfile string) (string, bool) {
		if err := os.WriteFile(filepath.Join(dir, "Containerfile"), []byte(containerfile), 0o600); err != nil {
			t.Fatal(err)
		}
		out, exit, stderr := hostRun(t, ctx, "podman", "build", "--layers=false", "-t", tag, "-f", filepath.Join(dir, "Containerfile"), dir)
		return out + stderr, exit == 0
	}
	if out, ok := build(base, ownerBase); !ok {
		t.Skipf("this podman cannot build the test's base image, which needs the network and here-document steps: %s", out)
	}
	img := testResolvedBox()
	img.User, img.UID, img.GID, img.Home = "dev", 1234, 1234, "/home/dev"
	if out, exit, stderr := hostRun(t, ctx, "podman", "run", "-d", "--name", live, base, "sleep", "600"); exit != 0 {
		t.Fatal(out, stderr)
	}
	venue := containerExec{nested: &specexec.NestedExecutor{
		Parent: specexec.ShellExecutor{},
		Jump:   specexec.NestedJump{Kind: specexec.JumpContainerExec, Engine: "podman", Target: live, User: "1234:1234", Home: "/home/dev"},
	}}
	render := fakeRenderSeam{body: "a: 1\n"}
	walk := func(layer CandyModel) error {
		steps := CompileFileSteps(layer, img, HostContext{MachineVenue: true})
		runs, err := CompileRunSteps(layer, img, HostContext{MachineVenue: true})
		if err != nil {
			t.Fatal(err)
		}
		view := spec.WireView(&spec.InstallPlan{Steps: append(steps, runs...)})
		_, err = kit.WalkPlans(ctx, venue, []spec.InstallPlanView{view}, kit.WalkOpts{Render: render})
		return err
	}
	image := func(layer CandyModel) (string, bool) {
		var b strings.Builder
		b.WriteString("FROM " + base + " AS probe\nFROM " + base + "\n")
		EmitVarsEnv(&b, layer.Vars())
		g := &Generator{Dir: dir, Render: render}
		if _, err := g.emitContent(&b, layer, img, dir, "."); err != nil {
			t.Fatal(err)
		}
		return build(built, b.String())
	}

	text := "hello\n"
	content := func(scope string) spec.File { return spec.File{Content: &text, Scope: scope} }
	payload := &spec.Download{Url: "file:///srv/payload", Sha256: "sha256:239f59ed55e737c77147cf55ad0c1b030b6d7ee748a7426952f9b852d5a935e5"}
	archive, exit, stderr := hostRun(t, ctx, "podman", "exec", live, "sha256sum", "/srv/a.tar.gz")
	if exit != 0 {
		t.Fatal(stderr)
	}
	unpack := &spec.Download{Url: "file:///srv/a.tar.gz", Sha256: spec.Sha256("sha256:" + strings.Fields(archive)[0])}
	steps := []spec.Step{
		{Run: "as the user", Command: "touch /tmp/ran-user", Scope: "user"},
		{Run: "as root", Command: "touch /tmp/ran-system"},
		{Run: "guarded", Command: "touch /tmp/guard-ignored", Guard: &spec.Guard{Creates: "/etc/system-${BUILD_ARCH}/content"}},
		{Run: "write", Scope: "user", Render: &spec.Render{Schema: "#X", RenderFields: spec.RenderFields{Config: map[string]any{}, Out: "${HOME}/render/a/out.yaml"}}},
		{Run: "write for root", Render: &spec.Render{Schema: "#X", RenderFields: spec.RenderFields{Config: map[string]any{}, Out: "/etc/render/a/out.yaml"}}},
	}
	layer := testCandy("probe", spec.CandyModel{
		Vars: map[string]string{"APP": "/srv/app"},
		File: map[string]spec.File{
			"${HOME}/user/a/content":            content("user"),
			"${HOME}/system/a/content":          content(""),
			"${HOME}/.ssh/config":               content("user"),
			"${HOME}/.ssh/link":                 {Link: "${HOME}/user/a/content", Scope: "user"},
			"${HOME}/dir/a":                     {Dir: true, Mode: "0750", Scope: "user"},
			"${HOME}/got/a/payload":             {Download: payload, Scope: "user"},
			"${HOME}/tree/a":                    {Extract: unpack, Scope: "user"},
			"/tmp/${USER}-${UID}-${GID}":        content("user"),
			"/etc/owned/a/content":              {Content: &text, Owner: "app"},
			"${HOME}/owned/content":             {Content: &text, Owner: "app"},
			"/etc/owned/dir":                    {Dir: true, Mode: "0700", Owner: "app"},
			"/etc/owned/link":                   {Link: "/srv/payload", Owner: "app"},
			"/etc/owned/payload":                {Download: payload, Owner: "app"},
			"/etc/owned/tree":                   {Extract: unpack, Mode: "0750", Owner: "app"},
			"/srv/shared":                       {Extract: unpack, Owner: "app"},
			"/etc/system-tree":                  {Extract: unpack},
			"${HOME}/${BUILD_ARCH}/content":     content("user"),
			"/etc/system-${BUILD_ARCH}/content": content(""),
			"${APP}/${ARCH}/content":            content("system"),
			"/etc/link-${BUILD_ARCH}":           {Link: "/srv/${ARCH}"},
		},
		Step: steps, RunOps: steps,
	}, spec.CandyView{})
	if out, ok := image(layer); !ok {
		t.Fatalf("image build: %s", out)
	}
	if err := walk(layer); err != nil {
		t.Fatalf("live install: %v", err)
	}
	const show = `cd / && find home etc/link-* etc/system-* etc/render etc/owned srv/app srv/shared tmp -exec stat -c '%n %U %a' {} +; for l in home/dev/.ssh/link etc/link-*; do readlink "$l"; done; find / -xdev -name '*$*'`
	list := func(args ...string) []string {
		out, exit, stderr := hostRun(t, ctx, "podman", append(args, "sh", "-c", show)...)
		if exit != 0 {
			t.Fatal(stderr)
		}
		return slices.Sorted(strings.Lines(out))
	}
	inImage := list("run", "--rm", "-u", "0", built)
	inVenue := list("exec", "-u", "0", live)
	if !slices.Equal(inImage, inVenue) {
		t.Errorf("image build:\n%s\nlive install:\n%s", strings.Join(inImage, ""), strings.Join(inVenue, ""))
	}
	got := strings.Join(inImage, "")
	t.Logf("whose every path is in the image:\n%s", got)
	for _, want := range []string{
		"home/dev/user dev 755", "home/dev/user/a dev 755", "home/dev/user/a/content dev 644",
		"home/dev/system root 755", "home/dev/system/a/content root 644",
		"home/dev/.ssh dev 700", "home/dev/.ssh/link dev 777", "/home/dev/user/a/content",
		"home/dev/dir dev 755", "home/dev/dir/a dev 750",
		"home/dev/got/a dev 755", "home/dev/got/a/payload dev 644",
		"home/dev/tree/a/inner dev 644", "etc/system-tree/inner root 644",
		"home/dev/render/a/out.yaml dev 644", "etc/render/a/out.yaml root 644",
		"etc/owned root 755", "etc/owned/a root 755", "etc/owned/a/content app 644",
		"home/dev/owned root 755", "home/dev/owned/content app 644",
		"etc/owned/dir app 700", "etc/owned/link app 777", "etc/owned/payload app 644",
		"etc/owned/tree app 750", "etc/owned/tree/inner app 644",
		"srv/shared app 755", "srv/shared/inner app 644", "srv/shared/kept root 644",
		"tmp/dev-1234-1234 dev 644", "tmp/ran-user dev 644", "tmp/ran-system root 644",
	} {
		if !strings.Contains("\n"+got, "\n"+want+"\n") {
			t.Errorf("no line %q in:\n%s", want, got)
		}
	}

	if strings.Contains(got, "guard-ignored") {
		t.Error("a creates: guard whose path exists did not skip its step")
	}

	refused := testCandy("probe", spec.CandyModel{File: map[string]spec.File{"/etc/mine": content("user")}}, spec.CandyView{})
	if _, ok := image(refused); ok {
		t.Error("an image build placed the user's file in root's directory")
	}
	if err := walk(refused); err == nil {
		t.Error("a live install placed the user's file in root's directory")
	}
}

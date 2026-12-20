package loaderkit

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opencharly/sdk"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
	"google.golang.org/grpc"
)

type refsIdentityClient struct {
	pb.CharlyClient
	resolve func(*pb.ResolveInput) (*pb.ResolveOutput, error)
	migrate func(*pb.MigrateInput) (*pb.MigrateOutput, error)
}

func (c refsIdentityClient) Resolve(_ context.Context, in *pb.ResolveInput, _ ...grpc.CallOption) (*pb.ResolveOutput, error) {
	if c.resolve == nil {
		return nil, fmt.Errorf("unexpected resolve")
	}
	return c.resolve(in)
}

func (c refsIdentityClient) Migrate(_ context.Context, in *pb.MigrateInput, _ ...grpc.CallOption) (*pb.MigrateOutput, error) {
	if c.migrate == nil {
		return nil, fmt.Errorf("unexpected migrate")
	}
	return c.migrate(in)
}

func refsTestCtx() context.Context {
	return sdk.ContextWithCallHeader(context.Background(), []byte(`{"call_id":"test-call","key":"test","deadline":"1m","grace":"10s"}`))
}

func refsTestReferences() map[string]spec.Resolved {
	return map[string]spec.Resolved{
		"base": {Kind: "source", Digest: spec.Digest("sha256:" + strings.Repeat("c", 64)), Value: spec.Opaque{"oci": "example/base:1"}},
	}
}

// TestRefsSeamsCarryAuthoredNodeIdentity proves the refs relay leg sends DESIGN's #MigrateInput
// with the caller's authored node identity — never the derived-view cache path.
func TestRefsSeamsCarryAuthoredNodeIdentity(t *testing.T) {
	var migratePayload map[string]json.RawMessage
	client := refsIdentityClient{
		migrate: func(in *pb.MigrateInput) (*pb.MigrateOutput, error) {
			if err := json.Unmarshal(in.GetMigrate(), &migratePayload); err != nil {
				t.Fatal(err)
			}
			return &pb.MigrateOutput{Migrate: []byte(`{"body":{}}`)}, nil
		},
	}
	ex := sdk.NewInProcExecutor(client, "test")
	seams := RefsSeamsFromExecutor(refsTestCtx(), ex, "cache-node", refsTestReferences())

	// DeriveRepoView drives MigrateCache over a private derived-view temp path. The payload's
	// identity must be the authored node, never that path; the path stays inside the body's args.
	cacheDir := filepath.Join(t.TempDir(), "repo@v1")
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cacheDir, "charly.yml"), []byte("repo: o/r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	view, err := DeriveRepoView(cacheDir, seams.MigrateCache)
	if err != nil {
		t.Fatalf("DeriveRepoView: %v", err)
	}
	if view == cacheDir {
		t.Fatal("DeriveRepoView returned the pristine cache path; want a derived view")
	}
	if len(migratePayload) != 2 {
		t.Fatalf("migrate payload = %v, want exactly identity and body (#MigrateInput)", migratePayload)
	}
	var identity string
	if err := json.Unmarshal(migratePayload["identity"], &identity); err != nil {
		t.Fatal(err)
	}
	if identity != "cache-node" {
		t.Fatalf("migrate identity = %q, want authored cache-node, never the derived-view path %q", identity, view)
	}
	var body struct {
		Args []string `json:"args"`
	}
	if err := json.Unmarshal(migratePayload["body"], &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Args) != 4 || body.Args[0] != "--project-only" || body.Args[1] != "--quiet" || body.Args[2] != "--dir" || !strings.HasSuffix(body.Args[3], ".tmp") {
		t.Fatalf("migrate body args = %v, want --project-only --quiet --dir <derived-view.tmp>", body.Args)
	}
}

// TestRefsSeamsRefusePathIdentity proves the cache caller never sends the derived-view path as
// identity: a path fails loudly at the source and no RPC crosses the wire.
func TestRefsSeamsRefusePathIdentity(t *testing.T) {
	sent := 0
	client := refsIdentityClient{migrate: func(*pb.MigrateInput) (*pb.MigrateOutput, error) {
		sent++
		return &pb.MigrateOutput{Migrate: []byte(`{"body":{}}`)}, nil
	}}
	ex := sdk.NewInProcExecutor(client, "test")
	seams := RefsSeamsFromExecutor(refsTestCtx(), ex, "/tmp/derived-view", refsTestReferences())
	if err := seams.MigrateCache("/tmp/derived-view"); err == nil || !strings.Contains(err.Error(), "#Ref") {
		t.Fatalf("MigrateCache with a path identity: err = %v, want a #Ref refusal", err)
	}
	if sent != 0 {
		t.Fatalf("sent %d migrate RPCs with a path identity, want 0", sent)
	}
}

// TestSubstrateResolveCarriesAuthoredNodeIdentity proves the shared substrate-resolve helper sends
// DESIGN's #NodeInput with the caller's authored node identity and linked references.
func TestSubstrateResolveCarriesAuthoredNodeIdentity(t *testing.T) {
	var got spec.NodeInput
	client := refsIdentityClient{resolve: func(in *pb.ResolveInput) (*pb.ResolveOutput, error) {
		if err := json.Unmarshal(in.GetResolve(), &got); err != nil {
			t.Fatal(err)
		}
		return &pb.ResolveOutput{Resolve: []byte(`{"value":{"resolved":{}}}`)}, nil
	}}
	ex := sdk.NewInProcExecutor(client, "test")
	refs := refsTestReferences()
	if _, err := resolveSubstrateViaExecutor(refsTestCtx(), ex, "local", "vm-template", refs, spec.SubstrateTemplateResolveRequest{Local: &spec.LocalResolveInput{Local: json.RawMessage(`{}`)}}); err != nil {
		t.Fatalf("resolveSubstrateViaExecutor: %v", err)
	}
	if got.Identity != "vm-template" {
		t.Fatalf("substrate resolve identity = %q, want authored vm-template", got.Identity)
	}
	if len(got.Reference) != 1 || got.Reference["base"].Kind != "source" {
		t.Fatalf("substrate resolve reference = %+v, want the caller's linked references", got.Reference)
	}
}

// TestRefsSeamsDownloadIsInProcess proves the download leg is the in-process git fetch: it fetches
// a real local repository (git's own insteadOf rewrites the https URL to a file:// directory, with an
// isolated cache) through an executor whose client has no Resolve method, so a download that asked
// a peer for a word would fail.
func TestRefsSeamsDownloadIsInProcess(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "o", "r.git")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = src
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	runGit("init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(src, "charly.yml"), []byte("repo: o/r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", ".")
	runGit("commit", "-q", "-m", "fixture")
	runGit("tag", "v1")
	gitConfig := filepath.Join(root, "gitconfig")
	if err := os.WriteFile(gitConfig, []byte("[url \"file://"+root+"/\"]\n\tinsteadOf = https://github.com/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", gitConfig)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(root, "cache"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "config"))

	ex := sdk.NewInProcExecutor(refsIdentityClient{}, "test")
	seams := RefsSeamsFromExecutor(refsTestCtx(), ex, "cache-node", refsTestReferences())
	dir, err := seams.Downloader.Download("github.com/o/r", "v1")
	if err != nil {
		t.Fatalf("Download: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "charly.yml")); err != nil {
		t.Fatalf("download dir %q has no charly.yml: %v", dir, err)
	}
}

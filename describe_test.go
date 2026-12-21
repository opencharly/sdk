package sdk

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"os/exec"
	"reflect"
	"strings"
	"syscall"
	"testing"

	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
	"github.com/opencharly/spec/transport"
)

func cleanDescribe() spec.DescribeOutput {
	d := spec.DescribeOutput{Module: "github.com/opencharly/plugin-clean"}
	d.Method.Subcommand = map[string][]spec.Word{"clean": {"run"}}
	return d
}

func TestDescribeNamesModuleAndMethodsOnly(t *testing.T) {
	out, err := NewMeta(cleanDescribe()).Describe(context.Background(), &pb.Empty{})
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(out.GetDescribe(), &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"module": "github.com/opencharly/plugin-clean",
		"method": map[string]any{"subcommand": map[string]any{"clean": []any{"run"}}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("describe answered %v, want %v", got, want)
	}
}

func TestDescribeRefusesWhatIsNotADescribeOutput(t *testing.T) {
	noModule := cleanDescribe()
	noModule.Module = ""
	twice := cleanDescribe()
	twice.Method.Subcommand["clean"] = []spec.Word{"run", "run"}
	otherRole := cleanDescribe()
	otherRole.Method.Subcommand["clean"] = []spec.Word{"build"}
	for name, c := range map[string]struct {
		in    spec.DescribeOutput
		field string
	}{
		"no module":              {noModule, "module"},
		"a method listed twice":  {twice, "clean"},
		"a method of a kind key": {otherRole, "clean"},
	} {
		out, err := NewMeta(c.in).Describe(context.Background(), &pb.Empty{})
		if err == nil {
			t.Fatalf("%s: answered %s", name, out.GetDescribe())
		}
		if !strings.Contains(err.Error(), c.field) {
			t.Errorf("%s: the refusal does not name %q: %v", name, c.field, err)
		}
	}
}

// describeChildEnv marks the test binary as the plugin process of TestAStartedPluginAnswersDescribe.
const describeChildEnv = "SDK_DESCRIBE_CHILD"

// TestAStartedPluginAnswersDescribe starts a plugin as core does (D-PROTO-2): a process that serves
// on the descriptor it inherits and is asked `describe` over it.
func TestAStartedPluginAnswersDescribe(t *testing.T) {
	if os.Getenv(describeChildEnv) != "" {
		Main(NewMeta(cleanDescribe()), nil)
		return
	}
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	if err != nil {
		t.Fatalf("socketpair: %v", err)
	}
	coreEnd, pluginEnd := os.NewFile(uintptr(fds[0]), "core"), os.NewFile(uintptr(fds[1]), "plugin")
	conn, err := net.FileConn(coreEnd)
	_ = coreEnd.Close()
	if err != nil {
		t.Fatalf("connect the core end: %v", err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestAStartedPluginAnswersDescribe$")
	cmd.Env = []string{describeChildEnv + "=1", transport.PluginSocketEnv + "=3"}
	cmd.ExtraFiles = []*os.File{pluginEnd}
	if err := cmd.Start(); err != nil {
		t.Fatalf("start the plugin: %v", err)
	}
	_ = pluginEnd.Close()
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	plugin, err := transport.Connect(conn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { _ = plugin.Close() })
	out, err := plugin.Charly.Describe(t.Context(), &pb.Empty{})
	if err != nil {
		t.Fatalf("describe: %v", err)
	}
	var got spec.DescribeOutput
	if err := DecodeGeneratedJSON("#DescribeOutput", out.GetDescribe(), &got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, cleanDescribe()) {
		t.Fatalf("the started plugin answered %+v, want %+v", got, cleanDescribe())
	}
}

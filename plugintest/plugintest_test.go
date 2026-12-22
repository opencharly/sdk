package plugintest_test

import (
	"testing"

	"github.com/opencharly/sdk/plugintest"
	pb "github.com/opencharly/spec/proto"
)

func TestAStartedPluginAnswersAndHoldsOnlyTheSockets(t *testing.T) {
	t.Setenv("PLUGINTEST_LEAK", "1")
	c := plugintest.Start(t, "./testdata/probe", nil)

	d, err := c.Describe(t.Context(), &pb.Empty{})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(d.GetDescribe()), `{"module":"example.com/probe","method":{"verb":{"probe":["check"]}}}`; got != want {
		t.Errorf("describe answered %s, want %s", got, want)
	}

	out, err := c.Check(t.Context(), &pb.CheckInput{})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(out.GetCheck()), `["CHARLY_PLUGIN_SOCKET=3","CHARLY_HOST_SOCKET=4"]`; got != want {
		t.Errorf("the plugin's environment is %s, want %s", got, want)
	}
}

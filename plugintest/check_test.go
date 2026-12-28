package plugintest_test

import (
	"strings"
	"testing"

	"github.com/opencharly/sdk/plugintest"
)

func TestAVerbObservesInTheVenue(t *testing.T) {
	venue := plugintest.NewVenue("")
	plugin := plugintest.Start(t, "./testdata/verb", venue)

	const script = "echo out\necho err >&2; exit 3"
	seen, failed := plugintest.Check(t.Context(), t, plugin, "script", map[string]any{"script": script}, map[string]any{"run_as": "postgres"})
	if failed != "" || seen.ExitStatus != 3 || seen.Stdout != "out\n" || seen.Stderr != "err\n" {
		t.Errorf("observed %+v, error %q; want exit status 3, out and err", seen, failed)
	}
	asked := venue.Asked()
	if len(asked) != 1 || asked[0].Run_as != "postgres" || string(asked[0].Command[2]) != script {
		t.Errorf("the venue was asked for %+v", asked)
	}
	if again := venue.Asked(); again != nil {
		t.Errorf("a request is returned twice: %+v", again)
	}

	for name, c := range map[string]struct {
		input any
		want  string
	}{
		"the verb observed nothing": {map[string]any{}, "not_found: there is no script"},
		"the input is no such type": {map[string]any{"script": 5}, "invalid: check input: #ScriptCheck: script: "},
		"a field it does not have":  {map[string]any{"script": "true", "bogus": 1}, "invalid: check input: #ScriptCheck: bogus: "},
		"the input is a text":       {"text", "invalid: check input: #ScriptCheck: "},
	} {
		if seen, failed := plugintest.Check(t.Context(), t, plugin, "script", c.input, nil); !strings.HasPrefix(failed, c.want) {
			t.Errorf("%s: observed %+v, error %q, want %q", name, seen, failed, c.want)
		}
	}
	if asked := venue.Asked(); asked != nil {
		t.Errorf("a check that failed before ran %+v", asked)
	}
}

func TestAVenueWithoutTheAccessRunsNothing(t *testing.T) {
	plugin := plugintest.Start(t, "./testdata/verb", plugintest.NewVenue("venue shell does not serve exec"))
	seen, failed := plugintest.Check(t.Context(), t, plugin, "script", map[string]any{"script": "true"}, nil)
	if !strings.HasPrefix(failed, "invalid: ") || seen.ExitStatus != 0 || seen.Stdout != "" {
		t.Errorf("observed %+v, error %q; want invalid", seen, failed)
	}
}

func TestAVerbReachesAnEndpointOfTheStack(t *testing.T) {
	venue := plugintest.NewVenue("")
	venue.Listen("db.internal:5432", "127.0.0.1:41000")
	plugin := plugintest.Start(t, "./testdata/verb", venue)
	with := map[string]any{"dial_timeout": "2s", "endpoint": map[string]any{
		"db":  map[string]any{"port": 5432, "host": "db.internal", "transport": "tcp"},
		"web": map[string]any{"port": 8080, "host": "127.0.0.1", "transport": "tcp"},
	}}
	for name, want := range map[string]string{"db": "127.0.0.1:41000 in 2s", "web": "127.0.0.1:8080 in 2s"} {
		if seen, failed := plugintest.Check(t.Context(), t, plugin, "script", map[string]any{"endpoint": name}, with); failed != "" || seen.Stdout != want {
			t.Errorf("%s: observed %+v, error %q, want %s", name, seen, failed, want)
		}
	}
	if seen, failed := plugintest.Check(t.Context(), t, plugin, "script", map[string]any{"endpoint": "mail"}, with); !strings.HasPrefix(failed, `invalid: no endpoint "mail"`) {
		t.Errorf("an endpoint nobody provides: observed %+v, error %q", seen, failed)
	}

	closed := plugintest.Start(t, "./testdata/verb", plugintest.NewVenue("venue shell does not serve forward"))
	if seen, failed := plugintest.Check(t.Context(), t, closed, "script", map[string]any{"endpoint": "db"}, with); !strings.HasPrefix(failed, "invalid: ") {
		t.Errorf("a venue without forward: observed %+v, error %q", seen, failed)
	}
}

func TestAVerbKnowsTheOperatingSystemOfTheCheck(t *testing.T) {
	plugin := plugintest.Start(t, "./testdata/verb", plugintest.NewVenue(""))
	for want, with := range map[string]map[string]any{
		"[cachyos arch]": {"os": []string{"cachyos", "arch"}},
		"[]":             nil,
	} {
		if seen, failed := plugintest.Check(t.Context(), t, plugin, "script", map[string]any{"os": true}, with); failed != "" || seen.Stdout != want {
			t.Errorf("observed %+v, error %q, want %s", seen, failed, want)
		}
	}
}

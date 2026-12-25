package githubkit

import (
	"context"
	"net/http"
	"testing"
)

func TestCallerInvalidAPIPathIsRefusedBeforeTransport(t *testing.T) {
	for _, path := range []string{
		"", "x", "https://invalid.example/x", "//invalid.example/x", "///x",
		"/x?since=%GG&per_page=1", "/x?since=2026-12-23T09:00:00Z;per_page=1", "/x?per_page=1#fragment",
	} {
		for _, method := range []string{"all", "page", "get", "diff"} {
			t.Run(method+path, func(t *testing.T) {
				calls := 0
				useFixture(t, func(r *http.Request) (*http.Response, error) {
					calls++
					return fixtureResponse(200, "[]", nil), nil
				})
				var err error
				switch method {
				case "all":
					_, err = All[struct{}](context.Background(), &Client{}, path)
				case "page":
					_, err = ReadPage[struct{}](context.Background(), &Client{}, path, "")
				case "get":
					var out []struct{}
					err = (&Client{}).Get(context.Background(), path, &out)
				case "diff":
					_, err = (&Client{}).Diff(context.Background(), path)
				}
				if err == nil || calls != 0 {
					t.Fatalf("invalid input reached transport: calls=%d err=%v", calls, err)
				}
			})
		}
	}
}

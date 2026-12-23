package githubkit

import (
	"context"
	"errors"
	"net/http"
	"os"
	"strings"
	"testing"
)

// client reads GitHub itself. Without a token the address's small shared quota would decide the result,
// so the test is skipped.
func client(t *testing.T) *Client {
	t.Helper()
	token := os.Getenv("GITHUB_TOKEN")
	if token == "" {
		t.Skip("GITHUB_TOKEN is not set: GitHub is not read")
	}
	return &Client{Token: token}
}

// A merged pull request with 291 changed files, so more than one page of 100.
const large = "/repos/opencharly/charly/pulls/1701"

func TestGetDecodesADocument(t *testing.T) {
	var pull struct {
		Number int
		Merged bool
	}
	if err := client(t).Get(t.Context(), large, &pull); err != nil {
		t.Fatal(err)
	}
	if pull.Number != 1701 || !pull.Merged {
		t.Errorf("read %+v", pull)
	}
}

func TestAllReadsEveryPage(t *testing.T) {
	c := client(t)
	var pull struct {
		ChangedFiles int `json:"changed_files"`
	}
	if err := c.Get(t.Context(), large, &pull); err != nil {
		t.Fatal(err)
	}
	type file struct{ Filename string }
	files, err := All[file](t.Context(), c, large+"/files")
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, f := range files {
		names[f.Filename] = true
	}
	if pull.ChangedFiles <= 100 || len(names) != pull.ChangedFiles || len(files) != pull.ChangedFiles {
		t.Errorf("%d entries, %d names, and the pull request has %d files", len(files), len(names), pull.ChangedFiles)
	}
}

func TestAllKeepsTheQueryOfItsCaller(t *testing.T) {
	type file struct{ Filename string }
	files, err := All[file](t.Context(), client(t), large+"/files?per_page=100&page=3")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 91 {
		t.Errorf("the third page of 291 files has %d", len(files))
	}
}

func TestDiffIsTheUnifiedDiff(t *testing.T) {
	diff, err := client(t).Diff(t.Context(), "/repos/opencharly/sdk/pulls/1020")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(diff, "diff --git a/") || !strings.Contains(diff, "\n@@ ") {
		t.Errorf("no unified diff: %.80q", diff)
	}
}

func TestARefusalCarriesStatusAndBody(t *testing.T) {
	c := client(t)
	const missing = "/repos/opencharly/sdk/pulls/0"
	var refused *Error
	if err := c.Get(t.Context(), missing, &struct{}{}); !errors.As(err, &refused) {
		t.Fatalf("got %v", err)
	}
	if refused.Status != http.StatusNotFound || refused.Path != missing || !strings.Contains(refused.Body, "Not Found") {
		t.Errorf("got %+v", refused)
	}
	if list, err := All[struct{}](t.Context(), c, missing+"/files"); err == nil || list != nil {
		t.Errorf("a refused list gave %v, %v", list, err)
	}
}

func TestAnAnswerOfAnotherShapeIsAnError(t *testing.T) {
	var list []string
	if err := client(t).Get(t.Context(), large, &list); err == nil {
		t.Error("a document was decoded as a list")
	}
}

func TestACancelledContextEndsTheRead(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := (&Client{}).Get(ctx, large, &struct{}{}); !errors.Is(err, context.Canceled) {
		t.Errorf("got %v", err)
	}
}

func TestAPathOutsideTheAPIIsRefused(t *testing.T) {
	if err := (&Client{}).Get(t.Context(), ".example.org/x", &struct{}{}); err == nil {
		t.Error("a path without its slash was sent")
	}
}

func TestNextPageStaysInsideTheAPI(t *testing.T) {
	for name, c := range map[string]struct {
		link, next string
		refused    bool
	}{
		"a list of one page": {},
		"the last page":      {link: `<https://api.github.com/x?page=1>; rel="prev", <https://api.github.com/x?page=1>; rel="first"`},
		"a page follows":     {link: `<https://api.github.com/x?page=1>; rel="prev", <https://api.github.com/x?page=3>; rel="next"`, next: "/x?page=3"},
		"another host":       {link: `<https://api.github.com.example.org/x>; rel="next"`, refused: true},
	} {
		next, err := nextPage(http.Header{"Link": {c.link}})
		if next != c.next || (err != nil) != c.refused {
			t.Errorf("%s: %q, %v", name, next, err)
		}
	}
}

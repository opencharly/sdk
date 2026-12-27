package githubkit

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

type fixtureTransport func(*http.Request) (*http.Response, error)

func (f fixtureTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func fixtureResponse(status int, body string, header http.Header) *http.Response {
	return &http.Response{StatusCode: status, Header: header, Body: io.NopCloser(strings.NewReader(body))}
}
func useFixture(t *testing.T, f fixtureTransport) {
	t.Helper()
	old := http.DefaultClient
	http.DefaultClient = &http.Client{Transport: f}
	t.Cleanup(func() { http.DefaultClient = old })
}

func TestConditionalPageReturnsCanonicalContinuation(t *testing.T) {
	calls := 0
	useFixture(t, func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Header.Get("Authorization") != "" || r.Header.Get("If-None-Match") != "\"old\"" {
			t.Fatal("unexpected request headers")
		}
		return fixtureResponse(200, `[{"id":11}]`, http.Header{"Etag": {"\"new\""}, "Link": {`<https://api.github.com/repositories/123/issues/42/comments?per_page=1&page=2>; rel="next"`}}), nil
	})
	p, e := ReadPage[map[string]int](context.Background(), &Client{}, "/repos/example/project/issues/42/comments?per_page=1", "\"old\"")
	if e != nil || calls != 1 || p.Response.Status != 200 || p.Response.ETag != "\"new\"" || len(p.Rows) != 1 || p.Next != "/repositories/123/issues/42/comments?page=2&per_page=1" {
		t.Fatal(p, e, calls)
	}
}
func TestConditionalNotModified(t *testing.T) {
	useFixture(t, func(r *http.Request) (*http.Response, error) {
		return fixtureResponse(304, "", http.Header{"Etag": {"\"same\""}}), nil
	})
	p, e := ReadPage[map[string]int](context.Background(), &Client{}, "/x", "\"same\"")
	if e != nil || p.Response.Status != 304 || p.Response.ETag != "\"same\"" || p.Rows != nil || p.Next != "" {
		t.Fatal(p, e)
	}
	p, e = ReadPage[map[string]int](context.Background(), &Client{}, "/x", "")
	var refused *Error
	if !errors.As(e, &refused) || refused.Status != 304 || p.Response.Status != 0 {
		t.Fatal(p, e)
	}
}
func TestPageRefusalHasRetryMetadata(t *testing.T) {
	calls := 0
	useFixture(t, func(r *http.Request) (*http.Response, error) {
		calls++
		return fixtureResponse(429, `{"message":"limited"}`, http.Header{"Retry-After": {"120"}, "X-Ratelimit-Limit": {"5000"}, "X-Ratelimit-Remaining": {"0"}, "X-Ratelimit-Reset": {"1234"}}), nil
	})
	p, e := ReadPage[map[string]int](context.Background(), &Client{}, "/x", "")
	var refused *Error
	if !errors.As(e, &refused) || calls != 1 || p.Rows != nil || refused.Response.RetryAfter != "120" || refused.Response.RateRemaining != "0" || refused.Response.RateLimit != "5000" || refused.Response.RateReset != "1234" {
		t.Fatal(p, e, calls)
	}
}
func TestAllRejectsRepeatedContinuation(t *testing.T) {
	calls := 0
	useFixture(t, func(r *http.Request) (*http.Response, error) {
		calls++
		if calls > 2 {
			t.Fatal("read repeated continuation")
		}
		return fixtureResponse(200, `[{"id":11}]`, http.Header{"Link": {`<https://api.github.com/x?per_page=100&page=2>; rel="next"`}}), nil
	})
	rows, e := All[map[string]int](context.Background(), &Client{}, "/x")
	if e == nil || rows != nil || calls != 2 {
		t.Fatal(rows, e, calls)
	}
}
func TestPageRejectsForeignContinuation(t *testing.T) {
	calls := 0
	useFixture(t, func(r *http.Request) (*http.Response, error) {
		calls++
		return fixtureResponse(200, `[{"id":11}]`, http.Header{"Link": {`<https://invalid.example/x>; rel="next"`}}), nil
	})
	p, e := ReadPage[map[string]int](context.Background(), &Client{}, "/x", "")
	if e == nil || p.Rows != nil || calls != 1 {
		t.Fatal(p, e, calls)
	}
}

func TestPageRejectsNonListAndMalformedContinuation(t *testing.T) {
	for _, tc := range []struct{ name, body, link string }{
		{"null", "null", ""},
		{"malformed JSON", "{", ""},
		{"object", "{}", ""},
		{"malformed query", "[]", `<https://api.github.com/x?since=%GG>; rel="next"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			useFixture(t, func(r *http.Request) (*http.Response, error) {
				return fixtureResponse(200, tc.body, http.Header{"Link": {tc.link}}), nil
			})
			page, err := ReadPage[struct{}](context.Background(), &Client{}, "/x", "")
			if err == nil || page.Rows != nil {
				t.Fatal(page, err)
			}
		})
	}
}
func TestReaderDoesNotFollowRedirect(t *testing.T) {
	calls := 0
	useFixture(t, func(r *http.Request) (*http.Response, error) {
		calls++
		if calls > 1 {
			t.Fatal("redirect caused another request")
		}
		return fixtureResponse(302, "", http.Header{"Location": {"https://api.github.com/other"}}), nil
	})
	_, err := ReadPage[struct{}](context.Background(), &Client{}, "/x", "")
	var refused *Error
	if !errors.As(err, &refused) || refused.Status != 302 || calls != 1 {
		t.Fatal(err, calls)
	}
}

func TestAllCompletesOrReturnsNoPartialList(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{"complete", 200, `[{"id":22}]`},
		{"refused second page", 429, `{"message":"limited"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			useFixture(t, func(r *http.Request) (*http.Response, error) {
				calls++
				switch calls {
				case 1:
					if r.URL.Path != "/x" || r.URL.Query().Get("per_page") != "100" {
						t.Fatal(r.URL)
					}
					return fixtureResponse(200, `[{"id":11}]`, http.Header{"Link": {`<https://api.github.com/x?page=2&per_page=100>; rel="next"`}}), nil
				case 2:
					if r.URL.Path != "/x" || r.URL.Query().Get("page") != "2" {
						t.Fatal(r.URL)
					}
					return fixtureResponse(tc.status, tc.body, http.Header{"Retry-After": {"120"}}), nil
				default:
					t.Fatal("unexpected extra request")
					return nil, nil
				}
			})
			rows, err := All[map[string]int](context.Background(), &Client{}, "/x")
			if calls != 2 {
				t.Fatal(calls)
			}
			if tc.status == 200 {
				if err != nil || len(rows) != 2 || rows[0]["id"] != 11 || rows[1]["id"] != 22 {
					t.Fatal(rows, err)
				}
			} else {
				var refused *Error
				if rows != nil || !errors.As(err, &refused) || refused.Status != 429 || refused.Response.RetryAfter != "120" {
					t.Fatal(rows, err)
				}
			}
		})
	}
}

func TestGetAndDiffKeepTheirResponseTypes(t *testing.T) {
	calls := 0
	useFixture(t, func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Header.Get("Authorization") != "" || r.Header.Get("If-None-Match") != "" {
			t.Fatal("unexpected request headers")
		}
		switch r.Header.Get("Accept") {
		case "application/vnd.github+json":
			return fixtureResponse(200, `{"id":11}`, nil), nil
		case "application/vnd.github.diff":
			return fixtureResponse(200, "diff", nil), nil
		default:
			t.Fatal(r.Header.Get("Accept"))
			return nil, nil
		}
	})
	var out map[string]int
	err := (&Client{}).Get(context.Background(), "/x", &out)
	if err != nil || out["id"] != 11 {
		t.Fatal(out, err)
	}
	d, err := (&Client{}).Diff(context.Background(), "/x")
	if err != nil || d != "diff" || calls != 2 {
		t.Fatal(d, err, calls)
	}
}

// Package githubkit reads GitHub's REST API: one document, a whole list, or a diff.
//
// Its caller hands it the token. It looks for none itself, since a plugin starts with an empty
// environment (D-PROTO-2). Every request is sent once, and a caller that wants an end sets it on the
// context.
package githubkit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"
)

const api = "https://api.github.com"

// maxResponseBytes bounds a single response before decoding or exposing any rows.
const maxResponseBytes = 64 << 20

// Client reads as the account Token belongs to. Without a token it reads what is public.
type Client struct{ Token string }

// Error is GitHub's answer to a request it did not fulfil.
type Error struct {
	Path     string
	Status   int
	Body     string
	Response Response
}

func (e *Error) Error() string {
	return fmt.Sprintf("github: %s: %d %s: %s", e.Path, e.Status, http.StatusText(e.Status), e.Body)
}

// Get decodes the document at path, such as "/repos/<owner>/<name>/pulls/<number>", into out.
func (c *Client) Get(ctx context.Context, path string, out any) error {
	body, _, _, err := c.fetch(ctx, path, "application/vnd.github+json", "")
	if err != nil {
		return err
	}
	return decode(path, body, out)
}

// Diff returns the unified diff of the pull request, commit or comparison at path.
func (c *Client) Diff(ctx context.Context, path string) (string, error) {
	body, _, _, err := c.fetch(ctx, path, "application/vnd.github.diff", "")
	return string(body), err
}

// Response is the HTTP information a caller needs to resume a bounded read.
// It carries only the relevant response headers, never request credentials.
type Response struct {
	Status        int
	ETag          string
	RetryAfter    string
	RateLimit     string
	RateRemaining string
	RateReset     string
}

func responseInfo(status int, h http.Header) Response {
	return Response{Status: status, ETag: h.Get("ETag"), RetryAfter: h.Get("Retry-After"), RateLimit: h.Get("X-RateLimit-Limit"), RateRemaining: h.Get("X-RateLimit-Remaining"), RateReset: h.Get("X-RateLimit-Reset")}
}

// Page is one complete list response. Status 304 means the caller's prior
// representation is unchanged; Rows and Next are empty. On 200 Next is the
// API-relative continuation; the caller checks its own scope before using it.
type Page[T any] struct {
	Response Response
	Rows     []T
	Next     string
}

// ReadPage reads exactly one page, optionally revalidating its ETag. It never
// follows a Link, waits for a retry, or returns partial decoded rows.
func ReadPage[T any](ctx context.Context, c *Client, path, etag string) (Page[T], error) {
	body, header, status, err := c.fetch(ctx, path, "application/vnd.github+json", etag)
	if err != nil {
		return Page[T]{}, err
	}
	if status == http.StatusNotModified {
		return Page[T]{Response: responseInfo(status, header)}, nil
	}
	var rows []T
	if err := decode(path, body, &rows); err != nil {
		return Page[T]{}, err
	}
	if rows == nil {
		return Page[T]{}, fmt.Errorf("github: %s: expected list, got null", path)
	}
	next, err := nextPage(header)
	if err != nil {
		return Page[T]{}, fmt.Errorf("github: %s: %w", path, err)
	}
	return Page[T]{Response: responseInfo(status, header), Rows: rows, Next: next}, nil
}

// All returns every element of the list at path, from all its pages. A page that cannot be read ends it
// with that error and no list, so a caller never takes a part for the whole.
func All[T any](ctx context.Context, c *Client, path string) ([]T, error) {
	next, err := firstPage(path)
	if err != nil {
		return nil, err
	}
	var all []T
	seen := map[string]bool{}
	for next != "" {
		if seen[next] {
			return nil, fmt.Errorf("github: %s: repeated page", path)
		}
		seen[next] = true
		page, err := ReadPage[T](ctx, c, next, "")
		if err != nil {
			return nil, err
		}
		all = append(all, page.Rows...)
		next = page.Next
	}
	return all, nil
}

func (c *Client) fetch(ctx context.Context, path, accept, etag string) (_ []byte, _ http.Header, _ int, err error) {
	if _, _, err := parseAPIPath(path); err != nil {
		return nil, nil, 0, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, api+path, nil)
	if err != nil {
		return nil, nil, 0, err
	}
	request.Header.Set("Accept", accept)
	request.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	if etag != "" {
		request.Header.Set("If-None-Match", etag)
	}
	if c.Token != "" {
		request.Header.Set("Authorization", "Bearer "+c.Token)
	}
	client := *http.DefaultClient
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	response, err := client.Do(request)
	if err != nil {
		return nil, nil, 0, err
	}
	defer func() { err = errors.Join(err, response.Body.Close()) }()
	if response.StatusCode == http.StatusNotModified && etag != "" {
		return nil, response.Header, response.StatusCode, nil
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes))
	if err != nil {
		return nil, nil, 0, fmt.Errorf("github: %s: %w", path, err)
	}
	if len(body) >= maxResponseBytes {
		reason := fmt.Sprintf("response reaches %d byte limit", maxResponseBytes)
		if response.StatusCode != http.StatusOK {
			return nil, nil, 0, &Error{Path: path, Status: response.StatusCode, Body: reason, Response: responseInfo(response.StatusCode, response.Header)}
		}
		return nil, nil, 0, fmt.Errorf("github: %s: %s", path, reason)
	}
	if response.StatusCode != http.StatusOK {
		return nil, nil, 0, &Error{Path: path, Status: response.StatusCode, Body: strings.TrimSpace(string(body)), Response: responseInfo(response.StatusCode, response.Header)}
	}
	return body, response.Header, response.StatusCode, nil
}

func decode(path string, body []byte, out any) error {
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("github: %s: %w", path, err)
	}
	return nil
}

// parseAPIPath refuses malformed filters before they can be dropped by URL.Query
// or sent to GitHub. All entry points and continuations use this one boundary.
func parseAPIPath(path string) (*url.URL, url.Values, error) {
	u, err := url.Parse(path)
	if err != nil {
		return nil, nil, fmt.Errorf("github: %w", err)
	}
	if !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") || u.IsAbs() || u.Host != "" || strings.Contains(path, "#") {
		return nil, nil, fmt.Errorf("github: invalid API-relative path %q", path)
	}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return nil, nil, fmt.Errorf("github: invalid API query: %w", err)
	}
	return u, q, nil
}

// firstPage asks for the largest page GitHub serves, unless path names a size itself.
func firstPage(path string) (string, error) {
	u, q, err := parseAPIPath(path)
	if err != nil {
		return "", err
	}
	if !q.Has("per_page") {
		q.Set("per_page", "100")
	}
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// nextPage returns the sole next relation from all Link fields. The GitHub
// pagination format percent-encodes commas in URLs. A malformed or ambiguous
// link is a failed page, never a terminal page.
func nextPage(header http.Header) (string, error) {
	var next string
	for _, field := range header.Values("Link") {
		if strings.TrimSpace(field) == "" {
			continue
		}
		for link := range strings.SplitSeq(field, ",") {
			segment := strings.TrimSpace(link)
			end := strings.IndexByte(segment, '>')
			if !strings.HasPrefix(segment, "<") || end < 2 {
				return "", fmt.Errorf("github: malformed Link header")
			}
			_, params, err := mime.ParseMediaType("link" + segment[end+1:])
			if err != nil || len(strings.Fields(params["rel"])) == 0 || params["anchor"] != "" {
				return "", fmt.Errorf("github: malformed Link relation")
			}
			for _, rel := range strings.Fields(params["rel"]) {
				if !strings.EqualFold(rel, "next") {
					continue
				}
				if next != "" {
					return "", fmt.Errorf("github: multiple next Link relations")
				}
				address := segment[1:end]
				path, inside := strings.CutPrefix(address, api+"/")
				if !inside {
					return "", fmt.Errorf("the next page is outside %s: %s", api, address)
				}
				u, q, err := parseAPIPath("/" + path)
				if err != nil {
					return "", fmt.Errorf("invalid next page: %w", err)
				}
				u.RawQuery = q.Encode()
				next = u.String()
			}
		}
	}
	return next, nil
}

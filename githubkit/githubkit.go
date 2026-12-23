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
	"net/http"
	"net/url"
	"strings"
)

const api = "https://api.github.com"

// Client reads as the account Token belongs to. Without a token it reads what is public.
type Client struct{ Token string }

// Error is GitHub's answer to a request it did not fulfil.
type Error struct {
	Path   string
	Status int
	Body   string
}

func (e *Error) Error() string {
	return fmt.Sprintf("github: %s: %d %s: %s", e.Path, e.Status, http.StatusText(e.Status), e.Body)
}

// Get decodes the document at path, such as "/repos/<owner>/<name>/pulls/<number>", into out.
func (c *Client) Get(ctx context.Context, path string, out any) error {
	body, _, err := c.fetch(ctx, path, "application/vnd.github+json")
	if err != nil {
		return err
	}
	return decode(path, body, out)
}

// Diff returns the unified diff of the pull request, commit or comparison at path.
func (c *Client) Diff(ctx context.Context, path string) (string, error) {
	body, _, err := c.fetch(ctx, path, "application/vnd.github.diff")
	return string(body), err
}

// All returns every element of the list at path, from all its pages. A page that cannot be read ends it
// with that error and no list, so a caller never takes a part for the whole.
func All[T any](ctx context.Context, c *Client, path string) ([]T, error) {
	next, err := firstPage(path)
	if err != nil {
		return nil, err
	}
	var all []T
	for next != "" {
		body, header, err := c.fetch(ctx, next, "application/vnd.github+json")
		if err != nil {
			return nil, err
		}
		var page []T
		if err := decode(next, body, &page); err != nil {
			return nil, err
		}
		all = append(all, page...)
		if next, err = nextPage(header); err != nil {
			return nil, fmt.Errorf("github: %s: %w", path, err)
		}
	}
	return all, nil
}

func (c *Client) fetch(ctx context.Context, path, accept string) (_ []byte, _ http.Header, err error) {
	if !strings.HasPrefix(path, "/") {
		return nil, nil, fmt.Errorf("github: %q does not begin with a slash", path)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, api+path, nil)
	if err != nil {
		return nil, nil, err
	}
	request.Header.Set("Accept", accept)
	request.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	if c.Token != "" {
		request.Header.Set("Authorization", "Bearer "+c.Token)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return nil, nil, err
	}
	defer func() { err = errors.Join(err, response.Body.Close()) }()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		return nil, nil, fmt.Errorf("github: %s: %w", path, err)
	}
	if response.StatusCode != http.StatusOK {
		return nil, nil, &Error{Path: path, Status: response.StatusCode, Body: strings.TrimSpace(string(body))}
	}
	return body, response.Header, nil
}

func decode(path string, body []byte, out any) error {
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("github: %s: %w", path, err)
	}
	return nil
}

// firstPage asks for the largest page GitHub serves, unless path names a size itself.
func firstPage(path string) (string, error) {
	u, err := url.Parse(path)
	if err != nil {
		return "", fmt.Errorf("github: %w", err)
	}
	q := u.Query()
	if !q.Has("per_page") {
		q.Set("per_page", "100")
	}
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// nextPage returns the path of the page the Link header names as the next one, or "" on the last. An
// address outside the API is refused, because the token would go there.
func nextPage(header http.Header) (string, error) {
	for link := range strings.SplitSeq(header.Get("Link"), ",") {
		address, parameters, _ := strings.Cut(strings.TrimSpace(link), ";")
		if !strings.Contains(parameters, `rel="next"`) {
			continue
		}
		address = strings.TrimSuffix(strings.TrimPrefix(address, "<"), ">")
		path, inside := strings.CutPrefix(address, api+"/")
		if !inside {
			return "", fmt.Errorf("the next page is outside %s: %s", api, address)
		}
		return "/" + path, nil
	}
	return "", nil
}

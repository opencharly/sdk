package githubkit

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

type spacesReader struct {
	remaining int
	read      int
}

func (r *spacesReader) Read(p []byte) (int, error) {
	if r.remaining == 0 {
		return 0, io.EOF
	}
	n := min(len(p), r.remaining)
	for i := range p[:n] {
		p[i] = ' '
	}
	r.remaining -= n
	r.read += n
	return n, nil
}
func TestReadPageRefusesOversizeResponse(t *testing.T) {
	for _, size := range []int{1024, 65 << 20} {
		t.Run(map[bool]string{true: "oversize", false: "small"}[size > 1024], func(t *testing.T) {
			padding := &spacesReader{remaining: size}
			useFixture(t, func(r *http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: 200, Body: io.NopCloser(io.MultiReader(strings.NewReader("[{}]"), padding)), Header: http.Header{}}, nil
			})
			p, e := ReadPage[struct{}](context.Background(), &Client{}, "/x", "")
			if size > 1024 {
				if e == nil || p.Rows != nil || padding.read > 64<<20 {
					t.Fatalf("oversize bytes=%d returned=%d err=%v", padding.read, len(p.Rows), e)
				}
			} else if e != nil || len(p.Rows) != 1 {
				t.Fatal(p, e)
			}
		})
	}
}
func TestOversizeRefusalRetainsRateMetadata(t *testing.T) {
	padding := &spacesReader{remaining: 65 << 20}
	useFixture(t, func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 429, Body: io.NopCloser(padding), Header: http.Header{"Retry-After": {"120"}}}, nil
	})
	p, e := ReadPage[struct{}](context.Background(), &Client{}, "/x", "")
	var refused *Error
	if !errors.As(e, &refused) || refused.Status != 429 || refused.Response.RetryAfter != "120" || p.Rows != nil || padding.read > 64<<20 {
		t.Fatalf("bytes=%d result=%v error=%v", padding.read, p, e)
	}
}

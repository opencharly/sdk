package githubkit

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

func TestPageRejectsAmbiguousLinkAndReadsAllFields(t *testing.T) {
	const next = `<https://api.github.com/x?page=2>; rel="next"`
	const last = `<https://api.github.com/x?page=4>; rel="last"`
	for _, tc := range []struct {
		name   string
		fields []string
		want   string
		refuse bool
	}{
		{"split valid", []string{last, next}, "/x?page=2", false},
		{"one valid", []string{last + ", " + next}, "/x?page=2", false},
		{"last only", []string{last}, "", false},
		{"empty field", []string{""}, "", false},
		{"whitespace field", []string{" 	 "}, "", false},
		{"empty before next", []string{"", next}, "/x?page=2", false},
		{"whitespace after next", []string{next, " 	 "}, "/x?page=2", false},
		{"case-insensitive relation", []string{`<https://api.github.com/x?page=2>; rel="NEXT"`}, "/x?page=2", false},
		{"duplicate fields", []string{next, next}, "", true},
		{"duplicate same field", []string{next + ", " + next}, "", true},
		{"no relation", []string{`<https://api.github.com/x?page=2>; unrelated="next"`}, "", true},
		{"repeated next relation", []string{`<https://api.github.com/x?page=2>; rel="next next"`}, "", true},
		{"anchor", []string{`<https://api.github.com/x?page=2>; rel="next"; anchor="/other"`}, "", true},
		{"valid relation list", []string{`<https://api.github.com/x?page=2>; rel="next last"`}, "/x?page=2", false},
		{"valid unquoted relation", []string{`<https://api.github.com/x?page=2>; rel=next`}, "/x?page=2", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			useFixture(t, func(r *http.Request) (*http.Response, error) {
				calls++
				return fixtureResponse(200, `[{"id":11}]`, http.Header{"Link": tc.fields}), nil
			})
			p, e := ReadPage[map[string]int](context.Background(), &Client{}, "/x", "")
			if (e != nil) != tc.refuse || p.Next != tc.want || calls != 1 || (tc.refuse && p.Rows != nil) || (!tc.refuse && len(p.Rows) != 1) {
				t.Fatalf("page=%+v calls=%d err=%v", p, calls, e)
			}
		})
	}
}

func TestPageRefusesMalformedLinkWrappers(t *testing.T) {
	for _, tc := range []struct{ name, field string }{
		{"missing leading bracket", `xhttps://api.github.com/x?page=2>; rel="next"`},
		{"missing closing bracket", `<https://api.github.com/x?page=2; rel="next"`},
		{"empty address", `<>; rel="next"`},
		{"bare URL", `https://api.github.com/x?page=2; rel="next"`},
		{"trailing empty segment", `<https://api.github.com/x?page=2>; rel="next", `},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			useFixture(t, func(r *http.Request) (*http.Response, error) {
				calls++
				return fixtureResponse(200, `[{}]`, http.Header{"Link": {tc.field}}), nil
			})
			p, err := ReadPage[struct{}](context.Background(), &Client{}, "/x", "")
			if err == nil || !strings.Contains(err.Error(), "malformed Link header") || p.Rows != nil || p.Next != "" || calls != 1 {
				t.Fatalf("page=%+v calls=%d err=%v", p, calls, err)
			}
		})
	}
}

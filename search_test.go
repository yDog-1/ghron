package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/go-github/v84/github"
)

func testSearcher(t *testing.T, handler http.HandlerFunc) *searcher {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	client := github.NewClient(server.Client())
	client.BaseURL, _ = url.Parse(server.URL + "/")
	return &searcher{client: client}
}

func TestSearchPaginationAndWarnings(t *testing.T) {
	calls := 0
	s := testSearcher(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Path != "/search/issues" || r.URL.Query().Get("q") != `  repo:a/b "x&y+z"  ` || r.URL.Query().Get("per_page") != "100" {
			t.Errorf("unexpected request: %s", r.URL.String())
		}
		if calls == 1 {
			w.Header().Set("Link", "<http://example.test/search/issues?page=4>; rel=\"next\"")
		} else if r.URL.Query().Get("page") != "4" {
			t.Errorf("expected page from Link, got %s", r.URL.String())
		}
		fmt.Fprintf(w, `{"total_count":1001,"incomplete_results":true,"items":[{"number":%d}]}`, calls)
	})
	var warnings []string
	issues, err := s.issues(context.Background(), `  repo:a/b "x&y+z"  `, func(w string) { warnings = append(warnings, w) })
	if err != nil || len(issues) != 2 || calls != 2 || len(warnings) != 2 {
		t.Fatalf("issues=%d calls=%d warnings=%v err=%v", len(issues), calls, warnings, err)
	}
}

func TestSearchPartialErrorAndNextJob(t *testing.T) {
	calls := 0
	s := testSearcher(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		switch calls {
		case 1:
			w.Header().Set("Link", "<http://example.test/?page=2>; rel=\"next\"")
			fmt.Fprint(w, `{"items":[{"number":7}]}`)
		case 2:
			http.Error(w, "failed", http.StatusInternalServerError)
		default:
			fmt.Fprint(w, `{"items":[{"number":8}]}`)
		}
	})
	got, err := s.issues(context.Background(), "first", nil)
	if err == nil || len(got) != 1 || got[0].GetNumber() != 7 {
		t.Fatalf("partial=%v err=%v", got, err)
	}
	got, err = s.issues(context.Background(), "second", nil)
	if err != nil || len(got) != 1 || got[0].GetNumber() != 8 {
		t.Fatalf("next=%v err=%v", got, err)
	}
}

func TestSearchCooldownCancellation(t *testing.T) {
	for _, tc := range []struct {
		name    string
		status  int
		headers map[string]string
		body    string
	}{
		{"remaining", 200, map[string]string{"X-RateLimit-Remaining": "0", "X-RateLimit-Reset": fmt.Sprint(time.Now().Add(time.Hour).Unix())}, `{"items":[]}`},
		{"primary", 403, map[string]string{"X-RateLimit-Remaining": "0", "X-RateLimit-Reset": fmt.Sprint(time.Now().Add(time.Hour).Unix())}, `{"message":"API rate limit exceeded"}`},
		{"secondary", 403, map[string]string{"Retry-After": "120"}, `{"message":"You have exceeded a secondary rate limit"}`},
		{"secondary fallback", 403, nil, `{"message":"You have exceeded a secondary rate limit"}`},
		{"429 with Retry-After", 429, map[string]string{"Retry-After": "120"}, `{"message":"Too many requests"}`},
		{"403 with longer Retry-After", 403, map[string]string{"X-RateLimit-Remaining": "0", "X-RateLimit-Reset": fmt.Sprint(time.Now().Add(-time.Second).Unix()), "Retry-After": "120"}, `{"message":"API rate limit exceeded"}`},
		{"429 without headers", 429, nil, `{"message":"Too many requests"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			s := testSearcher(t, func(w http.ResponseWriter, r *http.Request) {
				calls++
				for k, v := range tc.headers {
					w.Header().Set(k, v)
				}
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			})
			_, _ = s.issues(context.Background(), "first", nil)
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
			defer cancel()
			_, err := s.issues(ctx, "next", nil)
			if err == nil || !strings.Contains(err.Error(), "context deadline exceeded") || calls != 1 {
				t.Fatalf("calls=%d err=%v", calls, err)
			}
		})
	}
}

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

const cliGraphQLQuery = `query($cursor: String, $after: String, $owner: String!, $options: Input) { repository { pullRequests(first: 2, after: $cursor) { nodes { number } pageInfo { hasNextPage endCursor } } } }`

func writeGraphQLCLIConfig(t *testing.T, command []string, extra string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "relative.graphql"), []byte(cliGraphQLQuery), 0600); err != nil {
		t.Fatal(err)
	}
	args, err := json.Marshal(command)
	if err != nil {
		t.Fatal(err)
	}
	config := fmt.Sprintf("interval = \"1h\"\n[[jobs]]\ncommand = %s\n[jobs.graphql]\nquery_file = 'relative.graphql'\nconnection = 'repository.pullRequests'\n%s\n", args, extra)
	path := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(path, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

// The subprocess records what a real hook receives, including its complete stdin.
func TestGraphQLHookProcess(t *testing.T) {
	if os.Getenv("GHRON_GRAPHQL_HOOK") == "" {
		return
	}
	if os.Getenv("GH_TOKEN") != "" {
		fmt.Fprintln(os.Stderr, "token leaked")
		os.Exit(3)
	}
	if _, err := os.Stat(os.Getenv("GHRON_GRAPHQL_READY")); err != nil {
		fmt.Fprintln(os.Stderr, "hook ran before paging completed")
		os.Exit(4)
	}
	data, err := io.ReadAll(os.Stdin)
	if err != nil {
		os.Exit(5)
	}
	args := os.Args
	for i, arg := range args {
		if arg == "--" {
			args = args[i+1:]
			break
		}
	}
	_ = json.NewEncoder(os.Stdout).Encode(struct {
		Args  []string `json:"args"`
		Stdin string   `json:"stdin"`
	}{args, string(data)})
	os.Exit(0)
}

func graphQLHook(t *testing.T) []string {
	t.Helper()
	return []string{mustExecutable(t), "-test.run=^TestGraphQLHookProcess$", "--", "{{.Number}}", "$HOME", ""}
}

func TestGraphQLCLIPageDelivery(t *testing.T) {
	t.Setenv("GH_TOKEN", "test-token")
	t.Setenv("GHRON_GRAPHQL_HOOK", "1")
	ready := filepath.Join(t.TempDir(), "ready")
	t.Setenv("GHRON_GRAPHQL_READY", ready)
	nodes := []string{
		`{"number":1,"headRefOid":"old","reviewThreads":{"pageInfo":{"hasNextPage":true,"endCursor":"nested"},"nodes":[]}}`,
		`{"number":2,"headRefOid":"new","commits":{"nodes":[{"commit":{"statusCheckRollup":{"state":"FAILURE"}}}]}}`,
	}
	requests := 0
	client := localGitHub(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/graphql" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			http.Error(w, "unexpected", 404)
			return
		}
		var req struct {
			Query     string         `json:"query"`
			Variables map[string]any `json:"variables"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		if got := r.Header.Get("Authorization"); got != "Bearer test-token" {
			t.Errorf("authorization = %q", got)
		}
		if req.Query != cliGraphQLQuery {
			t.Errorf("query = %q", req.Query)
		}
		cursor := any(nil)
		if requests == 1 {
			cursor = "next"
		}
		want := map[string]any{"cursor": cursor, "owner": "example", "options": map[string]any{"enabled": true, "count": float64(3), "labels": []any{"a", "b"}}}
		if !reflect.DeepEqual(req.Variables, want) {
			t.Errorf("variables = %#v, want %#v", req.Variables, want)
		}
		if requests >= len(nodes) {
			t.Error("too many requests")
			http.Error(w, "too many", 500)
			return
		}
		more, end := "true", `"next"`
		if requests == 1 {
			more, end = "false", "null"
			if err := os.WriteFile(ready, nil, 0600); err != nil {
				t.Error(err)
			}
		}
		fmt.Fprintf(w, `{"data":{"repository":{"pullRequests":{"nodes":[%s],"pageInfo":{"hasNextPage":%s,"endCursor":%s}}}}}`, nodes[requests], more, end)
		requests++
	})
	path := writeGraphQLCLIConfig(t, graphQLHook(t), "[jobs.graphql.variables]\nowner = 'example'\noptions = { enabled = true, count = 3, labels = ['a', 'b'] }")
	var out, errOut bytes.Buffer
	code := run(t.Context(), []string{"-c", path, "--once"}, &out, &errOut, client)
	if code != 0 || errOut.Len() != 0 || requests != 2 {
		t.Fatalf("exit %d, requests %d, stdout %q, stderr %q", code, requests, out.String(), errOut.String())
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != len(nodes) {
		t.Fatalf("got %d hooks: %q", len(lines), out.String())
	}
	for i, line := range lines {
		var invocation struct {
			Args  []string `json:"args"`
			Stdin string   `json:"stdin"`
		}
		if err := json.Unmarshal([]byte(line), &invocation); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(invocation.Args, []string{"{{.Number}}", "$HOME", ""}) {
			t.Errorf("args = %#v", invocation.Args)
		}
		var got, want any
		decoder := json.NewDecoder(strings.NewReader(invocation.Stdin))
		if err := decoder.Decode(&got); err != nil {
			t.Fatalf("stdin %q: %v", invocation.Stdin, err)
		}
		var extra any
		if err := decoder.Decode(&extra); err != io.EOF {
			t.Errorf("stdin contains more than one JSON value: %q", invocation.Stdin)
		}
		if err := json.Unmarshal([]byte(nodes[i]), &want); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("node = %#v, want %#v", got, want)
		}
	}
}

func TestGraphQLCLIPageFailuresAreAtomic(t *testing.T) {
	for _, tc := range []struct {
		name, second string
		status       int
	}{
		{"http", `error`, 500},
		{"graphql with partial data", `{"errors":[{"message":"failed"}],"data":{"repository":{"pullRequests":{"nodes":[{"number":2}],"pageInfo":{"hasNextPage":false,"endCursor":null}}}}}`, 200},
		{"malformed response suffix", `{"data":{"repository":{"pullRequests":{"nodes":[{"number":2}],"pageInfo":{"hasNextPage":false,"endCursor":null}}}}} broken`, 200},
		{"missing connection", `{"data":{"repository":{}}}`, 200},
		{"missing cursor", `{"data":{"repository":{"pullRequests":{"nodes":[],"pageInfo":{"hasNextPage":true,"endCursor":null}}}}}`, 200},
		{"repeating cursor", `{"data":{"repository":{"pullRequests":{"nodes":[],"pageInfo":{"hasNextPage":true,"endCursor":"next"}}}}}`, 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("GH_TOKEN", "test-token")
			calls := 0
			client := localGitHub(t, func(w http.ResponseWriter, r *http.Request) {
				calls++
				if calls == 1 {
					fmt.Fprint(w, `{"data":{"repository":{"pullRequests":{"nodes":[{"number":1}],"pageInfo":{"hasNextPage":true,"endCursor":"next"}}}}}`)
					return
				}
				if calls > 2 {
					t.Error("unexpected extra page")
					http.Error(w, "extra page", 500)
					return
				}
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.second)
			})
			path := writeGraphQLCLIConfig(t, []string{"must-not-launch"}, "")
			var out, errOut bytes.Buffer
			code := run(t.Context(), []string{"-c", path, "--once"}, &out, &errOut, client)
			if code == 0 || out.Len() != 0 || errOut.Len() == 0 || strings.Contains(errOut.String(), "must-not-launch") || calls != 2 {
				t.Fatalf("exit %d, calls %d, stdout %q, stderr %q", code, calls, out.String(), errOut.String())
			}
		})
	}
}

// The pinned issue-dev workflow computes its own decisions from the full PR
// snapshot; ghron must deliver every poll, including changes unrelated to HEAD.
func TestGraphQLCLIIssueDevSnapshots(t *testing.T) {
	t.Setenv("GH_TOKEN", "test-token")
	t.Setenv("GHRON_GRAPHQL_HOOK", "1")
	ready := filepath.Join(t.TempDir(), "ready")
	if err := os.WriteFile(ready, nil, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GHRON_GRAPHQL_READY", ready)
	snapshots := []string{
		`{"number":73,"headRefOid":"aaaa","reviewDecision":"REVIEW_REQUIRED","commits":{"nodes":[{"commit":{"oid":"aaaa","statusCheckRollup":{"state":"SUCCESS","contexts":{"pageInfo":{"hasNextPage":false},"nodes":[]}}}}]},"reviewThreads":{"pageInfo":{"hasNextPage":false},"nodes":[]}}`,
		`{"number":73,"headRefOid":"aaaa","reviewDecision":"REVIEW_REQUIRED","commits":{"nodes":[{"commit":{"oid":"aaaa","statusCheckRollup":{"state":"SUCCESS","contexts":{"pageInfo":{"hasNextPage":false},"nodes":[]}}}}]},"reviewThreads":{"pageInfo":{"hasNextPage":false},"nodes":[]}}`,
		`{"number":73,"headRefOid":"bbbb","reviewDecision":"REVIEW_REQUIRED","commits":{"nodes":[{"commit":{"oid":"bbbb","statusCheckRollup":{"state":"SUCCESS","contexts":{"pageInfo":{"hasNextPage":false},"nodes":[]}}}}]},"reviewThreads":{"pageInfo":{"hasNextPage":false},"nodes":[]}}`,
		`{"number":73,"headRefOid":"bbbb","reviewDecision":"REVIEW_REQUIRED","commits":{"nodes":[{"commit":{"oid":"bbbb","statusCheckRollup":{"state":"FAILURE","contexts":{"pageInfo":{"hasNextPage":false},"nodes":[{"__typename":"CheckRun","status":"COMPLETED","conclusion":"FAILURE"}]}}}}]},"reviewThreads":{"pageInfo":{"hasNextPage":false},"nodes":[]}}`,
		`{"number":73,"headRefOid":"bbbb","reviewDecision":"REVIEW_REQUIRED","commits":{"nodes":[{"commit":{"oid":"bbbb","statusCheckRollup":{"state":"FAILURE","contexts":{"pageInfo":{"hasNextPage":false},"nodes":[{"__typename":"CheckRun","status":"COMPLETED","conclusion":"FAILURE"}]}}}}]},"reviewThreads":{"pageInfo":{"hasNextPage":false},"nodes":[{"id":"thread","isResolved":false,"comments":{"pageInfo":{"hasNextPage":false},"nodes":[{"id":"reply","body":"please fix","createdAt":"2026-01-01T00:00:00Z","lastEditedAt":null,"isMinimized":false,"state":"SUBMITTED","author":{"__typename":"User","login":"yDog-1"},"replyTo":{"id":"previous"}}]}}]}}`,
	}
	calls := 0
	client := localGitHub(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/graphql" {
			t.Errorf("unexpected REST or other request: %s %s", r.Method, r.URL.Path)
			http.Error(w, "unexpected request", 404)
			return
		}
		if calls >= len(snapshots) {
			t.Error("unexpected request")
			http.Error(w, "extra request", 500)
			return
		}
		fmt.Fprintf(w, `{"data":{"repository":{"pullRequests":{"nodes":[%s],"pageInfo":{"hasNextPage":false,"endCursor":null}}}}}`, snapshots[calls])
		calls++
	})
	query, err := os.ReadFile("examples/open-prs.graphql")
	if err != nil {
		t.Fatal(err)
	}
	path := writeGraphQLCLIConfig(t, graphQLHook(t), "[jobs.graphql.variables]\nowner = 'yDog-1'\nname = 'nix-config'\nbase = 'main'")
	if err := os.WriteFile(filepath.Join(filepath.Dir(path), "relative.graphql"), query, 0600); err != nil {
		t.Fatal(err)
	}
	for i, snapshot := range snapshots {
		var out, errOut bytes.Buffer
		code := run(t.Context(), []string{"-c", path, "--once"}, &out, &errOut, client)
		var invocation struct {
			Stdin string `json:"stdin"`
		}
		if code != 0 || errOut.Len() != 0 || json.Unmarshal(out.Bytes(), &invocation) != nil {
			t.Fatalf("poll %d: exit %d, stdout %q, stderr %q", i, code, out.String(), errOut.String())
		}
		var got, want any
		if err := json.Unmarshal([]byte(invocation.Stdin), &got); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal([]byte(snapshot), &want); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("poll %d: snapshot = %#v, want %#v", i, got, want)
		}
	}
	if calls != len(snapshots) {
		t.Fatalf("calls = %d", calls)
	}
}

func TestGraphQLRateLimitsAndSearch(t *testing.T) {
	for _, tc := range []struct {
		name       string
		secondary  bool
		wantSearch bool
	}{
		{name: "primary is separate", wantSearch: true},
		{name: "secondary is shared", secondary: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("GH_TOKEN", "test-token")
			searched := make(chan struct{}, 1)
			client := localGitHub(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/graphql":
					if tc.secondary {
						w.Header().Set("Retry-After", "120")
						fmt.Fprint(w, `{"errors":[{"message":"You have exceeded a secondary rate limit."}]}`)
						return
					}
					w.Header().Set("X-RateLimit-Remaining", "0")
					w.Header().Set("X-RateLimit-Reset", fmt.Sprint(time.Now().Add(time.Hour).Unix()))
					fmt.Fprint(w, `{"data":{"repository":{"pullRequests":{"nodes":[],"pageInfo":{"hasNextPage":false,"endCursor":null}}}}}`)
				case "/search/issues":
					searched <- struct{}{}
					fmt.Fprint(w, `{"items":[]}`)
				default:
					t.Errorf("unexpected request %s", r.URL.Path)
					http.NotFound(w, r)
				}
			})
			path := writeGraphQLCLIConfig(t, []string{"unused"}, "\n"+tomlJob("search", []string{"unused"}))
			ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
			defer cancel()
			var out, errOut bytes.Buffer
			code := run(ctx, []string{"-c", path, "--once"}, &out, &errOut, client)
			wantCode := 0
			if tc.secondary {
				wantCode = 1
				if !strings.Contains(errOut.String(), "secondary rate limit") {
					t.Errorf("stderr = %q", errOut.String())
				}
			}
			if code != wantCode || (len(searched) > 0) != tc.wantSearch || out.Len() != 0 {
				t.Fatalf("exit %d, search requests %d, stdout %q, stderr %q", code, len(searched), out.String(), errOut.String())
			}
		})
	}
}

func TestGraphQLCLIDryRun(t *testing.T) {
	t.Setenv("GH_TOKEN", "test-token")
	client := localGitHub(t, func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Variables map[string]any `json:"variables"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
		}
		if value, ok := req.Variables["after"]; !ok || value != nil {
			t.Errorf("custom cursor variable = %#v", req.Variables)
		}
		fmt.Fprint(w, `{"data":{"repository":{"pullRequests":{"nodes":[{"number":1}],"pageInfo":{"hasNextPage":false,"endCursor":null}}}}}`)
	})
	path := writeGraphQLCLIConfig(t, []string{"missing-executable", "{{.Number}}", "$HOME", ""}, "cursor_variable = 'after' ")
	var out, errOut bytes.Buffer
	code := run(t.Context(), []string{"-c", path, "--once", "--dry-run"}, &out, &errOut, client)
	if code != 0 || out.String() != `["missing-executable" "{{.Number}}" "$HOME" ""]`+"\n" || errOut.Len() != 0 {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, out.String(), errOut.String())
	}
}

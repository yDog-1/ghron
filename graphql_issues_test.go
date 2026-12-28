package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/vektah/gqlparser/v2/ast"
	"github.com/vektah/gqlparser/v2/parser"
)

func TestOpenIssuesExample(t *testing.T) {
	config, err := os.ReadFile("examples/open-issues.toml")
	if err != nil {
		t.Fatal(err)
	}
	query, err := os.ReadFile("examples/open-issues.graphql")
	if err != nil {
		t.Fatal(err)
	}

	// Use distinct repositories with overlapping issue numbers so the hook
	// cannot mistake the repository of a prerequisite for the candidate's.
	issue := func(repo string, number int, state, reason string, extra ...string) string {
		fields := fmt.Sprintf(`"id":"%s-%d","number":%d,"repository":{"id":%q,"nameWithOwner":"example/%s"},"url":"https://github.com/example/%s/issues/%d","state":%q,"stateReason":%s`, repo, number, number, repo, repo, repo, number, state, reason)
		return "{" + strings.Join(append([]string{fields}, extra...), ",") + "}"
	}
	connection := func(count int, more bool, nodes ...string) string {
		cursor := "null"
		if len(nodes) > 0 {
			cursor = `"nested"`
		}
		return fmt.Sprintf(`{"totalCount":%d,"nodes":[%s],"pageInfo":{"hasNextPage":%t,"endCursor":%s}}`, count, strings.Join(nodes, ","), more, cursor)
	}
	empty := connection(0, false)
	open := issue("external", 1, "OPEN", "null")
	completed := issue("external", 2, "CLOSED", `"COMPLETED"`)
	notPlanned := issue("external", 3, "CLOSED", `"NOT_PLANNED"`)
	dependent := issue("external", 4, "OPEN", "null")
	child := issue("ghron", 2, "OPEN", "null", `"blockedBy":`+connection(2, false, completed, notPlanned), `"blocking":`+empty)
	root := issue("ghron", 1, "OPEN", "null", `"parent":null`, `"subIssues":`+connection(1, false, child), `"blockedBy":`+connection(1, false, open), `"blocking":`+connection(1, false, dependent))
	pages := [][]string{
		{root},
		{
			issue("ghron", 2, "OPEN", "null", `"parent":`+issue("ghron", 1, "OPEN", "null"), `"subIssues":`+empty, `"blockedBy":`+connection(2, false, completed, notPlanned), `"blocking":`+empty),
			issue("ghron", 3, "OPEN", "null", `"parent":null`, `"subIssues":`+empty, `"blockedBy":`+empty, `"blocking":`+empty),
			issue("ghron", 4, "OPEN", "null", `"parent":null`, `"subIssues":`+empty, `"blocking":`+empty), // missing blockedBy
			issue("ghron", 5, "OPEN", "null", `"parent":null`, `"subIssues":`+empty, `"blockedBy":null`, `"blocking":`+empty),
			issue("ghron", 6, "OPEN", "null", `"parent":null`, `"subIssues":`+empty, `"blockedBy":`+connection(2, true, completed), `"blocking":`+empty),
			issue("ghron", 7, "OPEN", "null", `"parent":null`, `"subIssues":`+empty, `"blockedBy":`+connection(1, false), `"blocking":`+empty), // count mismatch
		},
	}

	for _, name := range []string{"deliver snapshots", "fail on second root page"} {
		t.Run(name, func(t *testing.T) {
			fail := name == "fail on second root page"
			t.Setenv("GH_TOKEN", "test-token")
			t.Setenv("GHRON_GRAPHQL_HOOK", "1")
			dir := t.TempDir()
			ready := filepath.Join(dir, "ready")
			t.Setenv("GHRON_GRAPHQL_READY", ready)
			hook, err := json.Marshal(graphQLHook(t))
			if err != nil {
				t.Fatal(err)
			}
			// Replace only the executable command. Use the shipped paths,
			// pagination settings and variables rather than duplicating them.
			configured := strings.Replace(string(config), `command = ["cat"]`, "command = "+string(hook), 1)
			if configured == string(config) {
				t.Fatal("example command not replaced")
			}
			path := filepath.Join(dir, "open-issues.toml")
			if err := os.WriteFile(path, []byte(configured), 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "open-issues.graphql"), query, 0600); err != nil {
				t.Fatal(err)
			}
			requests := 0
			client := localGitHub(t, func(w http.ResponseWriter, r *http.Request) {
				page := requests
				requests++
				if r.Method != http.MethodPost || r.URL.Path != "/graphql" || page >= len(pages) {
					t.Errorf("unexpected request %d: %s %s", page+1, r.Method, r.URL.Path)
					http.Error(w, "unexpected request", 400)
					return
				}
				var req struct {
					Query     string
					Variables map[string]any
				}
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					t.Error(err)
					return
				}
				cursors := []any{nil, "next"}
				want := map[string]any{"owner": "yDog-1", "name": "ghron", "cursor": cursors[page]}
				if req.Query != string(query) || !reflect.DeepEqual(req.Variables, want) {
					t.Errorf("unexpected query or variables: %#v", req.Variables)
				}
				more := page == 0
				end, errors := `"next"`, ""
				if !more {
					end = "null"
					if fail {
						errors = `,"errors":[{"message":"second page failed"}]`
					} else if err := os.WriteFile(ready, nil, 0600); err != nil {
						t.Error(err)
					}
				}
				fixture := fmt.Sprintf(`{"repository":{"issues":{"nodes":[%s],"pageInfo":{"hasNextPage":%t,"endCursor":%s}}}}`, strings.Join(pages[page], ","), more, end)
				data, err := projectIssueExampleResponse(req.Query, fixture)
				if err != nil {
					t.Error(err)
					return
				}
				fmt.Fprintf(w, `{"data":%s%s}`, data, errors)
			})
			var out, errOut bytes.Buffer
			code := run(t.Context(), []string{"-c", path, "--once"}, &out, &errOut, client)
			if requests != len(pages) {
				t.Fatalf("got %d requests, want %d", requests, len(pages))
			}
			if fail {
				if code != 1 || out.Len() != 0 || errOut.String() != "ghron: job 1: graphql: GraphQL errors: second page failed\n" {
					t.Fatalf("exit %d, stdout %q, stderr %q", code, out.String(), errOut.String())
				}
				return
			}
			if code != 0 || errOut.Len() != 0 {
				t.Fatalf("exit %d, stderr %q", code, errOut.String())
			}
			dec := json.NewDecoder(&out)
			for _, page := range pages {
				for _, node := range page {
					var invocation struct{ Stdin string }
					if err := dec.Decode(&invocation); err != nil {
						t.Fatal(err)
					}
					var got, want any
					if err := json.Unmarshal([]byte(invocation.Stdin), &got); err != nil {
						t.Fatal(err)
					}
					if err := json.Unmarshal([]byte(node), &want); err != nil {
						t.Fatal(err)
					}
					if !reflect.DeepEqual(got, want) {
						t.Errorf("hook stdin = %s, want %s", invocation.Stdin, node)
					}
				}
			}
			var extra any
			if err := dec.Decode(&extra); err != io.EOF {
				t.Errorf("unexpected extra hook output: %v, %v", extra, err)
			}
		})
	}
}

// Project a fixture using the actual query's selection sets, so the mock
// cannot accidentally supply a field that the example forgot to request.
func projectIssueExampleResponse(query, fixture string) ([]byte, error) {
	doc, err := parser.ParseQuery(&ast.Source{Input: query})
	if err != nil {
		return nil, err
	}
	var data any
	if err := json.Unmarshal([]byte(fixture), &data); err != nil {
		return nil, err
	}
	var project func(any, ast.SelectionSet) any
	project = func(value any, selected ast.SelectionSet) any {
		switch value := value.(type) {
		case []any:
			for i := range value {
				value[i] = project(value[i], selected)
			}
			return value
		case map[string]any:
			out := make(map[string]any)
			for _, selection := range selected {
				switch field := selection.(type) {
				case *ast.Field:
					if v, ok := value[field.Name]; ok {
						out[field.Alias] = project(v, field.SelectionSet)
					}
				case *ast.FragmentSpread:
					if fragment := doc.Fragments.ForName(field.Name); fragment != nil {
						for k, v := range project(value, fragment.SelectionSet).(map[string]any) {
							out[k] = v
						}
					}
				}
			}
			return out
		default:
			return value
		}
	}
	return json.Marshal(project(data, doc.Operations[0].SelectionSet))
}

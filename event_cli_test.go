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
	"slices"
	"testing"
)

func TestCLIEventJSON(t *testing.T) {
	t.Setenv(githubTokenEnv, "test-token")
	const search = `{"number":7,"node_id":"PR_7","pull_request":{},"repository_url":"https://api.github.com/repos/a/b","unmodeled":{"value":9007199254740993}}`
	const graphQL = `{"__typename":"Issue","id":"I_8","repository":{"id":"R_1","nameWithOwner":"a/b"}}`
	const unknown = `{"number":9}`
	client := localGitHub(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/search/issues":
			fmt.Fprintf(w, `{"items":[%s,%s]}`, search, unknown)
		case "/graphql":
			fmt.Fprintf(w, `{"data":{"repository":{"pullRequests":{"nodes":[%s,%s],"pageInfo":{"hasNextPage":false,"endCursor":null}}}}}`, graphQL, unknown)
		default:
			t.Errorf("unexpected path: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	})
	args := eventHookArgs(t)
	cmd, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	path := writeCLIConfig(t, "1m", tomlJob("matches", args)+`input = "event-json"
[[jobs]]
input = "event-json"
command = `+string(cmd)+`
[jobs.graphql]
query_file = "relative.graphql"
connection = "repository.pullRequests"
`)
	if err := os.WriteFile(filepath.Join(filepath.Dir(path), "relative.graphql"), []byte(cliGraphQLQuery), 0600); err != nil {
		t.Fatal(err)
	}
	var out, stderr bytes.Buffer
	if code := run(t.Context(), []string{"-c", path, "--once"}, &out, &stderr, client); code != 0 || stderr.Len() != 0 {
		t.Fatalf("code=%d, stderr=%q", code, stderr.String())
	}
	prID, issueID := "PR_7", "I_8"
	wantEvents := []Event{
		{Source: "github.search", Type: "PullRequest", ID: &prID, Scope: map[string]string{"repository_url": "https://api.github.com/repos/a/b"}, Payload: json.RawMessage(search)},
		{Source: "github.search", Type: "Issue", Payload: json.RawMessage(unknown)},
		{Source: "github.graphql", Type: "Issue", ID: &issueID, Scope: map[string]string{"repository_id": "R_1", "repository_name": "a/b"}, Payload: json.RawMessage(graphQL)},
		{Source: "github.graphql", Type: "node", Payload: json.RawMessage(unknown)},
	}
	decoder := json.NewDecoder(&out)
	for _, want := range wantEvents {
		var got eventInvocation
		if err := decoder.Decode(&got); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(got.Args, args[3:]) || !reflect.DeepEqual(got.Event, want) {
			t.Errorf("hook got argv=%q event=%+v, want argv=%q event=%+v", got.Args, got.Event, args[3:], want)
		}
	}
	if err := decoder.Decode(new(eventInvocation)); err != io.EOF {
		t.Fatalf("after last hook: got %v, want EOF", err)
	}
}

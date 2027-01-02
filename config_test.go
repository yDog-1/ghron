package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeConfig(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoadConfig(t *testing.T) {
	path := writeConfig(t, "interval = '5s'\n[[jobs]]\nquery = '  author:me  '\ncommand = ['echo', 'hello {{.Name}}', '']\n")
	cfg, err := loadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.interval != 5*time.Second || len(cfg.jobs) != 1 {
		t.Fatalf("unexpected config: %#v", cfg)
	}
	j := cfg.jobs[0]
	if j.query != "  author:me  " || j.executable != "echo" || len(j.arguments) != 2 {
		t.Fatalf("unexpected job: %#v", j)
	}
	var b strings.Builder
	if err := j.arguments[0].Execute(&b, struct{ Name string }{"world"}); err != nil || b.String() != "hello world" {
		t.Fatalf("template: %q, %v", b.String(), err)
	}
}

func TestLoadConfigRejectsInvalid(t *testing.T) {
	cases := map[string]string{
		"unknown root":        "interval='1s'\nextra=1\n[[jobs]]\nquery='x'\ncommand=['echo']",
		"unknown job":         "interval='1s'\n[[jobs]]\nquery='x'\ncommand=['echo']\nextra=1",
		"unknown input":       "interval='1s'\n[[jobs]]\nquery='x'\ncommand=['echo']\ninput='stdin'",
		"blank input":         "interval='1s'\n[[jobs]]\nquery='x'\ncommand=['echo']\ninput=''",
		"bad duration":        "interval='no'\n[[jobs]]\nquery='x'\ncommand=['echo']",
		"zero duration":       "interval='0s'\n[[jobs]]\nquery='x'\ncommand=['echo']",
		"no jobs":             "interval='1s'",
		"blank query":         "interval='1s'\n[[jobs]]\nquery='  '\ncommand=['echo']",
		"empty command":       "interval='1s'\n[[jobs]]\nquery='x'\ncommand=[]",
		"blank executable":    "interval='1s'\n[[jobs]]\nquery='x'\ncommand=['  ']",
		"template executable": "interval='1s'\n[[jobs]]\nquery='x'\ncommand=['{{.X}}']",
		"nul executable":      "interval='1s'\n[[jobs]]\nquery='x'\ncommand=[\"a\\u0000b\"]",
		"nul argument":        "interval='1s'\n[[jobs]]\nquery='x'\ncommand=['echo',\"a\\u0000b\"]",
		"bad template":        "interval='1s'\n[[jobs]]\nquery='x'\ncommand=['echo','{{']",
	}
	for name, input := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := loadConfig(writeConfig(t, input)); err == nil {
				t.Fatal("expected error")
			}
		})
	}
}

func TestGraphQLConfigValidatesJobSource(t *testing.T) {
	const query = `query ($cursor: String) { items(after: $cursor) { ...Page } }
fragment Page on Connection { nodes { id } pageInfo { hasNextPage endCursor } }`
	for _, tc := range []struct {
		name, document, jobField, graphQLField string
		wantError                              string
	}{
		{name: "query and fragment", document: query},
		{name: "mutation", document: `# query ($cursor: String)
mutation { change { id } }`, wantError: "exactly one query operation"},
		{name: "subscription", document: `subscription { changes { id } }`, wantError: "exactly one query operation"},
		{name: "multiple operations", document: query + ` mutation { change { id } }`, wantError: "exactly one query operation"},
		{name: "missing cursor declaration", document: `query { items { nodes { id } } }`, wantError: "declare $cursor"},
		{name: "required cursor", document: strings.Replace(query, "$cursor: String", "$cursor: String!", 1), wantError: "nullable String"},
		{name: "invalid document", document: `query {`, wantError: "parse query_file"},
		{name: "missing query file", wantError: "read query_file"},
		{name: "both sources", document: query, jobField: "query = ''", wantError: "exactly one of query or graphql"},
		{name: "unknown setting", document: query, graphQLField: "unexpected = true", wantError: "unknown config key"},
		{name: "reserved cursor", document: query, graphQLField: "variables = { cursor = 'first' }", wantError: "reserved for pagination"},
		{name: "nested TOML date", document: query, graphQLField: "variables = { value = [{ date = 2026-01-01 }] }", wantError: "JSON-compatible values"},
		{name: "non-finite float", document: query, graphQLField: "variables = { value = inf }", wantError: "invalid JSON"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := writeCLIConfig(t, "1m", "[[jobs]]\ncommand = ['echo', '{{']\n"+tc.jobField+"\n[jobs.graphql]\nquery_file = 'query.graphql'\nconnection = 'items'\n"+tc.graphQLField+"\n")
			if tc.document != "" {
				if err := os.WriteFile(filepath.Join(filepath.Dir(path), "query.graphql"), []byte(tc.document), 0600); err != nil {
					t.Fatal(err)
				}
			}
			_, err := loadConfig(path)
			if tc.wantError == "" {
				if err != nil {
					t.Fatal(err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.wantError) {
				t.Fatalf("got %v, want error containing %q", err, tc.wantError)
			}
		})
	}
}

func TestExampleConfig(t *testing.T) {
	if _, err := loadConfig("config.example.toml"); err != nil {
		t.Fatal(err)
	}
}

func TestDefaultConfigPath(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", "/tmp/xdg-config")
	p, err := defaultConfigPath()
	if err != nil {
		t.Fatal(err)
	}
	if p != filepath.Join("/tmp/xdg-config", "ghron", "config.toml") {
		t.Fatalf("path = %q", p)
	}
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("HOME", "/tmp/example-home")
	p, err = defaultConfigPath()
	if err != nil {
		t.Fatal(err)
	}
	if p != filepath.Join("/tmp/example-home", ".config", "ghron", "config.toml") {
		t.Fatalf("path = %q", p)
	}
}

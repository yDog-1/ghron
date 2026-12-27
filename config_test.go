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

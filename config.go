package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"text/template"
	"time"

	"github.com/BurntSushi/toml"
)

type config struct {
	interval time.Duration
	jobs     []job
}

type job struct {
	query       string
	executable  string
	arguments   []*template.Template
	graphql     *graphQLSource
	literalArgs []string
	eventJSON   bool
}

func defaultConfigPath() (string, error) {
	base := os.Getenv("XDG_CONFIG_HOME")
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("find home directory: %w", err)
		}
		base = filepath.Join(home, ".config")
	}
	return filepath.Join(base, "ghron", "config.toml"), nil
}

func loadConfig(path string) (config, error) {
	var raw struct {
		Interval string `toml:"interval"`
		Jobs     []struct {
			Query   *string        `toml:"query"`
			Command []string       `toml:"command"`
			Input   *string        `toml:"input"`
			GraphQL *graphQLConfig `toml:"graphql"`
		} `toml:"jobs"`
	}
	metadata, err := toml.DecodeFile(path, &raw)
	if err != nil {
		return config{}, fmt.Errorf("load config %q: %w", path, err)
	}
	for _, key := range metadata.Undecoded() {
		// TOML leaves nested keys of map[string]any values unmarked.
		if len(key) < 3 || key[0] != "jobs" || key[1] != "graphql" || key[2] != "variables" {
			return config{}, fmt.Errorf("unknown config key %q", key.String())
		}
	}
	interval, err := time.ParseDuration(raw.Interval)
	if err != nil {
		return config{}, fmt.Errorf("invalid interval %q: %w", raw.Interval, err)
	}
	if interval <= 0 {
		return config{}, fmt.Errorf("interval must be positive")
	}
	if len(raw.Jobs) == 0 {
		return config{}, fmt.Errorf("at least one job is required")
	}
	cfg := config{interval: interval, jobs: make([]job, 0, len(raw.Jobs))}
	for i, r := range raw.Jobs {
		if (r.Query == nil) == (r.GraphQL == nil) {
			return config{}, fmt.Errorf("job %d: set exactly one of query or graphql", i+1)
		}
		if r.Query != nil && strings.TrimSpace(*r.Query) == "" {
			return config{}, fmt.Errorf("job %d: query must not be blank", i+1)
		}
		if len(r.Command) == 0 {
			return config{}, fmt.Errorf("job %d: command must contain an executable", i+1)
		}
		executable := r.Command[0]
		if strings.TrimSpace(executable) == "" || strings.ContainsRune(executable, 0) || strings.Contains(executable, "{{") || strings.Contains(executable, "}}") {
			return config{}, fmt.Errorf("job %d: executable must be nonblank and contain no template delimiters or NUL", i+1)
		}
		j := job{executable: executable}
		if r.Input != nil {
			if *r.Input != "event-json" {
				return config{}, fmt.Errorf("job %d: unknown input %q (expected event-json)", i+1, *r.Input)
			}
			j.eventJSON = true
		}
		args := r.Command[1:]
		for n, arg := range args {
			if strings.ContainsRune(arg, 0) {
				return config{}, fmt.Errorf("job %d argument %d: contains NUL", i+1, n+1)
			}
		}
		if r.GraphQL != nil {
			source, err := r.GraphQL.load(filepath.Dir(path))
			if err != nil {
				return config{}, fmt.Errorf("job %d: graphql: %w", i+1, err)
			}
			j.graphql = &source
		} else {
			j.query = *r.Query
		}
		if j.eventJSON || j.graphql != nil {
			j.literalArgs = args
		} else {
			for n, arg := range args {
				tmpl, err := template.New(fmt.Sprintf("job %d argument %d", i+1, n+1)).Parse(arg)
				if err != nil {
					return config{}, fmt.Errorf("job %d argument %d: invalid template: %w", i+1, n+1, err)
				}
				j.arguments = append(j.arguments, tmpl)
			}
		}
		cfg.jobs = append(cfg.jobs, j)
	}
	return cfg, nil
}

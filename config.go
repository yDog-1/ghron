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
	query      string
	executable string
	arguments  []*template.Template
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
			Query   string   `toml:"query"`
			Command []string `toml:"command"`
		} `toml:"jobs"`
	}
	metadata, err := toml.DecodeFile(path, &raw)
	if err != nil {
		return config{}, fmt.Errorf("load config %q: %w", path, err)
	}
	if keys := metadata.Undecoded(); len(keys) > 0 {
		return config{}, fmt.Errorf("unknown config key %q", keys[0].String())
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
		if strings.TrimSpace(r.Query) == "" {
			return config{}, fmt.Errorf("job %d: query must not be blank", i+1)
		}
		if len(r.Command) == 0 {
			return config{}, fmt.Errorf("job %d: command must contain an executable", i+1)
		}
		executable := r.Command[0]
		if strings.TrimSpace(executable) == "" || strings.ContainsRune(executable, 0) || strings.Contains(executable, "{{") || strings.Contains(executable, "}}") {
			return config{}, fmt.Errorf("job %d: executable must be nonblank and contain no template delimiters or NUL", i+1)
		}
		j := job{query: r.Query, executable: executable, arguments: make([]*template.Template, 0, len(r.Command)-1)}
		for n, arg := range r.Command[1:] {
			if strings.ContainsRune(arg, 0) {
				return config{}, fmt.Errorf("job %d argument %d: contains NUL", i+1, n+1)
			}
			tmpl, err := template.New(fmt.Sprintf("job %d argument %d", i+1, n+1)).Parse(arg)
			if err != nil {
				return config{}, fmt.Errorf("job %d argument %d: invalid template: %w", i+1, n+1, err)
			}
			j.arguments = append(j.arguments, tmpl)
		}
		cfg.jobs = append(cfg.jobs, j)
	}
	return cfg, nil
}

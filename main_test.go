package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/google/go-github/v84/github"
)

func TestCLIFlags(t *testing.T) {
	t.Setenv("GH_TOKEN", "")
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	for _, tc := range []struct {
		args []string
		code int
		want string
	}{
		{[]string{"--help"}, 0, "Usage: ghron [flags]"},
		{[]string{"-h"}, 0, "--dry-run"},
		{[]string{"--version"}, 0, "ghron "},
		{[]string{"-v"}, 0, "ghron "},
		{[]string{"--unknown"}, 2, "unknown flag"},
		{[]string{"extra"}, 2, "unexpected argument"},
		{[]string{"--config"}, 2, "needs an argument"},
		{[]string{"--once"}, 1, filepath.Join("ghron", "config.toml")},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			var out, errOut bytes.Buffer
			code := run(t.Context(), tc.args, &out, &errOut, nil)
			output := out.String() + errOut.String()
			if code != tc.code || !strings.Contains(output, tc.want) {
				t.Fatalf("exit %d, output %q; want exit %d and %q", code, output, tc.code, tc.want)
			}
		})
	}
	path := writeCLIConfig(t, "1m", tomlJob("example", []string{"unused"}))
	var out, errOut bytes.Buffer
	if code := run(t.Context(), []string{"-c", path, "--once"}, &out, &errOut, nil); code != 1 || !strings.Contains(errOut.String(), "GH_TOKEN") {
		t.Fatalf("without GH_TOKEN: exit %d, stderr %q", code, errOut.String())
	}
}

func TestOnceContinuesAfterFailures(t *testing.T) {
	t.Setenv("GH_TOKEN", "test-token")
	t.Setenv("GHRON_TEST_PROCESS", "print")
	var queries []string
	client := localGitHub(t, func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer test-token" {
			t.Errorf("authorization = %q", got)
		}
		q := r.URL.Query().Get("q")
		queries = append(queries, q)
		switch q {
		case "API error":
			w.WriteHeader(http.StatusInternalServerError)
			fmt.Fprint(w, `{"message":"search unavailable"}`)
		case "matches":
			fmt.Fprint(w, `{"total_count":2,"items":[{"number":1,"title":"failing","user":{"login":"a"}},{"number":2,"title":"two words\n\";$HOME *","html_url":"https://example.com/2","user":{"login":"b"}}]}`)
		case "empty":
			fmt.Fprint(w, `{"total_count":0,"items":[]}`)
		case "later":
			fmt.Fprint(w, `{"total_count":1,"items":[{"number":3,"title":"later","user":{"login":"c"}}]}`)
		}
	})
	argv := append(processArgs(t), "{{.Number}}", "{{.Title}}", "{{.User.Login}}", "{{.HTMLURL}}", "")
	path := writeCLIConfig(t, "1h", tomlJob("API error", argv)+tomlJob("matches", argv)+tomlJob("empty", []string{"must-not-run"})+tomlJob("later", argv))
	var out, errOut bytes.Buffer
	code := run(t.Context(), []string{"--config", path, "--once"}, &out, &errOut, client)
	if code != 1 || !strings.Contains(errOut.String(), "search unavailable") || !strings.Contains(errOut.String(), "exit status 7") || strings.Contains(errOut.String(), "must-not-run") {
		t.Fatalf("exit %d, stderr %q", code, errOut.String())
	}
	if !slices.Equal(queries, []string{"API error", "matches", "empty", "later"}) {
		t.Fatalf("queries = %q", queries)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	want := [][]string{{"1", "failing", "a", "<nil>", ""}, {"2", "two words\n\";$HOME *", "b", "https://example.com/2", ""}, {"3", "later", "c", "<nil>", ""}}
	if len(lines) != len(want) {
		t.Fatalf("stdout = %q, want %d command invocations", out.String(), len(want))
	}
	for i, line := range lines {
		var got []string
		if err := json.Unmarshal([]byte(line), &got); err != nil || !slices.Equal(got, want[i]) {
			t.Errorf("command %d: got %q (%v), want %q", i+1, got, err, want[i])
		}
	}
}

func TestOnceDryRun(t *testing.T) {
	t.Setenv("GH_TOKEN", "test-token")
	client := localGitHub(t, func(w http.ResponseWriter, r *http.Request) {
		if got := r.URL.Query().Get("q"); got != "preview" {
			t.Errorf("query = %q, want preview", got)
		}
		fmt.Fprint(w, `{"total_count":1,"items":[{"title":"line one\nline two"}]}`)
	})
	path := writeCLIConfig(t, "1h", tomlJob("preview", []string{"missing-executable", "{{.Title}}", "$HOME", ""}))
	var out, errOut bytes.Buffer
	code := run(t.Context(), []string{"-c", path, "--once", "--dry-run"}, &out, &errOut, client)
	if code != 0 || out.String() != `["missing-executable" "line one\nline two" "$HOME" ""]`+"\n" || errOut.Len() != 0 {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, out.String(), errOut.String())
	}
}

func TestDryRunRejectsUnrepresentableArgument(t *testing.T) {
	t.Setenv("GH_TOKEN", "test-token")
	client := localGitHub(t, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"total_count":1,"items":[{"title":"a\u0000b"}]}`)
	})
	path := writeCLIConfig(t, "1h", tomlJob("preview", []string{"unused", "{{.Title}}"}))
	var out, errOut bytes.Buffer
	code := run(t.Context(), []string{"-c", path, "--once", "--dry-run"}, &out, &errOut, client)
	if code != 1 || out.Len() != 0 || !strings.Contains(errOut.String(), "NUL") {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, out.String(), errOut.String())
	}
}

func TestPollRepeatsMatchingResource(t *testing.T) {
	t.Setenv("GH_TOKEN", "test-token")
	t.Setenv("GHRON_TEST_PROCESS", "print")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	requests := 0
	client := localGitHub(t, func(w http.ResponseWriter, r *http.Request) {
		requests++
		if requests == 3 {
			cancel()
			return
		}
		fmt.Fprint(w, `{"total_count":1,"items":[{"number":42}]}`)
	})
	path := writeCLIConfig(t, "1ms", tomlJob("repeat", append(processArgs(t), "{{.Number}}")))
	var out, errOut bytes.Buffer
	code := run(ctx, []string{"-c", path}, &out, &errOut, client)
	if code != 0 || out.String() != "[\"42\"]\n[\"42\"]\n" || errOut.Len() != 0 {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, out.String(), errOut.String())
	}
}

func TestTerminationSignals(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires Unix signals")
	}
	for _, sig := range []os.Signal{os.Interrupt, syscall.SIGTERM} {
		t.Run(sig.String(), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			ready := make(chan struct{}, 1)
			client := localGitHub(t, func(w http.ResponseWriter, r *http.Request) {
				fmt.Fprint(w, `{"total_count":1,"items":[{"number":42}]}`)
			})
			marker := filepath.Join(t.TempDir(), "running")
			path := writeCLIConfig(t, "1h", tomlJob("signal", append(processArgs(t), marker)))
			cmd := exec.CommandContext(ctx, mustExecutable(t), "-test.run=^TestCLIProcess$", "--", "-c", path)
			cmd.Env = append(os.Environ(), "GH_TOKEN=test-token", "GHRON_TEST_CLI_URL="+client.BaseURL.String(), "GHRON_TEST_PROCESS=block")
			var errOut bytes.Buffer
			cmd.Stderr = &errOut
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { done <- cmd.Wait() }()
			t.Cleanup(func() { _ = cmd.Process.Kill() })
			go func() {
				ticker := time.NewTicker(10 * time.Millisecond)
				defer ticker.Stop()
				for {
					select {
					case <-ctx.Done():
						return
					case <-ticker.C:
						if _, err := os.Stat(marker); err == nil {
							ready <- struct{}{}
							return
						}
					}
				}
			}()
			select {
			case <-ready:
			case err := <-done:
				t.Fatalf("exited before starting command: %v, stderr %q", err, errOut.String())
			case <-ctx.Done():
				t.Fatal("command never started")
			}
			if err := cmd.Process.Signal(sig); err != nil {
				t.Fatal(err)
			}
			if err := <-done; err != nil || errOut.Len() != 0 {
				t.Fatalf("signal exit: %v, stderr %q", err, errOut.String())
			}
		})
	}
}

func TestCLIProcess(t *testing.T) {
	base := os.Getenv("GHRON_TEST_CLI_URL")
	if base == "" {
		return
	}
	client := github.NewClient(&http.Client{Timeout: time.Second})
	client.BaseURL, _ = url.Parse(base)
	os.Exit(runWithSignals(os.Args[slices.Index(os.Args, "--")+1:], os.Stdout, os.Stderr, client))
}

func TestJobProcess(t *testing.T) {
	mode := os.Getenv("GHRON_TEST_PROCESS")
	if mode == "" {
		return
	}
	args := os.Args[slices.Index(os.Args, "--")+1:]
	if os.Getenv("GH_TOKEN") != "" {
		fmt.Fprintln(os.Stderr, "GH_TOKEN leaked to job")
		os.Exit(3)
	}
	if mode == "block" {
		if err := os.WriteFile(args[0], nil, 0600); err != nil {
			t.Fatal(err)
		}
		time.Sleep(12 * time.Second)
		os.Exit(4)
	}
	if err := json.NewEncoder(os.Stdout).Encode(args); err != nil {
		t.Fatal(err)
	}
	if args[0] == "1" {
		os.Exit(7)
	}
	os.Exit(0)
}

func localGitHub(t *testing.T, handler http.HandlerFunc) *github.Client {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	client := github.NewClient(server.Client())
	client.BaseURL, _ = url.Parse(server.URL + "/")
	return client
}

func writeCLIConfig(t *testing.T, interval string, jobs string) string {
	t.Helper()
	return writeConfig(t, fmt.Sprintf("interval = %q\n%s", interval, jobs))
}

func tomlJob(query string, command []string) string {
	encoded, _ := json.Marshal(command)
	return fmt.Sprintf("[[jobs]]\nquery = %q\ncommand = %s\n", query, encoded)
}

func processArgs(t *testing.T) []string {
	return []string{mustExecutable(t), "-test.run=^TestJobProcess$", "--"}
}

func mustExecutable(t *testing.T) string {
	t.Helper()
	path, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return path
}

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"testing"
)

type sourceFunc func(context.Context, func(string)) ([]Delivery, error)

func (f sourceFunc) Receive(ctx context.Context, warn func(string)) ([]Delivery, error) {
	return f(ctx, warn)
}

type eventInvocation struct {
	Args  []string `json:"args"`
	Event Event    `json:"event"`
}

func TestEventHookProcess(t *testing.T) {
	if os.Getenv("GHRON_TEST_EVENT_HOOK") == "" {
		return
	}
	for _, name := range []string{"GH_TOKEN", "synthetic_source_token"} {
		if _, present := os.LookupEnv(name); present {
			fmt.Fprintln(os.Stderr, "source credential inherited by hook")
			os.Exit(3)
		}
	}
	var event Event
	if err := json.NewDecoder(os.Stdin).Decode(&event); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(4)
	}
	args := os.Args[slices.Index(os.Args, "--")+1:]
	if err := json.NewEncoder(os.Stdout).Encode(eventInvocation{Args: args, Event: event}); err != nil {
		os.Exit(5)
	}
	if event.Type == "fail" {
		os.Exit(7)
	}
	os.Exit(0)
}

func eventHookArgs(t *testing.T) []string {
	t.Helper()
	t.Setenv("GHRON_TEST_EVENT_HOOK", "1")
	return []string{mustExecutable(t), "-test.run=^TestEventHookProcess$", "--", "{{.Title}}", "$HOME; *", ""}
}

func TestSourceDispatchAndConfirmation(t *testing.T) {
	for _, tc := range []struct {
		name, kind, diagnostic string
		dryRun, confirmFails   bool
		wantConfirm            int
	}{
		{name: "duplicate deliveries", kind: "ok", wantConfirm: 2},
		{name: "hook failed", kind: "fail", diagnostic: "exit status 7"},
		{name: "confirmation unknown", kind: "ok", confirmFails: true, diagnostic: "confirm delivery: outcome unknown", wantConfirm: 2},
		{name: "dry-run", kind: "ok", dryRun: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(githubTokenEnv, "fake-github-secret")
			t.Setenv("synthetic_source_token", "fake-source-secret")
			args := eventHookArgs(t)
			id := "same-event"
			event := Event{Source: "synthetic", Type: tc.kind, ID: &id, Scope: map[string]string{"space": "a"}, Payload: json.RawMessage(`{"number":9007199254740993}`)}
			var out, stderr bytes.Buffer
			confirms, receives := 0, 0
			delivery := Delivery{Event: event, Confirm: func(context.Context) error {
				confirms++
				if bytes.Count(out.Bytes(), []byte("\n")) != confirms {
					t.Error("confirmation did not follow successful hook execution")
				}
				if tc.confirmFails {
					return errors.New("outcome unknown")
				}
				return nil
			}}
			job := sourceJob{executable: args[0], prepare: eventJSONInput(args[1:]), source: sourceFunc(func(context.Context, func(string)) ([]Delivery, error) {
				receives++
				if receives == 1 {
					return []Delivery{delivery, delivery}, nil
				}
				return nil, io.EOF
			})}
			runner := commandRunner{dryRun: tc.dryRun, out: &out, errOut: &stderr, env: hookEnvironment(githubTokenEnv, "SYNTHETIC_SOURCE_TOKEN")}
			jobs := []sourceJob{job}
			if failed := poll(t.Context(), jobs, runner); failed != (tc.diagnostic != "") || confirms != tc.wantConfirm || !strings.Contains(stderr.String(), tc.diagnostic) {
				t.Fatalf("failed=%v, confirms=%d, stderr=%q", failed, confirms, stderr.String())
			}
			if poll(t.Context(), jobs, runner) || poll(t.Context(), jobs, runner) || receives != 2 {
				t.Fatalf("clean EOF should stop future receives; receives=%d", receives)
			}
			if tc.dryRun {
				if want := fmt.Sprintf("%q\n", args); out.String() != want+want {
					t.Fatalf("preview = %q", out.String())
				}
				return
			}
			decoder := json.NewDecoder(&out)
			for range 2 {
				var got eventInvocation
				err := decoder.Decode(&got)
				if err != nil || !slices.Equal(got.Args, args[3:]) || got.Event.ID == nil || *got.Event.ID != id || got.Event.Source != event.Source || got.Event.Type != tc.kind || got.Event.Scope["space"] != "a" || !bytes.Equal(got.Event.Payload, event.Payload) {
					t.Fatalf("hook got %#v, %v", got, err)
				}
			}
		})
	}
}

func TestSourceFailureAndCancellation(t *testing.T) {
	for _, canceled := range []bool{false, true} {
		ctx, cancel := context.WithCancel(t.Context())
		var out, stderr bytes.Buffer
		job := sourceJob{source: sourceFunc(func(ctx context.Context, warn func(string)) ([]Delivery, error) {
			if canceled {
				cancel()
				return []Delivery{{}}, ctx.Err()
			}
			warn("incomplete")
			return nil, fmt.Errorf("read failed: %w", io.EOF)
		}), prepare: func(Event) ([]string, io.Reader, error) {
			t.Fatal("must not dispatch")
			return nil, nil, nil
		}}
		done, failed := runSource(ctx, job, 1, commandRunner{out: &out, errOut: &stderr})
		cancel()
		if done || failed == canceled || out.Len() != 0 {
			t.Fatalf("canceled=%v: done=%v failed=%v stdout=%q", canceled, done, failed, out.String())
		}
		if canceled && stderr.Len() != 0 || !canceled && (!strings.Contains(stderr.String(), "warning: job 1: incomplete") || !strings.Contains(stderr.String(), "read failed: EOF")) {
			t.Fatalf("canceled=%v: stderr=%q", canceled, stderr.String())
		}
	}
}

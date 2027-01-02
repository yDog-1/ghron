package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
)

// Source receives one batch. A poller can fetch a snapshot; a receiver can
// block for a delivery. A non-EOF error may accompany usable partial results.
// Receive must honor ctx. io.EOF alone means the source is finished.
type Source interface {
	Receive(ctx context.Context, warn func(string)) ([]Delivery, error)
}

// Event is the transport-neutral JSON envelope. ID and Scope may be unknown.
type Event struct {
	Source  string            `json:"source"`
	Type    string            `json:"type"`
	ID      *string           `json:"id"`
	Scope   map[string]string `json:"scope"`
	Payload json.RawMessage   `json:"payload"`
}

// Delivery separates the event from optional upstream confirmation. Confirm
// is called only after a real hook exits successfully; nil means the adapter
// positively confirmed delivery. A hook exit is not itself confirmation.
type Delivery struct {
	Event   Event
	Label   string // optional human-readable diagnostic label
	Confirm func(context.Context) error
}

type sourceJob struct {
	source     Source
	executable string
	prepare    func(Event) ([]string, io.Reader, error)
}

func eventJSONInput(args []string) func(Event) ([]string, io.Reader, error) {
	return func(event Event) ([]string, io.Reader, error) {
		if event.Source == "" || event.Type == "" || len(event.Payload) == 0 {
			return nil, nil, fmt.Errorf("event requires source, type and JSON payload")
		}
		data, err := json.Marshal(event)
		if err != nil {
			return nil, nil, fmt.Errorf("encode event: %w", err)
		}
		return args, bytes.NewReader(data), nil
	}
}

func poll(ctx context.Context, jobs []sourceJob, runner commandRunner) (failed bool) {
	for i := range jobs {
		if ctx.Err() != nil {
			break
		}
		if jobs[i].source == nil {
			continue
		}
		done, jobFailed := runSource(ctx, jobs[i], i+1, runner)
		if done {
			jobs[i].source = nil
		}
		failed = failed || jobFailed
	}
	return failed
}

func runSource(ctx context.Context, job sourceJob, number int, runner commandRunner) (done, failed bool) {
	if ctx.Err() != nil {
		return false, false
	}
	deliveries, err := job.source.Receive(ctx, func(message string) {
		fmt.Fprintf(runner.errOut, "ghron: warning: job %d: %s\n", number, message)
	})
	// Wrapped EOF can be a transport or decoding error, not a clean stop.
	done = err == io.EOF
	if err != nil && !done && ctx.Err() == nil {
		fmt.Fprintf(runner.errOut, "ghron: job %d: %v\n", number, err)
		failed = true
	}
	for i, delivery := range deliveries {
		if ctx.Err() != nil {
			break
		}
		label := delivery.Label
		if label == "" {
			label = fmt.Sprintf("delivery %d", i+1)
		}
		args, stdin, err := job.prepare(delivery.Event)
		if err == nil {
			err = runner.run(ctx, job.executable, args, stdin)
		}
		if ctx.Err() != nil {
			break
		}
		if err != nil {
			fmt.Fprintf(runner.errOut, "ghron: job %d, %s: %v\n", number, label, err)
			failed = true
			continue
		}
		if !runner.dryRun && delivery.Confirm != nil {
			if err := delivery.Confirm(ctx); err != nil {
				fmt.Fprintf(runner.errOut, "ghron: job %d, %s: confirm delivery: %v\n", number, label, err)
				failed = true
			}
		}
	}
	return done, failed
}

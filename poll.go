package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/google/go-github/v84/github"
)

func poll(ctx context.Context, search *searcher, jobs []job, dryRun bool, out, errOut io.Writer) (failed bool) {
	for i, job := range jobs {
		if ctx.Err() != nil {
			break
		}
		issues, err := search.issues(ctx, job.query, func(message string) {
			fmt.Fprintf(errOut, "ghron: warning: job %d: %s\n", i+1, message)
		})
		if err != nil && ctx.Err() == nil {
			fmt.Fprintf(errOut, "ghron: job %d: search: %v\n", i+1, err)
			failed = true
		}
		for _, issue := range issues {
			if ctx.Err() != nil {
				break
			}
			if err := runJob(ctx, job, issue, dryRun, out, errOut); err != nil && ctx.Err() == nil {
				fmt.Fprintf(errOut, "ghron: job %d, result #%d: %v\n", i+1, issue.GetNumber(), err)
				failed = true
			}
		}
	}
	return failed
}

func runJob(ctx context.Context, job job, issue *github.Issue, dryRun bool, out, errOut io.Writer) error {
	args := make([]string, 0, len(job.arguments))
	for i, arg := range job.arguments {
		var value strings.Builder
		if err := arg.Execute(&value, issue); err != nil {
			return fmt.Errorf("render command argument %d: %w", i+1, err)
		}
		if strings.ContainsRune(value.String(), 0) {
			return fmt.Errorf("render command argument %d: contains NUL", i+1)
		}
		args = append(args, value.String())
	}
	if dryRun {
		_, err := fmt.Fprintf(out, "%q\n", append([]string{job.executable}, args...))
		return err
	}
	cmd := exec.CommandContext(ctx, job.executable, args...)
	cmd.Stdout, cmd.Stderr = out, errOut
	cmd.Env = slices.DeleteFunc(os.Environ(), func(entry string) bool {
		name, _, _ := strings.Cut(entry, "=")
		return strings.EqualFold(name, "GH_TOKEN")
	})
	cmd.WaitDelay = time.Second
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("run %q: %w", job.executable, err)
	}
	return nil
}

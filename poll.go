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
)

type commandRunner struct {
	dryRun      bool
	out, errOut io.Writer
	env         []string
}

func hookEnvironment(credentialKeys ...string) []string {
	return slices.DeleteFunc(os.Environ(), func(entry string) bool {
		name, _, _ := strings.Cut(entry, "=")
		return slices.ContainsFunc(credentialKeys, func(key string) bool {
			return strings.EqualFold(name, key)
		})
	})
}

func (r commandRunner) run(ctx context.Context, executable string, args []string, stdin io.Reader) error {
	if r.dryRun {
		_, err := fmt.Fprintf(r.out, "%q\n", append([]string{executable}, args...))
		return err
	}
	cmd := exec.CommandContext(ctx, executable, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, r.out, r.errOut
	// Never let a nil environment implicitly inherit the parent's credentials.
	cmd.Env = append([]string{}, r.env...)
	cmd.WaitDelay = time.Second
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("run %q: %w", executable, err)
	}
	return nil
}

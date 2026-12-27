package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"runtime/debug"
	"strings"
	"syscall"
	"time"

	"github.com/google/go-github/v84/github"
	"github.com/spf13/pflag"
)

func main() {
	httpClient := &http.Client{
		Timeout: 30 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			origin := via[0].URL
			if req.URL.Scheme != origin.Scheme || req.URL.Host != origin.Host {
				return http.ErrUseLastResponse
			}
			if len(via) >= 10 {
				return fmt.Errorf("stopped after 10 redirects")
			}
			return nil
		},
	}
	os.Exit(runWithSignals(os.Args[1:], os.Stdout, os.Stderr, github.NewClient(httpClient)))
}

func runWithSignals(args []string, out, errOut io.Writer, client *github.Client) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return run(ctx, args, out, errOut, client)
}

func run(ctx context.Context, args []string, out, errOut io.Writer, client *github.Client) int {
	flags := pflag.NewFlagSet("ghron", pflag.ContinueOnError)
	flags.SetOutput(io.Discard)
	path := flags.StringP("config", "c", "", "Path to configuration file")
	once := flags.Bool("once", false, "Run once and exit")
	dryRun := flags.Bool("dry-run", false, "Print commands without executing them")
	version := flags.BoolP("version", "v", false, "Show version")
	help := flags.BoolP("help", "h", false, "Show help")
	if err := flags.Parse(args); err != nil {
		fmt.Fprintf(errOut, "ghron: %v\n", err)
		return 2
	}
	if flags.NArg() != 0 {
		fmt.Fprintf(errOut, "ghron: unexpected argument %q\n", flags.Arg(0))
		return 2
	}
	if *help {
		fmt.Fprintln(out, "Usage: ghron [flags]\n\nFlags:")
		fmt.Fprint(out, flags.FlagUsages())
		return 0
	}
	if *version {
		v := "(devel)"
		if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" {
			v = info.Main.Version
		}
		fmt.Fprintln(out, "ghron", v)
		return 0
	}

	if !flags.Changed("config") {
		defaultPath, err := defaultConfigPath()
		if err != nil {
			fmt.Fprintf(errOut, "ghron: %v\n", err)
			return 1
		}
		*path = defaultPath
	}
	cfg, err := loadConfig(*path)
	if err != nil {
		fmt.Fprintf(errOut, "ghron: %v\n", err)
		return 1
	}
	token := strings.TrimSpace(os.Getenv("GH_TOKEN"))
	if token == "" {
		fmt.Fprintln(errOut, "ghron: GH_TOKEN is required")
		return 1
	}
	search := searcher{client: client.WithAuthToken(token)}
	for ctx.Err() == nil {
		failed := poll(ctx, &search, cfg.jobs, *dryRun, out, errOut)
		if *once {
			if failed {
				return 1
			}
			return 0
		}
		timer := time.NewTimer(cfg.interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return 0
		case <-timer.C:
		}
	}
	return 0
}

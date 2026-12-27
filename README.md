# ghron

ghron runs a command for each issue or pull request returned by a GitHub search. It repeats the search at a configured interval. A result that still matches can run the command again in a later cycle.

## Requirements

- Nix with flakes enabled, or Go 1.25 or later to build without Nix.
- A nonempty `GH_TOKEN` with access to the resources in your searches. Use the least privilege your searches require. Private resources require appropriate access.

## Install

### With Nix

Run ghron without installing it:

```sh
nix run github:yDog-1/ghron -- --help
```

To install ghron in your Nix profile instead:

```sh
nix profile add github:yDog-1/ghron
```

The flake provides `packages.<system>.ghron` as the default package on x86-64 and AArch64 Linux and macOS.

### Without Nix

Build from this repository. No published release is required.

```sh
git clone https://github.com/yDog-1/ghron.git
cd ghron
go build -o ghron .
```

Move the binary to a directory on your `PATH`, or run it from the repository as `./ghron`.

## Configure

Create the configuration directory. If `XDG_CONFIG_HOME` is unset, ghron reads `~/.config/ghron/config.toml` by default.

```sh
config_dir="${XDG_CONFIG_HOME:-$HOME/.config}/ghron"
mkdir -p "$config_dir"
```

To start with the example from the Nix package:

```sh
package=$(nix build --no-link --print-out-paths github:yDog-1/ghron) &&
  cp -i "$package/share/ghron/config.example.toml" "$config_dir/config.toml"
```

If you cloned the repository, run `cp -i config.example.toml "$config_dir/config.toml"` from the checkout instead.

The configuration accepts these keys:

| Key | Type | Meaning |
| --- | --- | --- |
| `interval` | string | Positive duration accepted by [`time.ParseDuration`](https://pkg.go.dev/time#ParseDuration), such as `15m` or `1h`. |
| `jobs[].query` | string | Nonblank GitHub issue or pull request search query. ghron sends it unchanged. |
| `jobs[].command` | array of strings | A fixed executable name or path, followed by zero or more argument templates. |

Include at least one `[[jobs]]` entry. ghron validates the configuration and parses argument templates at startup.

```toml
interval = "15m"

[[jobs]]
query = "is:issue is:open assignee:@me"
command = ["printf", "#%s %s\n%s\n", "{{.Number}}", "{{.Title}}", "{{.HTMLURL}}"]
```

Each argument is a Go [`text/template`](https://pkg.go.dev/text/template) evaluated against a [`github.Issue`](https://pkg.go.dev/github.com/google/go-github/v84/github#Issue), for both issues and pull requests. For example, `{{.Number}}`, `{{.Title}}`, `{{.HTMLURL}}`, and `{{.User.Login}}` refer to fields of that result. Use a fixed executable. Arguments are passed separately, not interpreted as shell syntax. Treat search results as untrusted input, especially if a hook passes them to another program.

To use a hook, install an executable script and give its absolute path. For example:

```toml
[[jobs]]
query = "repo:OWNER/REPO is:pr is:open review-requested:@me"
command = ["/opt/ghron/bin/review-hook", "{{.Number}}", "{{.HTMLURL}}"]
```

Replace `OWNER/REPO` and the hook path with your own values. Make hooks safe to run more than once for the same result. The example configuration prints matches instead of changing them.

## Run

Set `GH_TOKEN` in your environment before running ghron. The token is required for normal runs and dry runs. Help and version do not require a token or make API calls.

```sh
export GH_TOKEN='your-token'
ghron --once --dry-run
ghron --config /etc/ghron/config.toml
```

If you did not install ghron, replace `ghron` with `nix run github:yDog-1/ghron --` or run the binary you built as `./ghron`.

Avoid putting a real token in shell history. Use your secret manager or another secure method to set `GH_TOKEN` in practice.

`--dry-run` performs the searches but does not execute commands. It displays each command as a bracketed list of individually delimited, Go-quoted arguments. The output is a preview, not a shell command to copy and execute. `--once` runs one cycle instead of polling and exits nonzero if a search, template expansion, or command fails. Use `--help` for the full flag list and `--version` for the version.

## Run with systemd

Install the binary and configuration at absolute paths, then create a root-owned environment file accessible only to root. For example, put `GH_TOKEN=your-token` in `/etc/ghron/ghron.env` and restrict access to that file. Do not commit the token.

Create a service unit and replace the paths and user with values for your system:

```ini
[Unit]
Description=ghron GitHub search jobs
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=ghron
EnvironmentFile=/etc/ghron/ghron.env
ExecStart=/usr/local/bin/ghron --config /etc/ghron/config.toml
Restart=on-failure

[Install]
WantedBy=multi-user.target
```

Systemd reads the environment file. The service user needs read access to the configuration and execute access to each configured hook. Reload systemd and start the service:

```sh
sudo systemctl daemon-reload
sudo systemctl enable --now ghron.service
sudo journalctl -u ghron.service -f
```

## Operation and limits

- ghron runs the first cycle immediately and stays in the foreground by default. Jobs and commands run one at a time. The interval starts after the cycle finishes.
- A search warning is not a job failure. A GitHub API error fails that job for the current cycle, but the remaining jobs continue. If a later page fails, commands still run for results from pages already retrieved.
- [GitHub search](https://docs.github.com/en/rest/search/search) returns at most 1,000 results per query and can report incomplete results. Narrow the query when complete coverage matters.
- When GitHub reports a rate limit, ghron waits for the cooldown before the next request.
- `SIGINT` and `SIGTERM` stop ghron and cancel the active direct child process. ghron does not manage descendants of that child. Design hooks accordingly.

## State and security

ghron does not keep a history or skip results it has seen before. Build idempotency or duplicate prevention into hooks. If a hook marks an issue as processed, adjust the query to exclude it.

Use only configurations and executables you trust. Commands run with the same privileges as ghron and inherit its environment except for `GH_TOKEN`. Do not pass issue titles, bodies, or other untrusted values as code to a shell or interpreter. Use a fixed executable and use `--` to end option parsing where the executable supports it. Dry-run output and command logs can contain private search data.

## License

See [LICENSE](LICENSE).

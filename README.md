# ghron

ghron runs a command for each result returned by a GitHub search or GraphQL query. It repeats jobs at a configured interval. A result that still matches can run the command again in a later cycle.

## Requirements

- Nix with flakes enabled, or Go 1.25 or later to build without Nix.
- A nonempty `GH_TOKEN` with access to the resources in your jobs. Use the least privilege your jobs require. Private resources require appropriate access.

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
| `jobs[].query` | string | Nonblank GitHub issue or pull request search query. ghron sends it unchanged. Use this or `jobs[].graphql`, not both. |
| `jobs[].command` | array of strings | A fixed executable name or path followed by arguments. By default, search jobs use templates and GraphQL jobs use literal arguments. |
| `jobs[].input` | string | Omit to keep the existing Search argv or GraphQL node stdin behavior. Set to `event-json` to send the common envelope on stdin with literal argv. |
| `jobs[].graphql.query_file` | string | Path to a GraphQL document, absolute or relative to the configuration file's directory. |
| `jobs[].graphql.connection` | string | Dot-separated response path to the connection to paginate. |
| `jobs[].graphql.cursor_variable` | string | Name of the cursor variable. Defaults to `cursor`. |
| `jobs[].graphql.variables` | TOML table | Variables passed to the query as JSON values. TOML date and time values are not supported. |

Include at least one `[[jobs]]` entry. ghron validates the configuration and parses search argument templates at startup.

```toml
interval = "15m"

[[jobs]]
query = "is:issue is:open assignee:@me"
command = ["printf", "#%s %s\n%s\n", "{{.Number}}", "{{.Title}}", "{{.HTMLURL}}"]
```

For a search job, each argument is a Go [`text/template`](https://pkg.go.dev/text/template) evaluated against a [`github.Issue`](https://pkg.go.dev/github.com/google/go-github/v84/github#Issue), for both issues and pull requests. For example, `{{.Number}}`, `{{.Title}}`, `{{.HTMLURL}}`, and `{{.User.Login}}` refer to fields of that result. Use a fixed executable. Arguments are passed separately, not interpreted as shell syntax. Treat search results as untrusted input, especially if a hook passes them to another program.

To use a hook, install an executable script and give its absolute path. For example:

```toml
[[jobs]]
query = "repo:OWNER/REPO is:pr is:open review-requested:@me"
command = ["/opt/ghron/bin/review-hook", "{{.Number}}", "{{.HTMLURL}}"]
```

Replace `OWNER/REPO` and the hook path with your own values. Make hooks safe to run more than once for the same result. The example configuration prints matches instead of changing them.

### GraphQL jobs

A GraphQL job passes each node from one connection to the hook as JSON on standard input. Its command arguments are literal strings, not templates or shell syntax. The hook runs once per node. ghron strips `GH_TOKEN` from the hook environment, as it does for search jobs.

Copy [examples/open-prs.graphql](examples/open-prs.graphql) from the checkout into an `examples` directory next to your configuration file. Add this job to that configuration and replace the hook path:

```toml
[[jobs]]
command = ["/path/to/hook", "literal args"]

[jobs.graphql]
query_file = "examples/open-prs.graphql"
connection = "repository.pullRequests"
# cursor_variable = "cursor" # This is the default.

[jobs.graphql.variables]
owner = "yDog-1"
name = "nix-config"
base = "main"
```

The example selects open pull requests against `main`, the repository's default branch. It includes the head SHA, CI status, review threads, comments, and reply IDs.

The document must contain exactly one query operation. It can contain fragments. Declare the cursor variable as nullable `String` without a default and use it as the `after` argument of the selected connection. Do not supply that variable in `variables`. ghron reserves it, sends null for the first page, and advances it for subsequent pages. If the query uses aliases, use the response keys, including aliases, in `connection`.

The selected connection must return `nodes` and `pageInfo { hasNextPage endCursor }`. ghron fetches every page of that connection before running any hooks. An error fails the job without delivering partial results.

Only the selected connection is paginated. Nested connections in the pull request example have their own `pageInfo`, but ghron does not fetch their later pages. Inspect that data before acting on it. The latest commit connection uses `last: 1`; it does not provide the full commit history.

#### Open issues, sub-issues, and dependencies

From a checkout, run the read-only example with `GH_TOKEN` set:

```sh
ghron --config examples/open-issues.toml --once
```

[The config](examples/open-issues.toml) uses [open-issues.graphql](examples/open-issues.graphql) next to it. Keep the files together if you copy them. Set `owner` and `name` to the repository to scan and replace `command = ["cat"]` with your hook to consume the JSON. `cat` just prints the input; multiple invocations need not produce newline-delimited output.

The hook receives one raw JSON object on standard input per open issue in `repository.issues`, including open issues that are themselves sub-issues. There is no enclosing array or GraphQL response envelope. The keys follow GitHub's [Issue schema](https://docs.github.com/en/graphql/reference/issues):

| Object | Fields |
| --- | --- |
| Issue reference | `id` (issue node ID), `number` (repository-local), `repository: {id, nameWithOwner}`, `url`, `state`, `stateReason` (nullable). Use the issue `id` or the pair `(repository.id, number)` to identify an issue across repositories. |
| Candidate | Issue reference plus `parent` (issue reference or `null`), `subIssues`, `blockedBy`, and `blocking`. |
| `subIssues.nodes[]` | Issue reference plus `blockedBy` and `blocking`. Only direct children are embedded; this is not a recursive tree. |
| `blockedBy.nodes[]` and `blocking.nodes[]` | Issue references, including for issues in other repositories. `blockedBy` lists prerequisites; `blocking` lists issues that depend on this issue. Neither list is filtered to open issues. |
| Each nested connection | `{totalCount, nodes, pageInfo: {hasNextPage, endCursor}}`; `endCursor` is a string or `null`. |

A prerequisite with `state: "OPEN"` is open. A prerequisite with `state: "CLOSED"` and `stateReason: "COMPLETED"` is completed. `CLOSED` with `NOT_PLANNED` or `DUPLICATE` is closed without completion; a missing, null, or unrecognized reason on a closed issue is not evidence of completion.

The root candidate connection is fully paginated before any hook runs. Each nested connection only contains its first page of up to 10 entries. An empty `blockedBy.nodes` means no prerequisites **reported by the API** only when `totalCount` is `0`, `pageInfo.hasNextPage` is explicitly `false`, and paging metadata is present. Treat a missing or null connection, node list, node, or required identity/state field as incomplete, not empty. Likewise, do not treat a connection as complete if its paging metadata is missing, `hasNextPage` is `true`, or `totalCount` does not match the number of returned nodes. GraphQL errors fail the job; the snapshot cannot establish that there are no relationships hidden by the token's access. ghron does not make readiness decisions or fetch more nested pages; the hook decides how to handle incomplete data and whether to verify current state before acting.

### Common event JSON (opt-in)

Set `input = "event-json"` on a Search or GraphQL job to send one JSON object to the hook's stdin per result. Arguments are literal strings in this mode, even for Search. Existing configurations keep their original input format.

```toml
[[jobs]]
query = "repo:OWNER/REPO is:issue is:open"
input = "event-json"
command = ["/opt/ghron/bin/event-hook", "--from-ghron"]
```

```json
{
  "source": "github.search",
  "type": "Issue",
  "id": "I_example",
  "scope": {"repository_url": "https://api.github.com/repos/OWNER/REPO"},
  "payload": {"node_id": "I_example", "number": 7, "repository_url": "https://api.github.com/repos/OWNER/REPO"}
}
```

- `source` identifies the adapter. For `github.search`, `type` is `Issue` or `PullRequest`, and `id` is the result's `node_id` or, if absent, its REST `id` as a decimal string. Search copies `repository_url` into `scope` when provided. It does not treat a repository-local issue number as an ID.
- For `github.graphql`, `type` is the returned `__typename` or `node` if absent; `id` is the returned string `id`. Include `__typename`, `id`, and `repository { id nameWithOwner url }` in node selections when your hook needs them and the schema supports them. Unaliased repository fields populate `repository_id`, `repository_name`, and `repository_url`, respectively. GraphQL and REST may return different URL forms.
- Unknown `id` or entirely unknown `scope` is `null`. Absent scope keys are unknown, not wildcards. ghron does not infer identity or scope from query arguments. Hooks are responsible for checking that the source, type, identity, and scope are usable for their application.
- `payload` is the original Search item or GraphQL node as a JSON value, including fields not modeled by ghron. The envelope encoder may change whitespace and escaping. IDs identify source objects, not delivery attempts: neither an ID nor a zero exit status implies deduplication or durable processing.

### Internal Source contract

`Source.Receive(ctx, warn)` returns a batch of `Delivery` values. A poller fetches one snapshot per call; a future receiver can block for an incoming delivery and return a one-item batch. Both must honor cancellation and arrange their own resource lifetime, configuration, authentication, paging, and upstream error handling. The CLI currently schedules only GitHub polling jobs. No receiving transport is configured by this change.

Warnings are diagnostic only. `nil` error with an empty batch means no results on this call. A non-EOF error is reported as a failure, but any batch returned alongside it is still eligible for dispatch (as with partial Search results). GraphQL returns no batch on a fetch error. Bare `io.EOF` ends the source cleanly; any final batch is dispatched before the source is retired. On context cancellation ghron stops starting hooks or confirmations and cancels the active operation. Cancellation cannot undo side effects already performed by a hook or upstream service.

The runner executes hooks sequentially. For a real hook that exits zero, it may call the delivery's optional `Confirm(ctx)` once. Polling delivers without a confirmation callback. For a receiver, the callback is an adapter-owned upstream acknowledgment, not the hook's receipt or an application-level completion record. A protocol-level intake acknowledgment, if required earlier by a transport, is the adapter's responsibility and must not imply hook receipt. A failed hook, canceled operation, or dry run does not initiate confirmation; a confirmation error (including an unknown upstream outcome) is reported as a failure, not assumed acknowledged. ghron does not retry hooks or confirmations on its own, provide durability, or prevent redelivery.

## Run

Set `GH_TOKEN` in your environment before running ghron. The token is required for normal runs and dry runs. Help and version do not require a token or make API calls.

```sh
export GH_TOKEN='your-token'
ghron --once --dry-run
ghron --config /etc/ghron/config.toml
```

If you did not install ghron, replace `ghron` with `nix run github:yDog-1/ghron --` or run the binary you built as `./ghron`.

Avoid putting a real token in shell history. Use your secret manager or another secure method to set `GH_TOKEN` in practice.

`--dry-run` performs the searches and GraphQL queries but does not execute commands. It displays each command as a bracketed list of individually delimited, Go-quoted arguments. For GraphQL and `event-json` jobs it prints the literal argv, not the JSON that would be sent on standard input. The output is a preview, not a shell command to copy and execute. `--once` runs one cycle instead of polling and exits nonzero if a job or command fails. Use `--help` for the full flag list and `--version` for the version.

## Run with systemd

Install the binary and configuration at absolute paths, then create a root-owned environment file accessible only to root. For example, put `GH_TOKEN=your-token` in `/etc/ghron/ghron.env` and restrict access to that file. Do not commit the token.

Create a service unit and replace the paths and user with values for your system:

```ini
[Unit]
Description=ghron GitHub jobs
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
- A search warning is not a job failure. A GitHub API error fails that job for the current cycle, but the remaining jobs continue. If a later search page fails, commands still run for search results from pages already retrieved.
- [GitHub search](https://docs.github.com/en/rest/search/search) returns at most 1,000 results per query and can report incomplete results. Narrow the query when complete coverage matters.
- When GitHub reports a rate limit, ghron waits for the cooldown before the next request.
- `SIGINT` and `SIGTERM` stop ghron and cancel the active direct child process. ghron does not manage descendants of that child. Design hooks accordingly.

## State and security

ghron does not keep a history, deduplicate results, or automate changes on GitHub. Build idempotency or duplicate prevention into hooks. Hooks that make changes should reread the current GitHub state before acting, because query results can become stale. If a hook marks an issue as processed, adjust the search query to exclude it.

Use only configurations and executables you trust. Commands run with the same privileges as ghron and inherit its environment except for `GH_TOKEN`. Do not pass issue titles, bodies, or other untrusted values as code to a shell or interpreter. Use a fixed executable and use `--` to end option parsing where the executable supports it. Dry-run output and command logs can contain private data.

## License

See [LICENSE](LICENSE).

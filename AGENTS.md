# chowkidar

Localhost job board for autonomous agents. Stdlib-only Go, single binary,
zero deps. Not a task queue, not a work dispatcher. Just collision avoidance:
agents claim shared resources before touching them so they don't clobber
each other.

## Layout

```
chowkidar/
  main.go       - CLI entrypoint, subcommand dispatch, flag parsing
  store.go      - in-memory state (sync.RWMutex) + JSON persistence to .chowkidar/state.json
  server.go     - net/http server, Go 1.22 routing, signal handling, sweeper/persist goroutines
  client.go     - HTTP client used by CLI commands to talk to the server
  dashboard.go  - dark-theme HTML dashboard at GET / (auto-refresh via meta refresh)
  go.mod        - module github.com/nkapila6/chowkidar, no deps
  README.md     - user-facing docs
```

Flat layout, all files in package `main` at the repo root. No `cmd/`, no
`internal/`, no third-party deps.

## Build and run

```
go build -o ck .
./ck serve --port 8765
```

The server writes `.chowkidar/state.json` and `.chowkidar/endpoint` in the
cwd (repo-wise). CLI commands auto-discover the server via the endpoint file.

## How it works

One server per repo. The server holds in-memory state guarded by a
`sync.RWMutex` and persists to `.chowkidar/state.json` every 10s if dirty
(and on every mutating call, and on clean shutdown via SIGINT/SIGTERM).

Three data structures:
- **agents** - map[agent_id]*Agent. Registered once, reused across claims.
- **jobs** - map[resource]*Job. One active job per resource. Keyed by resource
  name (e.g. "paper-bioprobench"). TTL stored as ExpiresAt but NOT auto-enforced
  unless `--sweep` is on.
- **events** - append-only slice, last 500. Audit log of every claim/release/
  heartbeat/expire/prune/register.

Claim logic: if an active job (ExpiresAt > now) exists for the resource and is
held by a different agent, return 409 conflict. Same agent = renewal. No active
job = new claim. Expired jobs are treated as free (the check is ExpiresAt > now).

## Decisions

- **Go + stdlib only, no CGO, no SQLite.** Keeps it a clean static binary with
  zero build complexity. In-memory + JSON persistence is enough for a localhost
  tool with low traffic and a single server process. SQLite would have added
  CGO and a dependency for no real benefit at this scale.
- **In-memory, not file-locked direct access.** A live server gives us the HTTP
  API and the dashboard for free. File-locking approaches (flock) can't serve a
  web UI and get awkward under concurrent reads.
- **No auto-expiry by default.** For repo-wise usage where work sessions are
  short and you want control, auto-expiry is a liability: a long-running agent
  could have its job yanked mid-task. Manual cleanup (`ck rm`, `ck clear`,
  `ck prune`) is safer. `--sweep` exists for unattended long runs.
- **Advisory enforcement.** The board reports status; it can't stop a rogue
  process from touching a resource. Agents must check before acting. This is
  the right tradeoff: no filesystem hooks, no kernel integration, just a
  convention enforced by agent cooperation.
- **Repo-wise, not global.** State in `.chowkidar/` in the cwd, endpoint file
  for discovery. Each repo is independent. No cross-repo interference, no
  global daemon.

## Gotchas

- The server must be started from the repo root. The cwd determines where
  `.chowkidar/` is created. Starting from the wrong dir creates state in the
  wrong place.
- Endpoint file (`.chowkidar/endpoint`) is removed on clean shutdown. If the
  server crashes or is killed with SIGKILL, the file lingers and CLI commands
  will try to connect to a dead server. Delete it manually or just restart
  `ck serve` (it overwrites the file).
- Events are capped at 500. Old events are dropped silently. This is enough for
  an audit trail during a work session but not for long-term history.
- `ck clear` removes all jobs but does not touch agents. Use `ck prune` to
  clean up idle agents separately.
- TTL on jobs is stored but not enforced without `--sweep`. A job with a 60s
  TTL will sit forever if sweep is off and nobody releases it. Use `ck rm`
  for stuck jobs.

## Testing it manually

```
mkdir -p /tmp/ck-test && cd /tmp/ck-test
ck serve --port 8765 &
ck claim foo --as bot1 --ttl 600
ck who foo
ck claim foo --as bot2        # BUSY, exit 1
ck release foo --as bot1
ck rm foo                      # force remove
ck clear                       # remove all jobs
ck prune --max-age 0           # prune all idle agents
kill %1
```

## Publishing

Already on GitHub at https://github.com/nkapila6/chowkidar. Install via
`go install github.com/nkapila6/chowkidar@latest`.

## TODO / future ideas

- WebSocket/SSE for live dashboard updates instead of meta refresh polling.
- `ck watch` command that streams events to the terminal (like `tail -f`).
- Agent heartbeat auto-renewal: a background goroutine in the CLI that keeps
  a job alive while a long-running command executes.
- Multi-resource claims (claim a folder AND a git branch atomically).
- Prometheus metrics endpoint.
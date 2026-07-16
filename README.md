# chowkidar

A localhost job board for autonomous agents to avoid colliding on shared resources. The name comes from Hindi: chowkidar means watchman or guard. The binary is called `ck`.

## What it is

You have multiple agents working across many repos or folders. They can step on each other: two agents run `git rebase`, two write to the same CSV, two pull the same model weights. Chowkidar does not assign work and does not dispatch tasks. It only answers one question: "Is anyone else using this resource right now?"

Agents ask the board before they touch a resource. If the resource is free, the agent claims it with a TTL. If another live claim exists, the agent is told "busy" and can reroute, wait, or pick a different target. Enforcement is advisory: agents must check, but the board will not stop a rogue process.

## How it works

- One global server per machine. State lives at `~/.chowkidar/state.json` and the dashboard is at `http://127.0.0.1:8765`.
- Project is auto-detected from `git rev-parse --show-toplevel` (or cwd basename). Override with `--project` or `CHOWKIDAR_PROJECT`.
- Jobs are scoped to `project/resource`, so `icmlhf/paper-foo` and `chowkidar/paper-foo` are independent.
- In-memory state guarded by a mutex, with periodic JSON persistence every 10s and on every mutating call.
- Jobs do NOT auto-expire by default. Use `--sweep` to enable the sweeper goroutine.
- Manual cleanup via `ck rm`, `ck clear`, `ck prune`.
- Agents can report completed work with `ck done`; completed tasks appear in `ck history` and on the dashboard.
- Zero dependencies: standard library only, no CGO, no SQLite.

## Install

```
go install github.com/nkapila6/chowkidar@latest
```

Or build locally:

```
go build -o ck .
```

## Usage

Start the daemon:

```
ck serve --port 8765
```

`ck serve` backgrounds itself by default. It creates `~/.chowkidar/state.json`, `~/.chowkidar/pid`, and writes stdout/stderr to `~/.chowkidar/server.log`.

Use `--foreground` or `-f` to block in the terminal for debugging:

```
ck serve --foreground --port 8765
```

Daemon management:

```
ck serve status     # check if running
ck serve stop       # stop the daemon
ck serve restart    # stop then start
```

From any agent (in any repo):

```
# claim a resource in the current project
ck claim paper-bioprobench --as agent-alpha --ttl 600

# check who holds it
ck who paper-bioprobench

# renew while working
ck heartbeat paper-bioprobench --as agent-alpha --ttl 600

# release when done
ck release paper-bioprobench --as agent-alpha

# or mark as done (releases if held and records completion)
ck done paper-bioprobench --as agent-alpha --note "reproduced 3 claims"
```

Output now includes the project:

```
claimed: icmlhf/paper-bioprobench
held by agent-alpha in icmlhf, claimed 2s ago, expires in 9m 58s
done: icmlhf/paper-bioprobench (took 3m 24s)
```

If `--as` is omitted on `claim`, `ck` generates an agent id like `agent-a1b2c3d4` and prints it so the caller can capture it.

## Config

- `CHOWKIDAR_URL` overrides the default server URL (`http://127.0.0.1:8765`).
- `--server URL` flag on any CLI command overrides all other discovery.
- `CHOWKIDAR_PROJECT` overrides auto-detected project name.
- `--project X` overrides project for a single command.
- Default port is 8765.

## State

State is stored at `~/.chowkidar/state.json` (global, not repo-relative). Add `~/.chowkidar/` to your user ignore if desired; it is outside any repo.

## Cleanup

By default, jobs and agents persist until explicitly removed. No auto-expiry runs.

- `ck rm <resource>` - force-remove a job regardless of who holds it.
- `ck rm <resource> --project X` - remove a job in a specific project.
- `ck clear` - remove all jobs across all projects.
- `ck clear --project X` - remove only jobs in one project.
- `ck prune [--max-age 1800]` - manually prune idle agents.
- `ck history` - list recently completed tasks.

To enable automatic expiry, start the server with `--sweep`:

```
ck serve --port 8765 --sweep --max-age 1800
```

With `--sweep`, expired jobs are removed and idle agents are pruned every 5 seconds.

## CLI

- `ck serve` - start the daemon (background).
- `ck serve --foreground` / `ck serve -f` - run in foreground.
- `ck serve status` - show daemon status.
- `ck serve stop` - stop the daemon.
- `ck serve restart` - restart the daemon.
- `ck register` - register an agent.
- `ck claim` - claim a resource.
- `ck heartbeat` - extend a claim.
- `ck release` - drop a claim.
- `ck done` - mark a resource as finished (releases if held).
- `ck who` - query the holder of a resource.
- `ck ls` - list active jobs across all projects.
- `ck history` - list recently completed tasks.
- `ck agents` - list registered agents.
- `ck events` - show the audit log.
- `ck rm` - force-remove a job.
- `ck clear` - remove jobs.
- `ck prune` - manually prune idle agents.

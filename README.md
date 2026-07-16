# chowkidar

A localhost job board for autonomous agents to avoid colliding on shared resources. The name comes from Hindi: chowkidar means watchman or guard. The binary is called `ck`.

## What it is

You have multiple agents working on the same repo or the same folder. They can step on each other: two agents run `git rebase`, two write to the same CSV, two pull the same model weights. Chowkidar does not assign work and does not dispatch tasks. It only answers one question: "Is anyone else using this resource right now?"

Agents ask the board before they touch a resource. If the resource is free, the agent claims it with a TTL. If another live claim exists, the agent is told "busy" and can reroute, wait, or pick a different target. Enforcement is advisory: agents must check, but the board will not stop a rogue process.

## How it works

- One server per repo, started from the repo root.
- In-memory state guarded by a mutex, with periodic JSON persistence to `.chowkidar/state.json` in the current working directory.
- Jobs do NOT auto-expire by default. Use `--sweep` to enable the sweeper goroutine.
- Manual cleanup via `ck rm`, `ck clear`, `ck prune`.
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

Start the server from your repo root:

```
ck serve --port 8765
```

This creates `.chowkidar/state.json` and `.chowkidar/endpoint` in the current directory. The endpoint file lets CLI commands auto-discover the server URL.

From any agent (in the same directory):

```
# claim a resource
ck claim paper-bioprobench --as agent-alpha --ttl 600

# check who holds it
ck who paper-bioprobench

# renew while working
ck heartbeat paper-bioprobench --as agent-alpha --ttl 600

# release when done
ck release paper-bioprobench --as agent-alpha
```

If `--as` is omitted on `claim`, `ck` generates an agent id like `agent-a1b2c3d4` and prints it so the caller can capture it.

## Config

- `CHOWKIDAR_URL` overrides the default server URL.
- `--server URL` flag on any CLI command overrides all other discovery.
- `.chowkidar/endpoint` file in the cwd is auto-discovered (written by `serve`, removed on clean shutdown).
- Default port is 8765.

## State

State is stored at `.chowkidar/state.json` relative to where the server was started (repo-wise, not global). Add `.chowkidar/` to your project's `.gitignore`.

## Cleanup

By default, jobs and agents persist until explicitly removed. No auto-expiry runs.

- `ck rm <resource>` - force-remove a job regardless of who holds it.
- `ck clear` - remove all jobs.
- `ck prune [--max-age 1800]` - manually prune idle agents.

To enable automatic expiry, start the server with `--sweep`:

```
ck serve --port 8765 --sweep --max-age 1800
```

With `--sweep`, expired jobs are removed and idle agents are pruned every 5 seconds.

## CLI

- `ck serve` - run the server.
- `ck register` - register an agent.
- `ck claim` - claim a resource.
- `ck heartbeat` - extend a claim.
- `ck release` - drop a claim.
- `ck who` - query the holder of a resource.
- `ck ls` - list active jobs.
- `ck agents` - list registered agents.
- `ck events` - show the audit log.
- `ck rm` - force-remove a job.
- `ck clear` - remove all jobs.
- `ck prune` - manually prune idle agents.

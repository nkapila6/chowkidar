# chowkidar

A localhost job board for autonomous agents to avoid colliding on shared resources. The name comes from Hindi: chowkidar means watchman or guard. The binary is called `ck`.

## What it is

You have multiple agents working on the same repo or the same folder. They can step on each other: two agents run `git rebase`, two write to the same CSV, two pull the same model weights. Chowkidar does not assign work and does not dispatch tasks. It only answers one question: "Is anyone else using this resource right now?"

Agents ask the board before they touch a resource. If the resource is free, the agent claims it with a TTL. If another live claim exists, the agent is told "busy" and can reroute, wait, or pick a different target. Enforcement is advisory: agents must check, but the board will not stop a rogue process.

## How it works

- Single long-running HTTP server on `127.0.0.1:8765`.
- In-memory state guarded by a mutex, with periodic JSON persistence to `~/.chowkidar/state.json`.
- Jobs auto-expire via a sweeper goroutine; heartbeats extend TTL.
- Idle agents are pruned after 30 min (configurable via `--max-age` on serve).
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

Start the server:

```
ck serve --port 8765
```

From any agent:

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
- State lives at `~/.chowkidar/state.json`.
- Default port is 8765.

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

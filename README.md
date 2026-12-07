# mima

The Mimamori agent: links a machine to [Mimamori](https://mimamori.dev) and runs as the hook of
Claude Code and Cursor, so a team sees which agents are working, done or waiting for someone.

## What it sends

Metadata only, never content. Each event holds: an event id, the time, the tool (`claude-code` or
`cursor`), the session id, the project folder's **name** (not its path), the kind of event, and the
name of the tool the agent uses (`Edit`, `Bash`…) without its input.

Never sent: prompts, agent replies, file content, shell commands, file paths. The tests enforce it:
every fixture hides content in strings containing `SECRET`, and none may reach an event
(`internal/event/event_test.go`).

## Install

```sh
curl -fsSL https://mimamori.dev/install | sh          # macOS, Linux
irm https://mimamori.dev/install.ps1 | iex             # Windows (PowerShell)
```

Then `mima login` and `mima install`.

`mima login` opens a page where you approve this machine for your team. It sends the machine's short
hostname (or the name given with `--name`) and its OS, once; the token it gets back is kept in
`~/.mimamori/credentials.json`, readable by you only. `--api <url>` (or `MIMA_API`) points it at
another Mimamori, such as a staging one. `mima status` checks the link.

## Develop

```sh
go vet ./... && go test ./...
```

This folder is developed inside the private Mimamori monorepo and mirrored here on each change.
The contract fixtures in `testdata/contract/` are shared with the server's schema.

## License

[FSL-1.1-ALv2](LICENSE.md): free to read, use and modify, except for a competing product. Each
version becomes Apache 2.0 two years after its release.

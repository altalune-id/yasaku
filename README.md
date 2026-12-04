<div align="center">

<img src="internal/web/static/yasaku-mark-16.svg" width="72" alt="Yasaku logo">

# Yasaku

[![CI](https://github.com/altalune-id/yasaku/actions/workflows/ci.yml/badge.svg)](https://github.com/altalune-id/yasaku/actions/workflows/ci.yml)
[![CodeQL](https://github.com/altalune-id/yasaku/actions/workflows/codeql.yml/badge.svg)](https://github.com/altalune-id/yasaku/actions/workflows/codeql.yml)
[![Release](https://img.shields.io/github/v/release/altalune-id/yasaku?sort=semver)](https://github.com/altalune-id/yasaku/releases/latest)
[![Image](https://img.shields.io/badge/image-ghcr.io%2Faltalune--id%2Fyasaku-2496ED?logo=docker&logoColor=white)](https://github.com/altalune-id/yasaku/pkgs/container/yasaku)
[![Go](https://img.shields.io/github/go-mod/go-version/altalune-id/yasaku)](go.mod)
[![License](https://img.shields.io/github/license/altalune-id/yasaku)](LICENSE)

Personal cashflow tracking that closes the books on your payday, not the calendar month.

[Website](https://altalune.id/yasaku) · [Releases](https://github.com/altalune-id/yasaku/releases) · [Docs](docs/README.md)

</div>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/screenshot-dark.png">
  <img alt="Yasaku Reports page: spending by category and the month’s net" src="docs/assets/screenshot-light.png">
</picture>

## Features

- **Wallets and transactions**: income, expenses and transfers across your accounts.
- **Payday periods**: close the books ("tutup buku") on your own cycle, then read the period report.
- **Projects**: one account keeps several separate ledgers.
- **Your AI**: an MCP server lets Claude, ChatGPT or any MCP client record and report for you.
- **API and CLI**: a Connect-RPC API with scoped API keys, and the `yasaku` CLI.
- **Google Sheets mirror**: optional one-way sync through [OpenSheet](https://github.com/altalune-id/opensheet).

## Quick start

Needs Docker with Compose v2 and `openssl`.

```bash
mkdir -p yasaku && cd yasaku
curl -fsSLO https://github.com/altalune-id/yasaku/releases/latest/download/compose.yaml
test -e .env || {
  curl -fsSL -o .env https://github.com/altalune-id/yasaku/releases/latest/download/compose.env.example
  echo "YASAKU_HTTP_STATE_SECRET=$(openssl rand -hex 32)" >> .env
  echo "YASAKU_SECURITY_ENCRYPTION_KEY=$(openssl rand -hex 32)" >> .env
}
```

Open `.env`, set `YASAKU_GENESIS_EMAIL` and `YASAKU_GENESIS_PASSWORD`, then start it:

```bash
docker compose up -d
```

Open the one-time setup link it prints, and create the admin with the same email and password as
in `.env`:

```bash
docker compose logs yasaku | grep -o 'http[^"]*onboard?token=[^"]*'
```

After that, sign in at <http://localhost:5150>. Keep `.env` safe: the
encryption key in it must never change. Yasaku listens on localhost only; to reach it from other
machines, put an HTTPS reverse proxy in front and set `YASAKU_HTTP_BASE_URL`.

### Set up with an AI agent

Paste this into Claude Code, Codex, Cursor or another coding agent:

```text
Set up Yasaku on this machine with Docker Compose.
Fetch and follow https://github.com/altalune-id/yasaku/releases/latest/download/install-with-ai.md
Ask me before installing software, changing ports or writing files outside ./yasaku.
Generate the secrets locally, never print them, and never overwrite an existing .env.
Finish by showing `docker compose ps`, the health check result and the URL to open.
```

## Use with an AI agent (MCP)

Yasaku serves its tools over the Model Context Protocol in two ways.

**HTTP, with an API key.** Set `YASAKU_MCP_ENABLED=true` and restart. In the console, mint an API
key with `yasaku:read`, or `yasaku:read` and `yasaku:write` for an agent that records entries. Keep
the key in an environment variable, such as `YASAKU_MCP_KEY`, and never on a command line: a shell
expands `--header "Authorization: Bearer $KEY"` and the agent stores the literal key in its config.
In `.mcp.json` the agent expands the variable when it connects:

```json
{
  "mcpServers": {
    "yasaku": {
      "type": "http",
      "url": "http://localhost:5150/mcp",
      "headers": { "Authorization": "Bearer ${YASAKU_MCP_KEY}" }
    }
  }
}
```

Without `YASAKU_TOKENS_ISSUER`, `/mcp` accepts API keys only. To use it from another machine, put
the HTTPS reverse proxy from Quick start in front and use its URL: a key sent over plain HTTP can
be read on the wire. Behind the proxy `YASAKU_HTTP_BASE_URL` is required: without it `/mcp` answers
403 to the proxy's `Host`.

**Stdio, inside the container.** No key and no `YASAKU_MCP_ENABLED` needed:

```bash
docker compose exec -T yasaku /yasaku mcp
```

`-T` is required: a TTY corrupts the JSON-RPC stream. Add `--org <slug>` when there are several
orgs, and `--project <slug>` to pin a project. With the one-container run, use
`docker exec -i yasaku /yasaku mcp`. With the binary, run `yasaku mcp` with the same environment as
`serve`.

Stdio acts as the org's system principal and serves setup tools only: projects, wallets,
categories, periods and reports. Record transactions and close periods over HTTP with a key.

Anything the agent runs puts its output into the model's context, including any secret it prints.

## Other ways to run

**Docker, one container (SQLite).** For a quick try. Data lives in the `yasaku-data` volume.

```bash
printf 'YASAKU_GENESIS_EMAIL=%s\nYASAKU_GENESIS_PASSWORD=%s\nYASAKU_HTTP_STATE_SECRET=%s\nYASAKU_SECURITY_ENCRYPTION_KEY=%s\n' \
  you@example.com change-me "$(openssl rand -hex 32)" "$(openssl rand -hex 32)" > yasaku.env
docker run -d --name yasaku -p 127.0.0.1:5150:5150 --env-file yasaku.env \
  -v yasaku-data:/home/nonroot ghcr.io/altalune-id/yasaku:latest
```

**Binary.** Download the archive for your OS (Linux or macOS, amd64 or arm64) from
[Releases](https://github.com/altalune-id/yasaku/releases/latest), then:

```bash
tar xzf yasaku_*.tar.gz
export YASAKU_GENESIS_EMAIL=you@example.com YASAKU_GENESIS_PASSWORD=change-me
export YASAKU_HTTP_STATE_SECRET=$(openssl rand -hex 32) YASAKU_SECURITY_ENCRYPTION_KEY=$(openssl rand -hex 32)
./yasaku serve
```

Data goes to SQLite at `~/.yasaku/yasaku.db`. Save both secrets: a new encryption key cannot read
data sealed with the old one. To check a download, see
[verify a release](docs/deployment/README.md#verify-a-release).

**From source.** Needs Go (version in [`go.mod`](go.mod)).

```bash
git clone https://github.com/altalune-id/yasaku && cd yasaku
make build && ./bin/yasaku serve
```

## Upgrade

Set `YASAKU_VERSION` in `.env` to `latest`, a minor line (`0.1`) or an exact release (`0.1.0`),
then:

```bash
docker compose pull && docker compose up -d
```

Migrations run on start. Back up the `postgres` volume first. Before 1.0, a release may change
config: read the [release notes](https://github.com/altalune-id/yasaku/releases).

## Configuration

Add any setting to `.env`, then run `docker compose up -d` again.

| Setting                    | Keys                                                                       |
| -------------------------- | -------------------------------------------------------------------------- |
| Image tag                  | `YASAKU_VERSION`                                                           |
| Host address and port      | `YASAKU_PORT` (default `127.0.0.1:5150`)                                   |
| Public URL behind a proxy  | `YASAKU_HTTP_BASE_URL`                                                     |
| Real email                 | `YASAKU_MAIL_DRIVER=smtp` and `YASAKU_MAIL_SMTP_*`                         |
| Sign-in and invites (OIDC) | `YASAKU_OIDC_ISSUER`, `YASAKU_OIDC_CLIENT_ID`, `YASAKU_OIDC_CLIENT_SECRET` |

Without OIDC only the first admin signs in, and invites stay off. The compose stack connects to
its own Postgres as superuser with row-level security off, so tenant isolation rests on the app's
checks; a shared instance should use the role setup in [deployment](docs/deployment/README.md#postgres). Every key, its default and when
it is safe to change: [config](docs/config/README.md). Production, Postgres roles and backups:
[deployment](docs/deployment/README.md) and [Yasaku deployment](docs/deployment/yasaku.md).

## Contributing

Dev setup, tests, layout and releases: [CONTRIBUTING.md](CONTRIBUTING.md). Rules for AI coding
agents: [AGENTS.md](AGENTS.md).

## License

[Apache 2.0](LICENSE)

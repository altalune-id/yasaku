# Contributing to yasaku

## Workflow

1. Write a failing test that names the behavior.
2. Make it pass with the minimum code.
3. Run `make check` (fmt + vet + templ-normalize + race tests).
4. Refactor with all tests green.

Coverage floor: aggregate ≥ 90%, service ≥ 85%. No CI job enforces the
number; reviewers do. Exported root packages (`httpclient/`,
`logger/`, `mailer/`, `mcp/`, `nanoid/`, `reqid/`, `scheduler/`,
`telemetry/`, `worker/`) get rich table-driven tests — they are copied
verbatim into forks, so signature changes here are expensive to propagate.

## Commits

- Reviewer commits, not authors. The executing agent (or human) prepares
  changes; the reviewer inspects `git status && git diff` before committing.
- Every commit MUST be GPG- or SSH-signed. `pre-push` runs `git verify-commit`
  over the outgoing range, but the durable gate is branch protection on `main`
  — `--no-verify` bypasses the hook, not the gate. The rest of what the hooks
  run is in [`.husky/README.md`](.husky/README.md).
- `pre-push` tests only the packages changed against `origin/main`; CI runs the
  full suite and is the gate for it. `PREPUSH_FULL=1 git push` runs every test.
- Wrap errors with context: `fmt.Errorf("boot: migrate: %w", err)`.
- Assert with `errors.Is` for sentinels, `errors.AsType[T]` for typed errors.

## Testing

```bash
make test               # unit (fast, no external deps)
make test-race          # unit + -race (also run by `make check`)
make test-cover         # unit + coverage summary
make test-integration   # integration (ephemeral PG via testcontainers, or TEST_PG_DSN)
make test-all           # both
```

Integration tests carry `//go:build integration`, so `go test ./...` never
touches them. Bare `make test-integration` spins ephemeral Postgres through
`pgtest.New(t)` and needs a container runtime socket; set `TEST_PG_DSN` to
reuse a running cluster instead, which is faster. Every package that calls
`pgtest.New` has a `main_integration_test.go` with
`func TestMain(m *testing.M) { pgtest.Main(m) }`: it removes the package's one
Postgres container when the test binary exits, and `pgtest.New` fails without it.

```bash
TEST_PG_DSN='postgres://yasaku:yasaku@localhost:5432/yasaku_test?sslmode=disable' \
    make test-integration
```

Integration tests live beside their unit counterparts
(`postgres_integration_test.go` next to `postgres.go`); the full per-module
file set is [`modules`](docs/modules/README.md).

## Local dev

```bash
make build
YASAKU_GENESIS_EMAIL=admin@local YASAKU_GENESIS_PASSWORD=change-me ./bin/yasaku serve
make compose-up   # Postgres + Mailpit + NATS + yasaku from compose.dev.yaml
```

yasaku is at `http://127.0.0.1:5150/login`; Mailpit at `http://127.0.0.1:8025`. `make help` lists
every target. `compose.yaml` and `compose.env.example` are the self-hosting stack in the README, not the
dev stack: keep them working with the quick start (`internal/platform/config/compose_test.go` and
the CI `compose-quickstart` job check them).

## Layout

```
yasaku/
├── api/                # buf-managed proto sources, incl. the (mcp.v1.tool) annotation
├── cmd/yasaku/         # main package
├── cmd/…               # build-time tools: protoc-gen-mcp, comment-lint, i18n-lint, gen-config-example, gen-tenant-tables
├── docs/               # architecture, surfaces, scopes, MCP, configuration, deployment, CLI contract
├── gen/                # generated proto (do not edit)
├── internal/           # boot, cli, surfaces, platform, and the domain modules
├── civil/, money/, opensheet/   # yasaku-only exported roots
├── httpclient/, logger/, mailer/, mcp/, nanoid/, reqid/, scheduler/, telemetry/, worker/   # exported roots
├── schema/             # embedded goose migrations + RLS guard
├── scripts/            # vendoring, templ normalization, DB provisioning, smoke checks
└── version/            # build-time version info
```

Exported packages are safe for other Go projects to import. Before 1.0.0 a minor release may
break them; pin exact versions. Everything under `internal/` is private.

## Releasing

Two workflows publish:

- `.github/workflows/dev.yml`: every push to `main` builds a multi-arch image from `Dockerfile`
  and pushes `:edge` and `:<short-sha>` to GHCR.
- `.github/workflows/release.yml`: a `v*.*.*` tag runs GoReleaser. It builds linux and darwin
  binaries for amd64 and arm64, tar.gz archives, `checksums.txt` with a cosign bundle, SBOMs and a
  provenance attestation. It builds the image from those binaries (`Dockerfile.release`), pushes
  `:<version>`, `:<major>.<minor>` and `:latest`, signs it, and attaches `compose.yaml` and
  `compose.env.example` to the GitHub release.

CI runs `goreleaser check` and a snapshot release on every PR.

Releases come from release-please (`.github/workflows/release-please.yml`,
`release-please-config.json`, `.release-please-manifest.json`):

1. Every push to `main` or a `release/*` branch updates one release PR, "chore(<branch>): release
   X.Y.Z". It holds the next version from the Conventional Commits since the last release
   (`fix` gives a patch; `feat` and breaking changes give a minor before 1.0), the
   `CHANGELOG.md` entry, and the bumps of `version/VERSION` and `package.json`.
2. Merging that PR releases. release-please, as the `altalune-release` GitHub App, creates the
   tag `vX.Y.Z` and a draft release with the changelog.
3. The tag runs `release.yml`. GoReleaser fills the draft and publishes it. The
   `compose.env.example` it attaches pins `YASAKU_VERSION` to the release's minor line; the copy in
   the repository says `latest`.

Before merging a release PR:

```bash
go mod tidy -diff && go vet ./... && go test -race ./...
go run golang.org/x/vuln/cmd/govulncheck@latest ./...
```

To force a version, put `Release-As: X.Y.Z` in a commit body on the target branch. A
hand-pushed `vX.Y.Z` tag still releases, without the release PR's changelog.

Only the newest release line moves `:latest`, marks the GitHub release as latest, and deploys.
A fix for an older line goes to a `release/X.Y` branch cut from its last tag; release-please opens
that branch's own release PR.

Prereleases (`v0.2.0-rc.1`) are marked by `prerelease: auto` and get no `:latest` or
`:<major>.<minor>` tag. Never re-tag or delete a published version: the module proxy keeps the
original. Ship a fix in a new version with a `retract` directive in `go.mod`.

### Deploy

After a release of the newest line (not a prerelease), the `deploy` job in `release.yml` points
the running service at `:<version>`. It runs in the GitHub environment `prod` and does nothing
until that environment sets `DEPLOY_TARGET`. `scripts/deploy/deploy.sh <service> <image:tag>` runs the matching adapter, so it
also works by hand.

| `DEPLOY_TARGET` | Environment variables                                         | Environment secrets |
| --------------- | ------------------------------------------------------------- | ------------------- |
| `railway`       | `DEPLOY_SERVICE` (optional, default the app name)             | `RAILWAY_TOKEN`     |
| `ecs`           | `AWS_ROLE_ARN`, `AWS_REGION`, `ECS_CLUSTER`, `DEPLOY_SERVICE` | none                |

`RAILWAY_TOKEN` is a Railway project token for the target project and environment. The ECS role
trusts GitHub OIDC for this repository and may describe and update the service and register task
definitions. The deploy changes only the image: variables and secrets stay with the platform.
Another stage, such as `dev` following `main`, is a second job with its own GitHub environment.

## Adding a domain module

A new bounded context under `internal/<name>/`. The file set, tenant scoping,
migrations, error codes and boot wiring are all in
[`modules`](docs/modules/README.md) — follow its checklist.
Write the failing `service_test.go` against the fake before the store exists;
the template doc describes the shape, not the order.

## Adding a platform primitive

A cross-cutting capability, in a root package or under `internal/platform/`.
Shape, import boundary and Kernel wiring are in
[`platform`](docs/platform/README.md).
A root package is copied verbatim into every fork, so land its contract test
first — a signature change after the fact is expensive to propagate.

## Style

- `gofmt -w` before commit.
- One package per directory. No `pkg/` hierarchy.
- 1-line godoc on exported symbols, starting with the symbol name.
- No `TODO(name):` — link an issue.
- No mocks (`sqlmock`, `gomock`, `testify/mock`). Fakes are hand-written.

## Version policy

Pre-1.0: any minor version may break. Pin exact versions. v1.0.0 freezes
the exported surface and the CLI contract in
[`cli`](docs/cli/README.md) plus the error codes in
`internal/apperror/codes.go`.

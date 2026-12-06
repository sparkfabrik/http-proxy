# AGENTS.md

Guidance for agentic coding agents working in this repository.

> `CLAUDE.md` is a symlink to this file. Both Claude Code and other agentic
> harnesses read the same content — edit `AGENTS.md` only.

> **Using this proxy in another project?** A dedicated `spark-http-proxy` agent
> skill covers exposing containers, certificates, DNS, and troubleshooting:
> [sparkfabrik/sf-agents-harness → skills/system/spark-http-proxy](https://github.com/sparkfabrik/sf-agents-harness/tree/main/skills/system/spark-http-proxy).
> This `AGENTS.md` is for working **on** the proxy's own source; the skill is for
> **using** the proxy from a consumer project.

## Repository Overview

Spark HTTP Proxy is a local development reverse proxy built on Traefik. It consists of:

- **`bin/spark-http-proxy`** — Bash CLI wrapper (the user-facing tool)
- **`cmd/`** — Go binaries: `dns-server`, `dinghy-layer`, `join-networks`, `peers`
- **`pkg/`** — Shared Go packages (`config`, `logger`, `service`, `utils`)
- **`build/`** — Dockerfiles for each service (traefik, prometheus, grafana, services)
- **`bin/compose.yml`** — Production compose (GHCR pre-built images)
- **`compose.yml`** — Development compose (builds from source)
- **`test/`** — Docker-based integration tests (`test.sh`); unit tests live
  beside the code in `cmd/` and `pkg/`

## Architecture: the big picture

The novel part is not Traefik itself but the four sidecar Go binaries that feed
and surround it. Understanding their interaction requires reading across `cmd/`,
`pkg/`, `compose.yml`, and `build/traefik/`.

### The five runtime services (see `compose.yml`)

1. **`traefik`** (container name `http-proxy`) — the actual proxy. Runs with
   `exposedByDefault: false` (`build/traefik/traefik.yml`), so it ignores every
   container unless explicitly opted in via `traefik.*` labels or a generated
   dynamic-config file. Ports 80/443 public, 30000→8080 dashboard.
2. **`dinghy_layer`** (`cmd/dinghy-layer`) — the compatibility translator.
   Watches Docker events, reads `VIRTUAL_HOST`/`VIRTUAL_PORT`/`VIRTUAL_PATH`
   env vars on containers, and **writes Traefik dynamic YAML config files** into
   the shared `traefik_dynamic` volume. This is how nginx-proxy/jwilder-style
   containers work without native Traefik labels. `VIRTUAL_PATH` mounts a
   container under a path of its `VIRTUAL_HOST`, so two containers can share one
   domain; those routers carry an explicit `priority` while host-only routers
   deliberately do not, keeping their existing rule-length ordering untouched.
3. **`join_networks`** (`cmd/join-networks`) — the connectivity glue. Traefik
   can only route to containers on networks it has joined. This watches Docker
   events and **connects the `http-proxy` container to any Docker network that
   holds a manageable container**. Without it, routes resolve but traffic can't
   reach the backend. See `docs/network-joining-flow.md`.
4. **`tailscale_peers`** (`cmd/peers`) runs `peers serve` behind the `tailscale` Compose profile. Either VPN can enable it. It reads Tailscale ownership or matches NetBird status against a device snapshot, then asks trusted peers for their routes and writes `tailscale-peer-*.yaml` into `traefik_dynamic`.
5. **`dns`** (`cmd/dns-server`) — built on `github.com/miekg/dns`. Resolves
   configured TLDs/domains (default `*.loc`) to `127.0.0.1` so no `/etc/hosts`
   editing is needed. Optionally forwards non-matching queries upstream.
   Listens on UDP+TCP 19322.

### The dynamic-config data flow (the key mechanism)

```
container with VIRTUAL_HOST  ─┐
                              ├─► dinghy_layer ──writes──► traefik_dynamic volume ──watched by──► traefik ──routes──► container
container with traefik.* labels ─────────────────────────(read directly by Docker provider)──────►
                              join_networks ──connects http-proxy to the container's network──►
```

Two independent paths produce Traefik routes: native `traefik.*` labels (read
directly by Traefik's Docker provider) and `VIRTUAL_HOST` env vars (translated
by `dinghy_layer` into files). Both require `join_networks` to have bridged the
network first.

Peer discovery writes to the same volume and Traefik reads it through the same file provider. See [Peer routing](README.md#peer-routing) for the discovery flow.

### Shared Go packages (`pkg/`)

- **`pkg/config`** — env-var loading (`config.go`, all `HTTP_PROXY_DNS_*` vars
  with defaults) **and** the Traefik dynamic-config YAML structs (`traefik.go`:
  `TraefikConfig`/`Router`/`Service`/`TLSConfig`). `dinghy_layer` marshals these
  structs to produce the files Traefik watches.
- **`pkg/service`** — `docker_event_service.go`: the shared Docker-event-watching
  loop (`EventHandler` interface, `RunWithSignalHandling`). Both `dinghy_layer`
  and `join_networks` are `EventHandler` implementations on top of this. Performs
  an initial full scan, then streams events with signal-based graceful shutdown.
- **`pkg/tailscale`** reads socket or file status and applies the same-user filter.
- **`pkg/netbird`** reads host-written status and the device snapshot, then matches candidates by DNS name, IPv4 address and management URL.
- **`pkg/netbirdlogin`** runs device authorization and writes a verified ownership snapshot.
- **`pkg/traefikapi`** checks declarations and reads host-constrained rules.
- **`pkg/statefile`** publishes host-owned state files and hands back root-owned regular files on startup.
- **`pkg/logger`**, **`pkg/utils`** — leveled logging (`LOG_LEVEL`) and helpers.

All four binaries build from the **same `build/Dockerfile`** (multi-stage) and
are selected at runtime by their `command:` in compose.

### Configuration surface

Runtime behaviour is driven by env vars (mostly `HTTP_PROXY_DNS_*` and
`LOG_LEVEL`), defaulted in `pkg/config/config.go` and wired through
`compose.yml`. Per-container routing is driven by
`VIRTUAL_HOST`/`VIRTUAL_PORT`/`VIRTUAL_PATH` or `traefik.*` labels. When adding
an env var, update `pkg/config/config.go`, `compose.yml`, `README.md`, and
`examples/applications.yml` together.

Note that **any** `traefik.` label on a container makes `dinghy_layer` skip it
entirely, `VIRTUAL_HOST` included. That is intentional (native labels win) but
easy to trip over by adding a middleware label alone, so the layer now warns
when it happens.

## Peer routing

The `peers serve` binary runs one discovery cycle over both optional networks. Compose retains the `tailscale_peers` service name and `tailscale` profile. Each network supplies candidates through its trust check. Declaration, route validation, hostname ownership, reconciliation and reporting are shared.

**The ownership checks define who may be contacted.** `pkg/tailscale.Status.Peers` accepts online peers whose `UserID` matches `Self.UserID`. It reads no environment. Socket and file sources feed the same filter. NetBird accepts a peer only when its status FQDN and IPv4 match the snapshot and the management URLs agree. The snapshot name comes from the management API's `dns_label`, with a case-insensitive comparison and an optional final dot. Missing, stale, malformed or hidden status fails the appropriate network's source check. An empty peer list is a valid result.

**The NetBird snapshot is a trust input.** `peers login netbird` writes it as the host user after confirming that the signed-in user owns the local NetBird device. Login uses HTTPS device authorization. The access token goes only to the management origin, and tokens are discarded after login. The snapshot has no expiry. Its age, changed addresses, absent devices and newer snapshots on adopted peers produce warnings. The unreferenced snapshot middleware publishes only the creation timestamp.

**Overlap applies to both networks.** The host writer refreshes both installed VPN clients so discovery can check both ranges even when only one VPN is enabled for routing. If both VPNs are up, skip every candidate in the intersection of NetBird's reported IPv4 prefix and Tailscale's `100.64.0.0/10` before probing. Withdraw an existing route to a skipped address and report the address and reason.

**Trust failures withdraw routes before the local API read.** A failed ownership check or an overlapping address removes the affected forwarding files even if the local Traefik API also fails. An API outage can leave previously applied routes whose candidates still pass trust and overlap checks. Stopping discovery withdraws its routes. At Traefik startup the entrypoint clears leftover forwarding files when neither VPN is enabled.

**Probes require a declaration, bypass proxies and refuse redirects.** The Traefik entrypoint writes the unreferenced declaration on every startup, including when peer routing is disabled. Recognition comes before reading a peer's routing table. The declaration's installation ID survives restarts in the dynamic volume. If two addresses declare the same ID, discovery uses NetBird. Older declarations without an ID are valid and cannot be merged. Traefik clears the HTTP and HTTPS proxy environment variables so backend requests also use direct connections.

**Every alternative of a forwarded rule must be bounded by a non-negated hostname.** `pkg/traefikapi.Routes` rejects an unparseable rule or one such as `Host("peer.loc") || PathPrefix("/")`. Discovery keeps local hostname precedence and reports collisions. The forwarded rule and priority come from the peer.

**Both networks share the `tailscale-peer-` loop guard.** Older peers recognize that prefix. NetBird uses a separate filename namespace under it. The forwarded router prefix, discovery's cleanup pattern and the entrypoint's cleanup glob move together. The proxy declaration, installation ID and NetBird snapshot middleware sit outside the cleanup glob. Dinghy layer owns only `^[0-9a-f]{12}\.yaml$`.

**Timing and source settings are independent.** The discovery interval defaults to 60 seconds, each file source's maximum status age defaults to 10 minutes, and peer probe backoff caps at 15 minutes. A signalled refresh resets peer backoff for that cycle, and a device skipped as offline starts with no backoff when it returns. A change to polling must leave trust freshness unchanged. The Tailscale daemon socket mount lives in `compose.tailscale-socket.yml`. The CLI adds it through the `COMPOSE_FILES` array only for a socket that exists. `COMPOSE_FILE` stays a single path.

**Use service-rendered reports and acknowledgements.** The CLI prints the text or JSON report written by the service. A refresh writes the host status, signals one cycle, and waits for that cycle to finish publishing its report. The host state directory is private `0700` and the status files and snapshot use `0600`. `pkg/statefile` publishes service-written state atomically with the supplied host UID and GID. Startup hands back root-owned regular files inside `/state` without following links.

**Use test-owned status documents, paths, clients and VPN addresses.** The integration suite feeds both real trust filters synthetic files and uses an in-stack Traefik on port 30000. Its overlap test uses an isolated Docker bridge, and its untrusted peer has an HTTP sentinel that records probes. Build with `docker compose --profile tailscale build` so the optional service image contains the code under test. Never use an installed client, a host daemon socket or the user's state as a test fixture.

## Build Commands

```bash
make build                  # Build the Go binaries
make build-go-dns           # Build cmd/dns-server only
make build-go-dinghy-layer  # Build cmd/dinghy-layer only
make build-go-join-networks # Build cmd/join-networks only
make clean                  # Remove build artifacts from cmd/*/
go build ./...              # Quick compilation check (no output binaries)
go mod tidy                 # Clean up go.mod / go.sum
```

After building binaries for manual testing, **remove them** before committing:

```bash
rm -f cmd/dns-server/dns-server cmd/dinghy-layer/dinghy-layer cmd/join-networks/join-networks
```

## Test Commands

Two suites. Unit tests sit beside the code as `_test.go` files; the integration
suite is a single shell script that runs the real stack in Docker.

```bash
go test ./...                   # Unit tests — fast, no Docker
make test                       # Full rebuild + integration tests (NOT unit tests)
./test/test.sh --no-rebuild     # Run integration tests against a running stack (faster)
./test/test.sh --help           # Show test options
docker compose config           # Validate compose file syntax
```

`make test` runs the integration suite only, so run `go test ./...` as well
before pushing. CI runs both.

Tests require:

- Docker daemon running
- Ports 80, 443, 19322 available
- `dig` and `curl` installed (for DNS and HTTP assertions)

There is no way to run a single test in isolation — `test/test.sh` is a monolithic shell script. To iterate on a specific area, use `--no-rebuild` and comment out unrelated test sections temporarily.

## Continuous Integration

`.github/workflows/ci.yml` runs five jobs on every push. A pull request is not
ready while any of them is red.

- **`go-checks`** — `gofmt`, `go vet`, and `go test ./... -race`. Run the same
  three locally before pushing; they are the cheapest gate and catch the most.
- **`test`** — builds the service and Traefik images and runs `test/test.sh`
  against a real stack. This is the only end-to-end coverage the CLI has.
- **`security-scan`** — dependency and image scanning. Its Trivy step uploads
  SARIF, so Trivy reports as a separate check without being a separate job.
- **`dev-deploy`** and **`deploy`** — build and publish the images.

There is no staging environment: merging to `main` publishes images that every
developer machine pulls on its next `upgrade`.

## Development Environment

```bash
make dev-up             # Start full dev stack (builds from source, basic stack)
make dev-up-metrics     # Start dev stack with Prometheus + Grafana
make dev-down           # Stop dev stack and remove volumes
make dev-cli-traefik    # Open a shell in the Traefik container
```

The dev stack uses `compose.yml` (root) with `build:` contexts. The production stack
uses `bin/compose.yml` with pre-built GHCR images.

## Command safety

Sorted by what a command does to state that cannot be recreated.

**Read freely.** `status`, `show-config`, `peers status`, `certs list`, `certs describe`, `logs` and `self-test`.

**Run deliberately.** `start*`, `restart`, `stop-metrics`, `upgrade`, `self-update`, `configure-dns`, `certs generate`, `peers enable`, `peers disable` and `peers refresh`. Enabling NetBird starts login if no snapshot exists.

**Ask first.** `clean` and `destroy` remove volumes and monitoring data. `destroy` also removes images. Ask before `certs delete`, `docker compose down -v`, `git push --force` or writing trust inputs under `~/.local/spark/http-proxy/state`. `peers login netbird` replaces the device snapshot used to decide whose traffic is forwarded.

## Lint and Format

```bash
gofmt -l ./cmd ./pkg        # List files needing formatting
gofmt -w ./cmd ./pkg        # Format in place
go vet ./...                # Check for suspicious constructs
goimports -w ./cmd ./pkg    # Fix imports (install: go install golang.org/x/tools/cmd/goimports@latest)
```

No linter config file exists. Use `golangci-lint` if available, otherwise `go vet` is the baseline.
CI runs `make test` and a Trivy security scan — no separate lint step in CI.

## Go Code Style

Source: `.github/instructions/go.instructions.md` (Effective Go + Google Go Style).

- Format with `gofmt` / `goimports` always — no exceptions
- Use `camelCase` for unexported, `PascalCase` for exported names
- Package names: lowercase, single word, no underscores (e.g. `config`, `logger`)
- Interface names use `-er` suffix when possible (`Reader`, `Writer`)
- Keep the happy path left-aligned; return early to reduce nesting
- Error handling: check immediately, wrap with `fmt.Errorf("context: %w", err)`, never
  log and return — choose one
- Error messages: lowercase, no trailing punctuation
- Place `main` packages in `cmd/`, shared code in `pkg/`
- Keep interfaces small (1–3 methods); define them near the consumer, not the implementor
- Accept interfaces, return concrete types
- Use `defer` for cleanup; always know how a goroutine will exit
- After any implementation, run `make test` to verify nothing is broken

## Bash Script Style (`bin/spark-http-proxy`)

The CLI is one Bash script plus libraries in `bin/lib/`, sourced at startup. Follow the conventions already established in it:

- `set -e` at the top — every new function must be safe to run under errexit
- Logging via the four helpers: `log_info`, `log_success`, `log_error`, `log_warning`
- Local variables declared with `local` at the top of every function
- Docker Compose via `dc_cmd` and `dc_metrics` helpers — never call `docker compose` directly
- Use `docker compose` (plugin form), never the legacy `docker-compose`
- New commands must be added in **all four places**:
  1. Function definition (before `show_version`)
  2. `case` dispatch block (before the `*` catch-all)
  3. `show_usage` help text
  4. `generate_completion` commands string
- Commands that do not need Docker (e.g. pure git or config ops) must be added to
  `needs_prerequisites`
- The test suite sources the script up to the first top-level `case "$1" in`, the
  dispatch, so a top-level `case` placed before it hides every later function from
  the tests; keep such logic inside a function

Lint with `-x` and every file, or shellcheck does not follow the libraries and their
code goes unchecked:

```bash
docker run --rm -v "$(pwd):/src" -w /src koalaman/shellcheck:stable -x bin/spark-http-proxy bin/lib/*.sh
```

## Docker / Dockerfile Style

Source: `.github/instructions/docker.instructions.md`

- Use multi-stage builds (see `build/Dockerfile` as the reference)
- Use specific base image versions — never `latest` in Dockerfiles
- Use minimal base images (`alpine`, `distroless`)
- Run containers as non-root users where possible
- Use `COPY` over `ADD` unless `ADD` features are needed
- Set explicit `WORKDIR`
- Use `docker compose` (not `docker-compose`) in all scripts and Make targets

## Dependency safety

**Check the registry, never memory.** Before adding or upgrading a dependency,
look up what actually exists and take the newest stable release the runtime
supports. For Go that is `https://proxy.golang.org/<module>/@latest`; the
candidate's own `go` directive must not exceed the toolchain declared in
`go.mod`. A version recalled rather than checked is how a build ends up pinned
to something that was never released.

**Pin what is pulled at build time.** Base images carry a readable version tag
and an immutable digest, `image:tag@sha256:...`, because a tag is a pointer the
publisher can repoint. `renovate.json` sets `pinDigests`, so Renovate maintains
both: a tag upgrade and a repointed tag arrive as separate pull requests. Resolve
a digest from the registry when you write it, and take the multi-platform index
digest, since these images build for more than one architecture.

The Go dependency set is deliberately small; adding to it is worth arguing in the
pull request.

## Makefile Style

Source: `.github/instructions/makefile.instructions.md`

- All targets in `.PHONY` if they don't produce files
- Every target has a `## Description` comment for the `help` target
- `UPPERCASE` for variable names
- Group related targets logically (build, dev, test, clean)

## Changelog

- Keep `CHANGELOG.md` updated for every user-visible change
- Format follows [Keep a Changelog](https://keepachangelog.com/en/1.0.0/)
- Add entries under `[Unreleased]` in the appropriate section (`Added`, `Fixed`, `Changed`)
- Link entries to the relevant PR: `([#N](https://github.com/sparkfabrik/http-proxy/pull/N))`

## Architecture Decision Records

Architectural decisions are recorded as ADRs in `docs/adr/`, in the Nygard format with
a YAML frontmatter block ([ADR 1](docs/adr/0001-record-architecture-decisions.md)).
**A decision needs one** when it spans several files and settles an architectural
question, so the reasoning can be reviewed before the code exists. A bug fix or a
rename does not. An ADR records why, never how: commands, steps and task lists go to
the issue, the pull request or a how-to.

- [1. Record architecture decisions](docs/adr/0001-record-architecture-decisions.md): new decisions are ADRs in `docs/adr/`; OpenSpec stays as history.
- [2. NetBird peer routing from a snapshot of the user's own devices](docs/adr/0002-netbird-peer-routing-from-a-device-snapshot.md). Accepted. NetBird checks a snapshot of the user’s devices, and one discovery cycle covers both VPNs.
- [3. One peers command group for peer routing](docs/adr/0003-peers-command-group.md). Accepted. The `peers` command group manages both networks and reports the last discovery cycle.

`openspec/` holds the specifications and archived changes written before ADR 1. It is
history and is not used for new decisions.

## Git workflow

**Never push to `main`.** Branch, open a pull request, and let CI run.

Branches are named `<type>/<issue>-<slug>`: `fix/134-cycle-barrier`,
`feat/132-refresh-peers`, `docs/122-agents-sections`.

Pull requests are **squash-merged**, so the squash subject is the history. It
carries the conventional-commit subject, the issue, and the pull request:

```
fix(cli): assert the status agent loaded instead of trusting launchctl #130 (#131)

Closes: sparkfabrik/http-proxy#130
Assisted-by: claude-code/claude-opus-5
```

Footers are fully qualified: a bare `#N` does not resolve outside this
repository. `Closes:` when the commit resolves the issue, `Refs:` otherwise.

## General Guidelines

Source: `.github/instructions/general-coding.instructions.md`

- Never commit secrets or API keys; use environment variables for configuration
- Update `README.md` when adding new features or environment variables
- Document new env vars in both `README.md` and `examples/applications.yml`
- Keep functions small and focused on a single responsibility
- CI runs on every push; `main` branch pushes trigger image builds to GHCR
- Images are published to `ghcr.io/sparkfabrik/http-proxy-{traefik,services,prometheus,grafana}`
- Multi-arch builds target `linux/amd64` and `linux/arm64`

## Context

Tailnet peer routing (`openspec/specs/tailscale-peer-routing/spec.md`) runs one optional service, `tailscale_peers`. Each cycle it obtains the tailnet status document from a source, keeps the peers whose `UserID` matches `Self.UserID`, asks each one whether it declares itself as this proxy, reads its routing table from the Traefik API on port 30000, and writes `tailscale-peer-*.yaml` into the dynamic directory. Everything after the source is shared code.

NetBird's status document, from `netbird status --json`, has this shape (fields trimmed):

```json
{
  "fqdn": "workstation.netbird.example",
  "netbirdIp": "100.92.10.4/16",
  "peers": {
    "details": [
      {
        "fqdn": "devbox.netbird.example",
        "netbirdIp": "100.92.31.7",
        "status": "Connected",
        "connectionType": "P2P"
      }
    ]
  }
}
```

A peer carries no owner, and neither does the machine itself. A client is not told who enrolled a peer; the management API knows, but needs an administrator token no developer machine should hold.

The list itself is filtered by the network. A peer appears only when an access policy connects the two machines, in either direction, and the policy's protocol and ports are enforced on the receiving machine. On a network that gives each user a group of their own devices, open on every port, a developer's device lists those devices, plus the servers and routers other policies open on named ports.

Enforcement covers ports Docker publishes. Measured on 2026-12-06 against a Linux workstation running the proxy with ports published on all interfaces, NetBird 0.84.0 in kernel mode:

| From              | Policy towards wood                                            | `30000`  | `80`     |
| ----------------- | -------------------------------------------------------------- | -------- | -------- |
| a server          | none (the server is only a destination of a policy on port 22) | filtered | filtered |
| the user's devbox | the user's own devices group, every port                       | open     | open     |

The daemon's local API is gRPC on `/var/run/netbird.sock` on Linux and macOS. Reading it from Go would add `github.com/netbirdio/netbird` as a dependency.

## Goals / Non-Goals

**Goals:**

- A hostname served on one of a user's machines is reachable from their other machines over NetBird, exactly as over Tailscale.
- Tailscale and NetBird can be enabled together, and a machine reachable over both is one machine.
- Nothing changes for a machine that does not enable NetBird.

**Non-Goals:**

- Deciding ownership on the client. NetBird does not tell the client who owns a peer, and guessing from names would be a weaker boundary than the network's own policies.
- Configuring NetBird. The proxy reads the network; it does not create groups or policies.
- Reading the NetBird daemon socket.

## Decisions

### The network's policies are the trust boundary

On Tailscale the proxy decides which machines it trusts. On NetBird the network decides, and the proxy relies on it: every listed peer is a candidate, and a candidate is adopted only if it answers on port 30000 and declares itself, which are the checks the Tailscale path already applies after its ownership filter.

That makes the trust boundary a property of the network, so it is stated where users read it. The README says that peer routing over NetBird forwards to any machine the network lets this one reach on port 30000, and that the network must therefore give each user one group holding their own devices and open other groups only on named ports that exclude 30000, 80 and 443. A policy opening every port between two users' devices lets each of them serve hostnames to the other.

No setting adds a peer the NetBird status does not list, and no setting skips the declaration check.

Two alternatives were rejected. An allowlist of peer names would add a check the network already makes, and every new device would need a configuration change on every other machine. Reading ownership from the management API would put an administrator token on every developer machine.

### One service, one cycle, every enabled network

`cmd/tailscale-peers` becomes `cmd/peers`. Its configuration lists the enabled networks, and a cycle reads every enabled source, turns each document into candidates tagged with their network, probes them, and resolves ownership once over the union. Precedence, rule checks, collision handling, backoff and the report stay shared code; only the source and the candidate filter differ per network.

Two services would each see half the picture: two loops could both claim one hostname, each believing it the only peer, and the choice of owner would depend on which wrote last.

`pkg/netbird` mirrors `pkg/tailscale`: `ParseStatus`, `Peers` and `FileSource`. Its `Peers` skips the machine itself, by address, and a peer with no IPv4 address. It applies no owner filter, because there is no owner to read, and that difference is the reason the two packages stay separate instead of sharing one filter with a switch.

A peer NetBird reports with status `Connected` or `Idle` is a candidate. `Idle` is a peer whose connection is opened lazily, on the first packet. Any other status is treated as offline. A task verifies the statuses an offline peer actually shows.

### The loop guard keeps the `tailscale-peer-` prefix for both networks

Every forwarded router and file keeps the `tailscale-peer-` prefix, whichever network it reaches; a NetBird one is `tailscale-peer-netbird-<host>`. Older versions already skip routers with that prefix when they read a peer, so a route forwarded over NetBird is never adopted by an older machine on Tailscale and bounced back. A new prefix would be clearer to read and would break that guarantee for every machine not yet upgraded.

The prefix, the dynamic-file glob and the entrypoint's cleanup glob still move together, as `AGENTS.md` requires. The entrypoint keeps the files when either network is enabled, so the Traefik service receives `HTTP_PROXY_NETBIRD_ENABLED` as well.

### A machine on both networks is one machine

The declaration gains an identifier. The entrypoint generates it once into the `traefik_dynamic` volume and publishes it as the value of the declaration's `X-Spark-Http-Proxy` response header, replacing the constant `1`. The probe already reads the middleware; it now also reads the identifier.

When two candidates share an identifier they are the same machine. The cycle keeps one, preferring NetBird, and reports the other as reached over the preferred network rather than as a collision. Two different identifiers serving one hostname are a collision, resolved and reported as today. A declaration without an identifier, from an older version, is still accepted and is never merged with another candidate.

### The host writes the NetBird document on every platform

`spark-http-proxy netbird-status` runs `netbird status --json` and writes the output to `~/.local/spark/http-proxy/state/netbird-status.json`, `0600` in the `0700` state directory, through a temporary file and a rename. The client is resolved from `HTTP_PROXY_NETBIRD_CLIENT`, then `PATH`, then `/Applications/NetBird.app/Contents/MacOS/netbird`.

macOS already runs a launchd agent that writes the Tailscale document; it writes the NetBird one as well when NetBird is enabled. Linux has no agent today, because it reads the Tailscale socket, so `start-with-netbird` installs a systemd user service and timer that run `netbird-status` every 30 seconds, and `stop-netbird` removes them.

The file source rejects a document older than `HTTP_PROXY_NETBIRD_STATUS_MAX_AGE`, 10 minutes by default, and a stale or missing document means no candidate that cycle, reported as a source failure. The bound is separate from the refresh interval, as on Tailscale.

### Commands and settings

| Command                              | Does                                                                                                 |
| ------------------------------------ | ---------------------------------------------------------------------------------------------------- |
| `start-with-netbird`                 | records the `netbird` stack, installs the status writer on Linux, starts the proxy with peer routing |
| `stop-netbird`                       | withdraws NetBird routes, removes the Linux writer, keeps Tailscale running if enabled               |
| `netbird-peers [--json] [--refresh]` | prints the NetBird part of the last cycle's report                                                   |
| `netbird-status`                     | writes the status document; called by the agent or timer                                             |

The compose service and profile become `peers`. The CLI starts the service when either network is enabled. `tailscale-peers`, `start-with-tailscale`, `stop-tailscale`, `tailscale-status` and every `HTTP_PROXY_TAILSCALE_*` setting keep working unchanged.

## Risks / Trade-offs

- **A permissive policy widens who can serve hostnames.** A policy opening port 30000 between two users' devices makes each a source of routes for the other, and nothing on the client can detect it. Mitigation: the README states the policy requirement, and `netbird-peers` names every adopted machine and its address, so an unexpected one is visible.
- **The macOS client filters in user space.** The measurement above is from Linux. A task repeats it with a macOS device as the receiving machine.
- **Renaming the service** changes the container name users may have scripted against. The old name is reported by `status` for one release and the CHANGELOG lists it under Changed.

## Migration Plan

Release with NetBird off. A user enables it with `start-with-netbird` on each machine; machines on older versions are still discoverable over Tailscale, and are reached over NetBird once upgraded, since an older machine's declaration is accepted.

## Open Questions

- Preferred network when one machine is reachable over both: NetBird is proposed, because it is the network a company manages for its developers. The choice changes only which address carries the traffic.

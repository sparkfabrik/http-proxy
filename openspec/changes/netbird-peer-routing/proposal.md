## Why

Peer routing finds machines only on Tailscale. A developer whose machines share a NetBird network, such as a company network that gives each employee their own devices, cannot reach a hostname served on another of their machines, even though every machine already has a stable address on that network and the proxy is already listening on it.

NetBird differs from Tailscale in the one property the Tailscale design rests on: a NetBird client is not told who owns a peer. Its status document lists every peer the network's access policies connect it to, with a name, an address and a connection state, and nothing else. The same-user check that is the trust boundary on Tailscale cannot be written for NetBird.

What NetBird does provide is enforcement. A peer appears in a machine's status only when a policy connects them, and the policy's ports are enforced on the receiving machine, including for ports Docker publishes. A network that gives each user one group holding their own devices, open on every port, and opens other groups only on named ports, already decides which machines can answer on the proxy's port.

## What Changes

**Peer routing works over NetBird too.** A hostname no local container serves is forwarded to the machine on the NetBird network that serves it, with the same precedence, loop guard, rule checks, collision handling and reporting as on Tailscale.

**On NetBird, the network's access policies are the trust boundary.** Every peer the NetBird status lists is a candidate. A candidate is adopted only when it answers on the proxy's port and declares itself as this proxy, as on Tailscale. Which peers can answer on that port is decided by the network's policies, and the documentation states plainly that the network must limit each user to their own devices on that port. No setting adds a peer the network does not list.

**One service discovers on both networks.** A machine can be on Tailscale and NetBird at once, and the same machine can be reachable over both. One discovery cycle reads every enabled network, so there is one loop guard, one precedence order and one choice of owner per hostname. A machine reached over both networks is recognised as one machine, not reported as a collision with itself.

**The NetBird document is written by the host on every platform.** The NetBird daemon's local API is gRPC on a socket, and reading it would add the NetBird module as a dependency. The host runs `netbird status --json` instead, from the existing launchd agent on macOS and from a systemd user timer on Linux, and the service reads the file with the same staleness bound as the Tailscale file source.

**NetBird is started, stopped and inspected like Tailscale.** `start-with-netbird`, `stop-netbird` and `netbird-peers` mirror `start-with-tailscale`, `stop-tailscale` and `tailscale-peers`. Both networks are off by default and independent of each other.

## Capabilities

### New Capabilities

- `netbird-peer-routing`: a hostname served by a container on one machine is reachable, under the same name, from the other machines the NetBird network connects it to on the proxy's port. The network's access policies decide which machines those are.

### Modified Capabilities

- `tailscale-peer-routing`: the requirement that every forwarded machine is vouched for by the tailnet's account of who owns it is scoped to machines reached over Tailscale. Nothing changes for them.

## Impact

- `cmd/tailscale-peers` becomes `cmd/peers`, one service reading every enabled network each cycle. The compose service and profile are renamed to match; the CLI keeps every existing Tailscale command and setting working.
- `pkg/netbird`: parses the NetBird status document into the same candidate list `pkg/tailscale` produces, with no ownership filter, and a file source with a staleness bound.
- `pkg/traefikapi` and `build/traefik/entrypoint.sh`: the declaration carries a per-installation identifier, so a machine reached over both networks is one machine. A declaration without one, from an older version, is still accepted.
- `pkg/config`: `HTTP_PROXY_NETBIRD_ENABLED`, `HTTP_PROXY_NETBIRD_STATUS_MAX_AGE` and `HTTP_PROXY_NETBIRD_CLIENT`.
- `bin/spark-http-proxy`: `start-with-netbird`, `stop-netbird`, `netbird-peers`, `netbird-status`; the macOS launchd agent writes the NetBird document when NetBird is enabled; a systemd user timer does the same on Linux. `status` and `show-config` report NetBird alongside Tailscale.
- `test/test.sh`: the second in-stack proxy is also reached through a synthetic NetBird status document.
- `README.md`, `AGENTS.md`: the NetBird trust model and the policy requirement, next to the Tailscale one.
- `CHANGELOG.md`: an entry.
- Existing users: no action. With NetBird disabled, which is the default, nothing changes.

## 1. Read the NetBird network

- [ ] 1.1 `pkg/netbird` parses the NetBird status document into candidates: name, IPv4 address, skip reason
- [ ] 1.2 The machine itself is never one of its own candidates
- [ ] 1.3 A peer with status `Connected` or `Idle` is a candidate; any other status is offline. Verify on a real network which statuses an offline peer shows
- [ ] 1.4 A file source rejects a missing, unreadable or stale document, with its own bound, and the failure is reported as a source failure
- [ ] 1.5 No setting adds a peer the document does not list; a test proves an address outside the document is never probed

## 2. One discovery for both networks

- [ ] 2.1 `cmd/tailscale-peers` becomes `cmd/peers`, reading every enabled source each cycle and tagging candidates with their network
- [ ] 2.2 The Tailscale ownership filter is unchanged and still reads no configuration; its tests still pass untouched
- [ ] 2.3 The declaration carries a per-installation identifier, generated once by the entrypoint into the dynamic volume
- [ ] 2.4 Candidates sharing an identifier are one machine, reached over NetBird, and are not reported as a collision
- [ ] 2.5 A declaration without an identifier is still accepted and never merged with another candidate
- [ ] 2.6 Forwarded routers and files keep the `tailscale-peer-` prefix on both networks; a test proves an older peer's loop guard skips a NetBird-forwarded route
- [ ] 2.7 Stopping one network withdraws only that network's routes

## 3. Write the document on the host

- [ ] 3.1 `netbird-status` writes `netbird-status.json`, `0600`, through a temporary file and a rename
- [ ] 3.2 The client is resolved from `HTTP_PROXY_NETBIRD_CLIENT`, then `PATH`, then the macOS application bundle
- [ ] 3.3 The macOS launchd agent writes the NetBird document while NetBird is enabled
- [ ] 3.4 `start-with-netbird` installs a systemd user service and timer on Linux; `stop-netbird` removes them

## 4. Command line and settings

- [ ] 4.1 `start-with-netbird`, `stop-netbird`, `netbird-peers` and `netbird-status`, in the function list, dispatch, usage text and completion
- [ ] 4.2 `HTTP_PROXY_NETBIRD_ENABLED`, `HTTP_PROXY_NETBIRD_STATUS_MAX_AGE` and `HTTP_PROXY_NETBIRD_CLIENT` in `pkg/config`, both compose files, the README and `examples/applications.yml`
- [ ] 4.3 The compose service and profile become `peers`, started when either network is enabled; the Traefik entrypoint keeps peer files when either is enabled
- [ ] 4.4 `status` and `show-config` report NetBird; every existing Tailscale command and setting keeps working

## 5. Tests and documentation

- [ ] 5.1 Unit tests for `pkg/netbird`, the merge by identifier, and the cross-network collision
- [ ] 5.2 The integration suite reaches the in-stack second proxy through a synthetic NetBird document, and through both documents at once
- [ ] 5.3 Repeat the policy measurement with a macOS device as the receiving machine: a peer without a policy cannot reach port 30000
- [ ] 5.4 README: the NetBird trust model and the policy requirement, next to the Tailscale one; AGENTS.md constraints updated
- [ ] 5.5 CHANGELOG entry, including the service rename under Changed
- [ ] 5.6 End to end on two real machines of one user on a NetBird network, one Linux and one macOS

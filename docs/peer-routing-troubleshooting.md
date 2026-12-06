# Peer routing troubleshooting

Start with `spark-http-proxy peers status --all`. The report shows the last cycle, skipped addresses, and commands for the problems it found. Run `spark-http-proxy peers refresh` after fixing the input.

## NetBird hides peer details

Check `netbird status --json` as the user who runs the proxy. The NetBird daemon can report a connected profile while withholding its peer details from other users. On Linux, claim the default profile as your user, then refresh discovery.

```bash
sudo netbird profile claim default
spark-http-proxy peers refresh
```

If you use a named profile, pass its name in place of `default`.

## The saved device list is outdated

A device may be absent from the network, have a different IPv4 address, or have been added since the last snapshot. Check that the device is connected. If the device list changed, sign in again on each machine that uses NetBird peer routing.

```bash
spark-http-proxy peers login netbird
spark-http-proxy peers refresh
```

A newer snapshot reported by another proxy and the 90-day age reminder are informational. Devices with matching names and addresses still qualify for discovery.

## NetBird and Tailscale ranges overlap

If both clients are connected and NetBird's reported IPv4 prefix intersects Tailscale's `100.64.0.0/10` range, discovery skips addresses in the intersection. `peers status --all` names them. Disconnect one VPN on the host or move NetBird to a non-overlapping IPv4 range, then refresh. Disabling peer routing alone leaves the VPN connected and the overlap in effect.

## The identity provider does not offer device login

The proxy reports `this NetBird server does not offer device login` if the issuer's discovery document has no device authorization endpoint. Use an issuer and OAuth client that support the device authorization grant and whose access tokens the NetBird management API accepts. If the deployment uses an external provider, set `HTTP_PROXY_NETBIRD_ISSUER` and `HTTP_PROXY_NETBIRD_CLIENT_ID` before running `spark-http-proxy peers login netbird`. Both the management URL and the issuer must use HTTPS. If the provider cannot offer device login, NetBird peer routing is unavailable.

If a browser link expires, run `spark-http-proxy peers login netbird` again to get a new link.

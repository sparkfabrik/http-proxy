---
title: 2. NetBird peer routing from a snapshot of the user's own devices
description: >-
  Peer routing works over NetBird as well as Tailscale. Because a NetBird client is
  not told who owns a peer, the user signs in once per device through the NetBird
  management server, the proxy saves the name and address of the peers that user
  owns and discards the token, and only peers matching that saved list are ever
  contacted. One discovery covers both networks.
status: proposed
date: 2026-12-06
---

# 2. NetBird peer routing from a snapshot of the user's own devices

Date: 2026-12-06

## Status

Proposed

## Context

Peer routing lets a hostname served by a container on one of a user's machines be
reached, under the same name, from the user's other machines. It works only on
Tailscale today. There, the local daemon reports the owner of every machine on the
tailnet, and the proxy forwards only to machines owned by the same user as itself.
That ownership check is the trust boundary: a machine the proxy forwards to receives
the user's browser requests, cookies and form data included, for every hostname no
local container serves.

Many teams connect their machines with NetBird instead. A NetBird client lists the
peers its network's access policies connect it to, with a name, an address and a
connection state, but not who enrolled each one. The ownership check cannot be written
from what the client knows.

The NetBird management server does know who owns each peer, and its API answers with
the credentials of a signed-in user. Several ways of using that, or of avoiding it,
pull against each other:

- **Network policies.** Trusting the policies and probing every peer the client lists
  needs no credential, but the proxy then contacts every reachable machine, and on a
  network whose policies connect all devices, as NetBird's default policy does, any
  coworker's proxy could serve the user's hostnames.
- **A stored sign-in.** Keeping the token of the user's sign-in gives an exact,
  always-current list, but the management API grants rights by role and the token has
  no narrower scope. On an administrator's devices it would be a credential that
  controls the whole network.
- **Personal access tokens.** Regular NetBird users cannot create them, and changing
  that means changing NetBird itself.
- **A directory service.** A service run next to the management server could answer
  "which devices are mine" with its own credential, but every network that wants peer
  routing would have to deploy and operate it.
- **A list of names.** A list the user writes needs nothing from the server, but a
  name is chosen by whoever enrolls a device and proves nothing about its owner.

The NetBird client also restricts its own status: since version 0.84 the full peer list
is shown only to the operating system user who owns the connection profile, and to
root. A user may be on Tailscale and NetBird at the same time, and the same machine can
be reachable over both.

## Decision

We will add NetBird as a second network for peer routing, alongside Tailscale, and we
will decide which NetBird peers to trust from a snapshot of the user's own devices.

To take the snapshot, the user signs in once on each device through the NetBird
management server's own login, an OAuth device authorization flow in the browser. The
proxy asks the management API who the user is and which peers that user owns, saves
the name and address of each owned peer together with the management server's
address, and discards the token. It requests no refresh token, discards every token the
server returns, and never writes one to disk or to a log, so nothing that can call the
API remains on the device. The sign-in happens only over HTTPS, and the token is sent
only to the management server it was issued for. A snapshot is accepted only when the
device taking it is itself among the signed-in user's peers, which ties the snapshot to
the owner of the local NetBird connection. The snapshot changes only when the user signs
in again.

On every discovery cycle, a NetBird peer is a candidate only when the local NetBird
status lists it with the same name and address as a saved entry, and the status
points at the same management server as the snapshot. No other peer is contacted. A
status document or snapshot that is missing, unreadable, stale or for another server
yields no candidate, and the routes NetBird produced are withdrawn rather than kept. An
address inside the overlap of the two networks' address ranges is never probed or
forwarded to while both networks are up on the host, whichever of them peer routing
uses, because the operating system could carry the traffic over the other network.
The proxy checks this on every cycle, from NetBird's reported range and Tailscale's
fixed range, withdraws any route already written to such an address, and names every
address it skipped and why in the status report. Probes and
forwarded requests go straight to the candidate's address, never through a redirect or
a proxy. A
candidate is then treated exactly as a Tailscale machine of the same user: it must
declare itself as this proxy, its rules must be bounded by a hostname, a local
container still wins, one hostname has one owner, and a forwarded hostname is never
offered onward. Forwarded routes keep the marker that older versions of the proxy
already skip, so a route forwarded over NetBird is never taken up by an older machine.

The proxy reads the NetBird status from a document the host writes with NetBird's own
client, as it already does for Tailscale where no daemon socket is available. It does
not speak NetBird's daemon protocol. The address of the management server comes from
that status, and the login endpoints are derived from it. Management servers whose
login does not offer the OAuth device flow, or whose API does not accept the tokens it
issues, are not supported, and the proxy says so instead of falling back to a weaker
check.

One discovery cycle covers every enabled network, so ownership of each hostname is
resolved once across both. The proxy's declaration carries an identifier of its
installation, so a machine reached over both networks is counted once and reached
over a fixed choice of network, NetBird first.

Configuring NetBird policies, refreshing the snapshot without a new sign-in, reading
NetBird's daemon socket, and other VPNs on the host are outside this decision.

## Consequences

Over NetBird, the proxy contacts only machines that belonged to the user, according to
the management server, when the snapshot was taken. That is close to the guarantee
peer routing gives on Tailscale, which checks ownership on every cycle, but not the
same. Network policies
remain a second barrier but are no longer the only one, so the feature is safe on a
network whose policies connect every device.

No credential stays on the device. A leaked snapshot reveals the names and addresses
of the user's own devices and nothing else, which matters most on administrators'
devices. The snapshot and the host-written status join the state directory as trust
inputs: whoever can write that directory decides where traffic goes, as on Tailscale,
so it stays private to the user.

The snapshot is static. A newly enrolled device is not used until the user signs in
again on each of their other devices, and a removed device stays in the snapshot until
then, although it is contacted only at its exact saved name and address. The status
report has to make a missing, changed or outdated entry visible, and show the
snapshot's age, because it is the only signal the user gets.

NetBird can give a deleted device's name and address to a device enrolled later,
possibly by another user. A snapshot taken before the deletion would match that device
if both coincide. We accept this risk: name and address must both match, the network's
policies must also connect the two devices, and signing in again after removing a
device clears the entry.

Each device needs one sign-in in a browser before NetBird peer routing does anything.
NetBird servers whose identity provider does not offer the device flow cannot use the
feature.

A user whose NetBird connection was started by root, or another user, gets a status
without peer details. Peer routing over NetBird depends on reading that detail, so the
proxy has to tell a hidden peer list apart from an empty one, and explain how to make
the user the owner of the connection where NetBird allows it.

On a host where both VPNs run with overlapping ranges, as with NetBird's default
range inside Tailscale's, the overlapping machines get no peer routing until one VPN is
disconnected or the NetBird range is moved. A network with distinct ranges loses
nothing. The check runs once per cycle, so a VPN that comes up between two cycles can
carry traffic to an overlapping address until the next one.

Machines on older versions of the proxy are still discovered, but without the
installation identifier they cannot be recognised as the same machine across
networks.

The discovery code no longer belongs to Tailscale alone: the source of candidates and
the trust filter differ per network, and everything after them is shared. The
integration tests need a synthetic NetBird status document and snapshot, alongside
the synthetic Tailscale document they already use.

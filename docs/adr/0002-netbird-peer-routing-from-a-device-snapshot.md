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
address, and discards the token. It requests no refresh token, so nothing that can
call the API remains on the device. The snapshot changes only when the user signs in
again.

On every discovery cycle, a NetBird peer is a candidate only when the local NetBird
status lists it with the same name and address as a saved entry, and the status
points at the same management server as the snapshot. No other peer is contacted. A
candidate is then treated exactly as a Tailscale machine of the same user: it must
declare itself as this proxy, its rules must be bounded by a hostname, a local
container still wins, one hostname has one owner, and a forwarded hostname is never
offered onward.

The proxy reads the NetBird status from a document the host writes with NetBird's own
client, as it already does for Tailscale where no daemon socket is available. It does
not speak NetBird's daemon protocol. The address of the management server comes from
that status, and the login endpoints are derived from it for NetBird's embedded
identity provider, with settings to override them for other providers.

One discovery cycle covers every enabled network, so ownership of each hostname is
resolved once across both. The proxy's declaration carries an identifier of its
installation, so a machine reached over both networks is counted once and reached
over a fixed choice of network, NetBird first.

Configuring NetBird policies, refreshing the snapshot without a new sign-in, and
reading NetBird's daemon socket are outside this decision.

## Consequences

Over NetBird, the proxy contacts only machines the management server says belong to
the user, which keeps the guarantee peer routing gives on Tailscale. Network policies
remain a second barrier but are no longer the only one, so the feature is safe on a
network whose policies connect every device.

No credential stays on the device. A leaked snapshot reveals the names and addresses
of the user's own devices and nothing else, which matters most on administrators'
devices.

The snapshot is static. A newly enrolled device is not used until the user signs in
again on each of their other devices, and a removed device stays in the snapshot until
then, although it is contacted only at its exact saved name and address. The status
report has to make a missing, changed or outdated entry visible, because it is the
only signal the user gets.

Each device needs one sign-in in a browser before NetBird peer routing does anything.
NetBird servers that use an external identity provider need the login endpoints set
by hand, and only the embedded provider is covered by tests.

A user whose NetBird connection was started by root sees no peer list. Peer routing
over NetBird depends on the user owning the connection profile, so the proxy has to
detect that case and say how to claim the profile.

Machines on older versions of the proxy are still discovered, but without the
installation identifier they cannot be recognised as the same machine across
networks.

The discovery code no longer belongs to Tailscale alone: the source of candidates and
the trust filter differ per network, and everything after them is shared. The
integration tests need a synthetic NetBird status document and snapshot, alongside
the synthetic Tailscale document they already use.

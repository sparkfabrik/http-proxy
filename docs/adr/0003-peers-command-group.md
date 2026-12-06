---
title: 3. One peers command group for peer routing
description: >-
  Peer routing is managed through a single `peers` command group whose verbs take the
  network as an argument: enable and disable persist the choice and apply it at once,
  login takes the NetBird snapshot, refresh runs a cycle, and status reports every
  network with the fix for each problem. It replaces the per-network start and stop
  commands.
status: proposed
date: 2026-12-06
---

# 3. One peers command group for peer routing

Date: 2026-12-06

## Status

Proposed

## Context

Optional parts of the proxy are switched with lifecycle commands named after them:
`start-with-metrics` and `stop-metrics` for monitoring, `start-with-tailscale` and
`stop-tailscale` for peer routing, plus `tailscale-peers` to read what discovery found
and `tailscale-status` to write the status document the service reads. The commands
are flat, one per action and per component.

[ADR 2](0002-netbird-peer-routing-from-a-device-snapshot.md) adds NetBird as a second
network. Following the existing shape would double the peer routing commands and add a
sign-in command that exists for one network only. A user with both networks would read
two reports to understand what the proxy forwards, and would have to know that a
`start-with-` command also changes what later `start` commands do.

The two networks fail in different ways. A client can be missing, stopped, logged out,
or hiding its peer list from the current user, and a NetBird snapshot can be missing or
outdated. Each of these leaves the proxy forwarding nothing over that network, and the
user needs to learn which one it is and what to run.

## Decision

We will manage peer routing through one command group, `peers`, with these verbs:

- `enable` and `disable` take the network as a required argument, `tailscale` or
  `netbird`. They save the choice and apply it to the running proxy at once; when the
  proxy is stopped they only save it. `start` and `restart` bring up whichever networks
  are enabled. A network's environment variable, when set, overrides the saved choice
  for that run, and the status report shows which of the two is in effect.
- `login` takes the snapshot of the user's devices and accepts only `netbird`.
  `enable netbird` runs it when no snapshot exists, so the first setup is one command.
- `refresh` takes no network. It renews the host-written status of every enabled
  network, runs one discovery cycle over all of them, and returns when that cycle's
  report is written.
- `status`, also shown by `peers` alone, reports every network from the service's own
  record of its last cycle.

The network argument has no default, because the two networks rest on different trust
checks and a command should always say which one it changes.

The status report has one section per network. Each section states whether the
network is enabled and what its trust check is based on, lists the machines that were
contacted with their address, their state and the hostnames they contribute, and
counts the peers that were not contacted. A further section lists hostnames claimed by
more than one machine. Every problem is shown with the command that fixes it. The same
data is available in a machine-readable form, and the top-level `status` command
summarises peer routing in one line.

`enable` checks that the network's client is installed, running and connected, and
that its peer list is readable, before it saves anything; if a check or the sign-in
fails, nothing is saved. A network that breaks after
it was enabled stays enabled, forwards nothing, and reports why; it never falls back to
a weaker check, and the other network keeps working. `start` does not fail because of
a broken network.

Writing the status document is an internal step run by the host's scheduler and is not
part of the user-facing commands. The monitoring commands are not part of this
decision. The existing Tailscale commands keep their current behaviour, rebuilt on top
of the new ones.

## Consequences

Users learn one pattern for both networks, and a future network adds an argument value
rather than a set of commands. One report answers what the proxy forwards and why a
machine contributes nothing.

Starting with peer routing already saved the choice; enabling and starting are now
separate verbs, so turning a network on no longer means restarting the whole proxy
with a different command.

The command line is no longer uniform: monitoring keeps its `start-with-` and `stop-`
commands while peer routing uses verbs.

The old commands keep existing scripts, schedules and habits working, but
documentation, shell completion and the agent skill that describes the proxy all have
to move to the new commands, and the old ones will need a decision on when they go.

Because every problem carries its fix, each new failure mode the networks expose needs
a message and a fix command written for it, and the integration tests have to cover the
report as well as the forwarding.

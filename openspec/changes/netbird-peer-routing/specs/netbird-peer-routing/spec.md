## ADDED Requirements

### Requirement: A hostname served on another machine is reachable over NetBird

When peer routing over NetBird is enabled, a hostname that no local container serves and that a NetBird peer serves SHALL be answered by that peer's container, under the same name. Every behaviour of Tailscale peer routing that does not concern how peers are found SHALL apply unchanged: local precedence, the declaration check, the hostname bound on peer rules, the loop guard, the choice of one owner per hostname, and the reporting of collisions and refusals.

#### Scenario: A remote-only hostname is answered over NetBird

- **WHEN** two machines on the same NetBird network run the proxy with NetBird enabled, and only the first runs a container for `app.loc`
- **THEN** a request for `app.loc` on the second machine is answered by the container on the first

#### Scenario: A local container still wins

- **WHEN** a hostname is served both locally and by a NetBird peer
- **THEN** the local container answers and the collision is reported

### Requirement: The network's access policies decide which NetBird peers are used

The candidate machines SHALL be the peers the local NetBird status lists, excluding the machine itself. A candidate SHALL be adopted only when it answers on the proxy's port and declares itself as this proxy. Which machines can answer on that port SHALL be left to the network's access policies.

#### Scenario: A peer the policies do not open is not used

- **WHEN** the NetBird status lists a machine whose access policy does not allow this machine to reach the proxy's port
- **THEN** it contributes no routes and is reported as unreachable

#### Scenario: A device that is not a proxy is ignored

- **WHEN** the NetBird status lists devices that do not run the proxy, such as a phone, a server or a router
- **THEN** they contribute no routes and do not prevent other machines from being discovered

### Requirement: The NetBird trust boundary cannot be widened and is documented

No setting SHALL add a machine the NetBird status does not list, and no setting SHALL skip the declaration check. The documentation SHALL state that the network must limit each user to their own devices on the proxy's ports.

#### Scenario: A machine the network does not list is never used

- **WHEN** an address is known to the machine by any means other than the current NetBird status
- **THEN** it is not forwarded to over NetBird

#### Scenario: The requirement on the network is documented

- **WHEN** a user reads how to enable peer routing over NetBird
- **THEN** the documentation says that every machine the network lets this one reach on the proxy's port can serve it hostnames, and what policy keeps that to the user's own devices

### Requirement: A missing NetBird status does not become permission

The NetBird status SHALL be read from a document the host writes. A document that is missing, unreadable or older than the configured bound SHALL mean no NetBird candidate on that cycle, and SHALL be reported as a source failure rather than as an empty network.

#### Scenario: A stale document forwards nothing

- **WHEN** the host has not written the NetBird status for longer than the configured bound
- **THEN** no hostname is forwarded over NetBird and the failure is reported

#### Scenario: Every platform writes the document

- **WHEN** NetBird peer routing is started on macOS or on Linux
- **THEN** the host keeps writing the NetBird status while it stays enabled, and stops when it is stopped

### Requirement: Tailscale and NetBird run together as one discovery

When both networks are enabled, one discovery SHALL consider the machines of both, so one owner is chosen per hostname across both networks. A machine reached over both networks SHALL be treated as one machine, reached over NetBird, and SHALL NOT be reported as a collision with itself. Two different machines serving one hostname SHALL be resolved and reported as a collision whichever networks they are on.

#### Scenario: One machine on both networks

- **WHEN** a peer machine serving `app.loc` is listed by both the tailnet and the NetBird network
- **THEN** `app.loc` is forwarded to it over NetBird and no collision is reported

#### Scenario: Two machines on different networks

- **WHEN** one machine serves `app.loc` over Tailscale and a different machine serves it over NetBird
- **THEN** the same one is chosen on every cycle and the collision is reported

### Requirement: A forwarded hostname is never offered over either network

A hostname a machine reaches by forwarding over either network SHALL NOT be offered to a peer on either network, including a peer running an older version of the proxy.

#### Scenario: No bounce between networks

- **WHEN** a machine forwards `app.loc` over NetBird and a Tailscale peer serves no `app.loc`
- **THEN** the Tailscale peer does not adopt `app.loc` from it

### Requirement: NetBird peer routing is opt-in and managed like Tailscale

NetBird peer routing SHALL be disabled unless explicitly enabled, independently of Tailscale. It SHALL be started, stopped and inspected through commands shaped like the Tailscale ones, listed in the usage text and shell completion. Stopping it SHALL leave no hostname forwarded over NetBird, without disturbing local routing or Tailscale peer routing.

#### Scenario: An upgrade changes nothing

- **WHEN** a machine is upgraded and NetBird peer routing is not enabled
- **THEN** it sends no request to a NetBird peer and its routing is unchanged

#### Scenario: Stopping NetBird alone

- **WHEN** NetBird peer routing is stopped on a machine that also has Tailscale peer routing enabled
- **THEN** no hostname is forwarded over NetBird any more, and hostnames forwarded over Tailscale keep working

#### Scenario: What NetBird contributed can be inspected

- **WHEN** a user asks for the NetBird peers
- **THEN** the command reports, from the proxy's most recent cycle, each NetBird peer considered, its address, the hostnames it contributes, and the reason any contributed nothing

## MODIFIED Requirements

### Requirement: There is no unverified mode

Every machine the proxy forwards to over Tailscale SHALL have been vouched for, on the cycle it is used, by the tailnet's own account of who owns it. There SHALL be no setting, mode or failure path by which an address is forwarded to over Tailscale without that check having run.

How that account is obtained MAY differ between platforms. What it is checked for SHALL NOT.

#### Scenario: An address alone is never enough

- **WHEN** an address is known to the machine by any means
- **THEN** it is not forwarded to over Tailscale unless the tailnet vouched for the machine at that address on the current cycle

#### Scenario: No platform is exempt

- **WHEN** a platform cannot obtain the account the way another platform does
- **THEN** it obtains it another way and applies the same check
- **AND** it does not forward with the check skipped

#### Scenario: Another network does not vouch for a Tailscale address

- **WHEN** a machine is listed by the NetBird network and also appears on the tailnet under another user
- **THEN** it is not forwarded to over Tailscale

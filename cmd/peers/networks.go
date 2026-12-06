package main

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"strings"
	"time"

	"github.com/sparkfabrik/http-proxy/pkg/netbird"
	"github.com/sparkfabrik/http-proxy/pkg/tailscale"
)

const (
	tailscaleNetwork = "tailscale"
	netbirdNetwork   = "netbird"
	overlapState     = "skipped: overlapping range"
	viaNetBird       = "via NetBird"
	mobileDevice     = "phone or TV, not contacted"
)

var tailscaleRange = netip.MustParsePrefix("100.64.0.0/10")

type NetworkReport struct {
	Name              string       `json:"name"`
	EnabledFrom       string       `json:"enabledFrom,omitempty"`
	Enabled           bool         `json:"enabled"`
	Trust             string       `json:"trust"`
	Source            string       `json:"source"`
	SourceUpdatedAt   time.Time    `json:"sourceUpdatedAt,omitzero"`
	SourceError       string       `json:"sourceError,omitempty"`
	Fix               string       `json:"fix,omitempty"`
	SnapshotOwner     string       `json:"snapshotOwner,omitempty"`
	SnapshotCreatedAt time.Time    `json:"snapshotCreatedAt,omitzero"`
	SnapshotAge       string       `json:"snapshotAge,omitempty"`
	NotContacted      int          `json:"notContacted"`
	Peers             []PeerReport `json:"peers"`
	snapshotDevices   int
}

func (d *discovery) newReport() *Report {
	return &Report{
		UpdatedAt:       d.now().UTC(),
		Enabled:         d.config.Enabled || d.netbird.Enabled,
		RefreshInterval: d.config.RefreshInterval.String(),
		Source:          d.config.Source,
		Networks: []NetworkReport{
			{Name: tailscaleNetwork, Enabled: d.config.Enabled, EnabledFrom: d.enableOrigins[0], Trust: "same Tailscale user", Source: d.config.Source, Peers: []PeerReport{}},
			{Name: netbirdNetwork, Enabled: d.netbird.Enabled, EnabledFrom: d.enableOrigins[1], Trust: "NetBird device snapshot", Source: "file", Peers: []PeerReport{}},
		},
	}
}

// discoverNetworks collects both trust inputs before any remote address is used.
func (d *discovery) discoverNetworks(ctx context.Context, report *Report) []candidate {
	tsReport, nbReport := &report.Networks[0], &report.Networks[1]
	var ts *tailscale.Status
	var tsErr error
	var candidates []candidate
	if tsReport.Enabled {
		peers, status, err := d.discover(ctx)
		ts, tsErr = status, err
		candidates = append(candidates, peers...)
		if status != nil {
			tsReport.SourceUpdatedAt = status.UpdatedAt.UTC()
		}
		if err != nil {
			tsReport.SourceError = err.Error()
			tsReport.Fix = tailscaleStatusFix
		}
		report.SourceUpdatedAt, report.SourceError = tsReport.SourceUpdatedAt, tsReport.SourceError
	} else if nbReport.Enabled {
		ts, tsErr = d.source.Status(ctx)
	}
	if ts == nil && nbReport.Enabled && d.overlapSource != nil && !errors.Is(tsErr, tailscale.ErrDisconnected) {
		status, err := d.overlapSource.Status(ctx)
		if !errors.Is(err, os.ErrNotExist) {
			ts, tsErr = status, err
		}
	}

	var nb *netbird.Status
	var nbErr error
	if !nbReport.Enabled && d.netbird.SnapshotFile != "" {
		if snapshot, err := netbird.ReadSnapshot(d.netbird.SnapshotFile); err == nil {
			nbReport.SnapshotCreatedAt = snapshot.CreatedAt
		}
	}
	if d.netbird.StatusFile != "" {
		nb, nbErr = netbird.ReadStatus(d.netbird.StatusFile, report.UpdatedAt, d.netbird.StatusMaxAge)
		if nbReport.Enabled {
			candidates = append(candidates, d.netbirdCandidates(nb, nbErr, nbReport, report.UpdatedAt)...)
		}
	}

	skipOverlappingCandidates(candidates, ts, tsErr, nb, nbErr)
	return sortCandidates(candidates)
}

const tailscaleStatusFix = "Run tailscale status. If disconnected, run tailscale up, then spark-http-proxy peers refresh."

func skipOverlappingCandidates(candidates []candidate, ts *tailscale.Status, tsErr error, nb *netbird.Status, nbErr error) {
	tsRunning := ts != nil && (ts.BackendState == "" || ts.BackendState == "Running")
	if ts != nil && !tsRunning && !ts.Disconnected() {
		tsErr = fmt.Errorf("Tailscale backend state %q is inconclusive", ts.BackendState)
	}
	tsUnknown := tsErr != nil && !errors.Is(tsErr, os.ErrNotExist) && !errors.Is(tsErr, tailscale.ErrDisconnected)
	nbUnknown := nbErr != nil && !errors.Is(nbErr, os.ErrNotExist) && (nb == nil || !nb.Disconnected())

	for i, peer := range candidates {
		if peer.skipState == netbird.NotOnNetwork || peer.skipState == netbird.Offline || peer.skipState == mobileDevice {
			continue
		}
		addr, err := netip.ParseAddr(peer.address)
		if err != nil || !tailscaleRange.Contains(addr) {
			continue
		}

		c := &candidates[i]
		switch {
		case peer.network == tailscaleNetwork && nbUnknown:
			c.skipReason = "NetBird's IPv4 range is unknown: " + nbErr.Error()
			c.fix = netbird.StatusFix(nbErr)
		case peer.network == netbirdNetwork && tsUnknown:
			c.skipReason = "Tailscale's IPv4 range is unknown: " + tsErr.Error()
			c.fix = tailscaleStatusFix
		case (tsRunning || peer.network == tailscaleNetwork && tsUnknown) && nbErr == nil && nb != nil && nb.Range.Contains(addr):
			c.skipReason = "address is in both " + nb.Range.String() + " (NetBird) and " + tailscaleRange.String() + " (Tailscale)"
			c.fix = "Disconnect one VPN or use a non-overlapping NetBird range."
		default:
			continue
		}
		if peer.skipReason == tailscale.SkipOtherUser || peer.skipState == netbird.NotSaved || peer.skipState == statusSkipped {
			c.untrustedReason = peer.skipReason
		}
		c.skipState = overlapState
	}
}

func (d *discovery) netbirdCandidates(status *netbird.Status, statusErr error, report *NetworkReport, now time.Time) []candidate {
	if status != nil {
		report.SourceUpdatedAt = status.UpdatedAt
	}
	snapshot, snapshotErr := netbird.ReadSnapshot(d.netbird.SnapshotFile)
	if snapshot != nil {
		report.SnapshotCreatedAt = snapshot.CreatedAt
		report.SnapshotOwner = snapshot.Owner
		report.snapshotDevices = len(snapshot.Devices)
		report.SnapshotAge = now.Sub(snapshot.CreatedAt).Round(time.Second).String()
	}

	if statusErr != nil {
		report.SourceError = statusErr.Error()
		report.Fix = netbird.StatusFix(statusErr)
		return nil
	}
	if snapshotErr == nil {
		var matches []netbird.Match
		matches, snapshotErr = snapshot.MatchPeers(status)
		if snapshotErr == nil {
			candidates := make([]candidate, 0, len(matches))
			for _, match := range matches {
				c := candidate{
					id:      netbirdNetwork + ":" + match.Name + ":" + match.Address,
					network: netbirdNetwork, name: match.Name, address: match.Address,
					skipReason: match.State, skipState: match.State,
				}
				switch {
				case isMobilePeerOS(match.OS):
					c.skipReason, c.skipState = mobileDevice, mobileDevice
				case match.State == netbird.SavedIPDiffers:
					c.fix = "Run spark-http-proxy peers login netbird to update your device snapshot."
				case match.State == netbird.Offline:
					c.fix = "Connect NetBird on that device."
				case match.State == netbird.NotOnNetwork:
					c.fix = "Check NetBird on the saved device or run spark-http-proxy peers login netbird to update your device snapshot."
				}
				candidates = append(candidates, c)
			}
			return candidates
		}
	}
	report.SourceError = snapshotErr.Error()
	report.Fix = "Run spark-http-proxy peers login netbird."
	// Status was readable, so --all can explain why these peers were skipped.
	candidates := make([]candidate, 0, len(status.Peers.Details))
	for _, peer := range status.Peers.Details {
		address, _ := netip.ParseAddr(peer.IP) // ReadStatus already validated it.
		candidates = append(candidates, candidate{
			id:      netbirdNetwork + ":" + peer.FQDN + ":" + address.Unmap().String(),
			network: netbirdNetwork, name: peer.FQDN, address: address.Unmap().String(),
			skipState: statusSkipped, skipReason: "NetBird device snapshot unavailable", fix: report.Fix,
		})
	}
	return candidates
}

// isMobilePeerOS matches OS names that may be followed by a version.
func isMobilePeerOS(osName string) bool {
	osName = strings.ToLower(strings.TrimSpace(osName))
	family, _, _ := strings.Cut(osName, " ")
	switch family {
	case "ios", "ipados", "iphone", "ipad", "android", "tvos", "appletv",
		"watchos", "visionos", "tizen", "roku", "fireos", "harmonyos", "webos":
		return true
	}
	for _, name := range []string{"apple tv", "google tv", "fire os"} {
		if osName == name || strings.HasPrefix(osName, name+" ") {
			return true
		}
	}
	return false
}

// mergeInstallations keeps NetBird's route table when both addresses declare
// the same installation. Legacy declarations have no identifier to compare.
func mergeInstallations(results []probeResult) {
	netbirdIDs := make(map[string]bool)
	for _, result := range results {
		if result.network == netbirdNetwork && result.status == statusOK && result.installationID != "" {
			netbirdIDs[result.installationID] = true
		}
	}
	for i, result := range results {
		if result.network == tailscaleNetwork && netbirdIDs[result.installationID] {
			results[i].status = statusSkipped
			results[i].state = viaNetBird
			results[i].reason = "the same installation declared itself over NetBird"
		}
	}
}

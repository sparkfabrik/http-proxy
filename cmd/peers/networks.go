package main

import (
	"context"
	"errors"
	"net/netip"
	"time"

	"github.com/sparkfabrik/http-proxy/pkg/netbird"
	"github.com/sparkfabrik/http-proxy/pkg/tailscale"
)

const (
	tailscaleNetwork = "tailscale"
	netbirdNetwork   = "netbird"
	overlapState     = "skipped: overlapping range"
	viaNetBird       = "via NetBird"
)

var tailscaleRange = netip.MustParsePrefix("100.64.0.0/10")

type NetworkReport struct {
	Name            string       `json:"name"`
	Enabled         bool         `json:"enabled"`
	Trust           string       `json:"trust"`
	Source          string       `json:"source"`
	SourceUpdatedAt time.Time    `json:"sourceUpdatedAt,omitzero"`
	SourceError     string       `json:"sourceError,omitempty"`
	Fix             string       `json:"fix,omitempty"`
	SnapshotOwner   string       `json:"snapshotOwner,omitempty"`
	SnapshotAge     string       `json:"snapshotAge,omitempty"`
	NotContacted    int          `json:"notContacted"`
	Peers           []PeerReport `json:"peers"`
}

func (d *discovery) newReport() *Report {
	return &Report{
		UpdatedAt:       d.now().UTC(),
		Enabled:         d.config.Enabled || d.netbird.Enabled,
		RefreshInterval: d.config.RefreshInterval.String(),
		Source:          d.config.Source,
		Networks: []NetworkReport{
			{Name: tailscaleNetwork, Enabled: d.config.Enabled, Trust: "same Tailscale user", Source: d.config.Source, Peers: []PeerReport{}},
			{Name: netbirdNetwork, Enabled: d.netbird.Enabled, Trust: "NetBird device snapshot", Source: "file", Peers: []PeerReport{}},
		},
	}
}

// discoverNetworks collects both trust inputs before any remote address is used.
func (d *discovery) discoverNetworks(ctx context.Context, report *Report) []candidate {
	tsReport, nbReport := &report.Networks[0], &report.Networks[1]
	var ts *tailscale.Status
	var candidates []candidate
	if tsReport.Enabled {
		peers, status, err := d.discover(ctx)
		ts = status
		candidates = append(candidates, peers...)
		if status != nil {
			tsReport.SourceUpdatedAt = status.UpdatedAt.UTC()
		}
		if err != nil {
			tsReport.SourceError = err.Error()
			tsReport.Fix = "Run tailscale status. If disconnected, run tailscale up, then spark-http-proxy peers refresh."
		}
		report.SourceUpdatedAt, report.SourceError = tsReport.SourceUpdatedAt, tsReport.SourceError
	} else if nbReport.Enabled {
		ts, _ = d.source.Status(ctx)
	}
	if ts == nil && nbReport.Enabled && d.overlapSource != nil {
		ts, _ = d.overlapSource.Status(ctx)
	}

	var nb *netbird.Status
	if d.netbird.StatusFile != "" {
		var err error
		nb, err = netbird.ReadStatus(d.netbird.StatusFile, report.UpdatedAt, d.netbird.StatusMaxAge)
		if nbReport.Enabled {
			candidates = append(candidates, d.netbirdCandidates(nb, err, nbReport, report.UpdatedAt)...)
		}
	}

	if ts != nil && (ts.BackendState == "" || ts.BackendState == "Running") && nb != nil && nb.Range.IsValid() {
		for i, peer := range candidates {
			if peer.skipState == netbird.NotOnNetwork {
				continue
			}
			addr, err := netip.ParseAddr(peer.address)
			if err == nil && tailscaleRange.Contains(addr) && nb.Range.Contains(addr) {
				candidates[i].skipState = overlapState
				candidates[i].skipReason = "address is in both " + nb.Range.String() + " (NetBird) and " + tailscaleRange.String() + " (Tailscale)"
				candidates[i].fix = "Disconnect one VPN or use a non-overlapping NetBird range."
			}
		}
	}
	return sortCandidates(candidates)
}

func (d *discovery) netbirdCandidates(status *netbird.Status, statusErr error, report *NetworkReport, now time.Time) []candidate {
	if status != nil {
		report.SourceUpdatedAt = status.UpdatedAt
	}
	snapshot, snapshotErr := netbird.ReadSnapshot(d.netbird.SnapshotFile)
	if snapshot != nil {
		report.SnapshotOwner = snapshot.Owner
		report.SnapshotAge = now.Sub(snapshot.CreatedAt).Round(time.Second).String()
	}

	if statusErr != nil {
		report.SourceError = statusErr.Error()
		report.Fix = "Run netbird status. If disconnected, run netbird up, then spark-http-proxy peers refresh."
		if errors.Is(statusErr, netbird.ErrHidden) {
			report.Fix = "Run sudo netbird profile claim default, then spark-http-proxy peers refresh."
		}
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
				switch match.State {
				case netbird.SavedIPDiffers, netbird.NotSaved:
					c.fix = "Run spark-http-proxy peers login netbird to update your device snapshot."
				case netbird.NotOnNetwork:
					c.fix = "Check NetBird on the saved device, then run spark-http-proxy peers refresh."
				}
				candidates = append(candidates, c)
			}
			return candidates
		}
	}
	report.SourceError = snapshotErr.Error()
	report.Fix = "Run spark-http-proxy peers login netbird."
	// Status was readable, so we know how many peers the trust failure excluded.
	report.NotContacted = len(status.Peers.Details)
	return nil
}

// mergeInstallations keeps NetBird's route table when both addresses declare
// the same installation. Legacy declarations have no identifier to compare.
func mergeInstallations(results []probeResult) {
	netbirdIDs := make(map[string]bool)
	for _, result := range results {
		if result.network == netbirdNetwork && result.installationID != "" {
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

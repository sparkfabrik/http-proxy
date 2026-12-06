package main

import (
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/sparkfabrik/http-proxy/pkg/traefikapi"
)

// Render turns a cycle into the table the command line shows.
func (r *Report) Render() string {
	var b strings.Builder

	fmt.Fprintf(&b, "Peer routing, from the cycle at %s\n", r.UpdatedAt.Format(time.RFC3339))
	if r.LocalError != "" {
		fmt.Fprintf(&b, "The local routing table could not be read (%s). Previous peer routes were kept only for addresses that still passed this cycle's trust checks.%s\n", r.LocalError, r.retryHint())
		if r.LocalFix != "" {
			fmt.Fprintf(&b, "%s\n", r.LocalFix)
		}
	}

	networks := r.Networks
	if len(networks) == 0 {
		networks = []NetworkReport{{
			Name: tailscaleNetwork, Enabled: true, Trust: "same Tailscale user",
			Source: r.Source, SourceUpdatedAt: r.SourceUpdatedAt, SourceError: r.SourceError, Peers: r.Peers,
		}}
	}
	for _, network := range networks {
		fmt.Fprintf(&b, "\n%s\n", network.Name)
		if !network.Enabled {
			b.WriteString("Disabled")
		} else {
			b.WriteString("Enabled")
		}
		if network.EnabledFrom != "" {
			fmt.Fprintf(&b, " (from %s)", network.EnabledFrom)
		}
		fmt.Fprintf(&b, ". Trust: %s", network.Trust)
		if !network.Enabled {
			b.WriteString("\n")
			continue
		}
		fmt.Fprintf(&b, ". Source: %s", network.Source)
		if !network.SourceUpdatedAt.IsZero() {
			label := "status"
			if network.Name == tailscaleNetwork {
				label = "tailnet status"
			}
			fmt.Fprintf(&b, ", %s produced at %s", label, network.SourceUpdatedAt.Format(time.RFC3339))
		}
		fmt.Fprintf(&b, "\nPeers not contacted: %d\n", network.NotContacted)
		if network.SnapshotAge != "" {
			fmt.Fprintf(&b, "Snapshot for %s, age %s\n", network.SnapshotOwner, network.SnapshotAge)
		}
		if network.SourceError != "" {
			fmt.Fprintf(&b, "Source failure (%s). Retried every %s.\n", network.SourceError, r.RefreshInterval)
			fmt.Fprintf(&b, "%s\n", network.Fix)
		} else if len(network.Peers) == 0 && network.NotContacted == 0 {
			b.WriteString("No other devices found.\n")
		}
		b.WriteString(renderTable(network.Peers, r.UpdatedAt))
		if len(network.Peers) > 0 && r.LocalError == "" {
			b.WriteString(renderSummary(network.Peers))
		}
		if rejected := rejectedRules(network.Peers); len(rejected) > 0 {
			b.WriteString("\nRules refused for not naming a host on every alternative:\n")
			for _, line := range rejected {
				fmt.Fprintf(&b, "  %s\n", line)
			}
		}
	}

	if len(r.Warnings) > 0 {
		b.WriteString("\nPeer routing warnings:\n")
		for _, warning := range r.Warnings {
			b.WriteString("  ")
			if warning.Peer != "" {
				fmt.Fprintf(&b, "%s (%s): ", warning.Peer, warning.Address)
			}
			fmt.Fprintf(&b, "%s. %s\n", strings.TrimSuffix(warning.Message, "."), warning.Fix)
		}
	}

	if len(r.Collisions) > 0 {
		b.WriteString("\nHostnames claimed more than once:\n")
		for _, collision := range r.Collisions {
			winner, other := collision.ServedBy, collision.AlsoOn
			if collision.ServedByNetwork != "" && collision.ServedByNetwork != collision.AlsoOnNetwork {
				winner += " (" + collision.ServedByNetwork + ")"
				other += " (" + collision.AlsoOnNetwork + ")"
			}
			fmt.Fprintf(&b, "  %s is served by %s, and also offered by %s\n", collision.Host, winner, other)
		}
	}

	if r.certificateHostname != "" {
		b.WriteString("\n")
		writeCertificateHint(&b, r.certificateHostname)
	}

	return b.String()
}

// rejectedRules lists the rules refused this cycle and who offered them.
func rejectedRules(peers []PeerReport) []string {
	var lines []string
	for _, peer := range peers {
		for _, rule := range peer.RejectedRules {
			lines = append(lines, fmt.Sprintf("%s: %s", peer.Name, rule))
		}
	}
	return lines
}

// Useful rows first; every status that is not ok lands in EXCLUDED.
var peerGroups = []struct {
	label    string
	lastCol  string
	statuses []string
}{
	{"PROXY", "HOSTNAMES", []string{statusOK}},
	{"EXCLUDED", "STATUS", []string{statusNoProxy, statusUndeclared, statusUnreachable, statusSkipped}},
}

// renderTable renders each non-empty group. An empty one is omitted entirely.
func renderTable(peers []PeerReport, cycle time.Time) string {
	proxy := make([]PeerReport, 0, len(peers))
	excluded := make([]PeerReport, 0, len(peers))

	for _, peer := range peers {
		if peer.Status == statusOK {
			proxy = append(proxy, peer)
			continue
		}
		excluded = append(excluded, peer)
	}

	var b strings.Builder
	writeGroup(&b, peerGroups[0].label, peerGroups[0].lastCol, proxy, cycle)
	writeGroup(&b, peerGroups[1].label, peerGroups[1].lastCol, excluded, cycle)

	return b.String()
}

// knownStatuses are the ones whose reason text explains itself in the table.
var knownStatuses = map[string]bool{
	statusOK:          true,
	statusNoProxy:     true,
	statusUndeclared:  true,
	statusUnreachable: true,
	statusSkipped:     true,
}

// peerStatusCell names the status itself when it is not one this table knows, so
// a status added later cannot appear as a bare reason or as nothing.
func peerStatusCell(peer PeerReport, cycle time.Time) string {
	detail := peerDetail(peer, cycle)
	if peer.State != "" {
		if peer.Reason == "" && len(peer.Hosts) == 0 {
			detail = peer.State
		} else if detail != peer.State {
			detail = peer.State + " (" + detail + ")"
		}
		if peer.Fix != "" {
			detail += ". " + peer.Fix
		}
		return detail
	}
	if knownStatuses[peer.Status] {
		return detail
	}
	if peer.Reason == "" {
		return peer.Status
	}
	return peer.Status + ": " + detail
}

// writeGroup writes one labelled block, or nothing when it holds no machine.
// Widths are computed from the rows in this group alone, so a long name in one
// group does not pad the others.
func writeGroup(b *strings.Builder, label, lastCol string, peers []PeerReport, cycle time.Time) {
	if len(peers) == 0 {
		return
	}

	slices.SortStableFunc(peers, func(a, b PeerReport) int {
		return strings.Compare(a.Name, b.Name)
	})

	rows := make([][3]string, 0, len(peers))
	for _, peer := range peers {
		rows = append(rows, [3]string{peer.Name, peer.Address, peerStatusCell(peer, cycle)})
	}

	headers := [3]string{"MACHINE", "ADDRESS", lastCol}
	widths := [3]int{}
	for i, header := range headers {
		widths[i] = len(header)
	}
	for _, row := range rows {
		for i, cell := range row {
			widths[i] = max(widths[i], len(cell))
		}
	}

	if b.Len() > 0 {
		b.WriteString("\n")
	}
	fmt.Fprintf(b, "%s\n", label)
	writeRow(b, headers, widths)
	for _, row := range rows {
		writeRow(b, row, widths)
	}
}

func writeRow(b *strings.Builder, row [3]string, widths [3]int) {
	// One indent per row, then the original padding between columns, so the
	// last column stays separated from the one before it.
	b.WriteString("  ")
	for i, cell := range row {
		if i == len(row)-1 {
			b.WriteString(cell)
			break
		}
		fmt.Fprintf(b, "%-*s  ", widths[i], cell)
	}
	b.WriteString("\n")
}

// peerDetail is what a machine contributed, or why it contributed nothing,
// showing a retry as the wait ahead of it.
func peerDetail(peer PeerReport, cycle time.Time) string {
	if len(peer.Hosts) > 0 {
		return strings.Join(peer.Hosts, ", ")
	}

	detail := "no hostnames"
	if peer.Reason != "" {
		detail = compactReason(peer.Reason)
	}
	if wait := peer.RetryAt.Sub(cycle); wait > 0 {
		detail = fmt.Sprintf("%s, retrying in %s", detail, wait.Round(time.Second))
	}
	return detail
}

// compactReason shortens a probe failure for the table.
func compactReason(reason string) string {
	for _, known := range []string{
		"connection refused",
		"no route to host",
		"network is unreachable",
		"i/o timeout",
	} {
		if strings.Contains(reason, known) {
			return known
		}
	}
	if strings.Contains(reason, "Client.Timeout") || strings.Contains(reason, "context deadline exceeded") {
		return "timed out"
	}
	if strings.Contains(reason, "does not declare itself") {
		return "answered, but does not declare itself as this proxy"
	}

	return reason
}

// renderSummary counts what the cycle found and names the ordinary outcomes.
func renderSummary(peers []PeerReport) string {
	var running, hostnames int
	for _, peer := range peers {
		if peer.Status == statusOK {
			running++
			hostnames += len(peer.Hosts)
		}
	}
	excluded := len(peers) - running

	var b strings.Builder
	if running == 0 {
		fmt.Fprintf(&b, "\n%s, none running this proxy, %d excluded.\n", plural(len(peers), "machine"), excluded)
		return b.String()
	}

	fmt.Fprintf(&b, "\n%s, %d running this proxy forwarding %s, %d excluded.\n",
		plural(len(peers), "machine"), running, plural(hostnames, "hostname"), excluded)

	return b.String()
}

func plural(count int, noun string) string {
	if count == 1 {
		return fmt.Sprintf("1 %s", noun)
	}
	return fmt.Sprintf("%d %ss", count, noun)
}

// summaryStateFile holds what `status` needs, in a form that needs no parser.
func summaryStateFile(stateFile string) string {
	return strings.TrimSuffix(stateFile, filepath.Ext(stateFile)) + "-summary"
}

// completedStateFile holds the timestamp of the last completed cycle and nothing else.
func completedStateFile(stateFile string) string {
	return strings.TrimSuffix(stateFile, filepath.Ext(stateFile)) + "-completed-at"
}

// retryHint names the wait the reader should expect before the next attempt.
func (r *Report) retryHint() string {
	if r.RefreshInterval == "" {
		return ""
	}
	return " The next attempt is in a few seconds, backing off to " + r.RefreshInterval + "."
}

// renderedStateFile is the state file's rendered twin, written beside it.
func renderedStateFile(stateFile string) string {
	return strings.TrimSuffix(stateFile, filepath.Ext(stateFile)) + ".txt"
}

func derivedStateFile(stateFile, suffix string) string {
	return strings.TrimSuffix(stateFile, filepath.Ext(stateFile)) + suffix
}

func (r Report) contactedOnly() Report {
	r.Networks = slices.Clone(r.Networks)
	for i, network := range r.Networks {
		peers := make([]PeerReport, 0, len(network.Peers))
		for _, peer := range network.Peers {
			if peer.Contacted || len(peer.Hosts) != 0 {
				peers = append(peers, peer)
			}
		}
		r.Networks[i].Peers = peers
	}
	if len(r.Networks) > 0 {
		r.Peers = r.Networks[0].Peers
	}
	return r
}

func (r *Report) brief() string {
	var forwarding, hosts int
	var details []string
	var machines strings.Builder
	for _, network := range r.Networks {
		if network.SourceError != "" {
			details = append(details, network.Name+" status unavailable")
		}
		for _, peer := range network.Peers {
			if len(peer.Hosts) > 0 {
				forwarding++
				hosts += len(peer.Hosts)
				fmt.Fprintf(&machines, "  %s  %s\n", peer.Name, strings.Join(peer.Hosts, ", "))
			}
		}
	}
	if r.LocalError != "" {
		details = append(details, "local routing table unavailable")
	}
	var outdated, overlap int
	for _, warning := range r.Warnings {
		if warning.Fix == snapshotFix {
			outdated++
		} else {
			overlap++
		}
	}
	if outdated > 0 {
		details = append(details, "NetBird snapshot may be outdated ("+plural(outdated, "warning")+")")
	}
	if overlap > 0 {
		details = append(details, plural(overlap, "address")+" skipped in overlapping VPN ranges")
	}
	line := "Peer routing: nothing forwarded"
	if forwarding > 0 {
		line = fmt.Sprintf("Peer routing: %s forwarding %s", plural(forwarding, "machine"), plural(hosts, "hostname"))
	}
	if len(details) != 0 {
		line += ". " + strings.Join(details, ", ") + ". Run spark-http-proxy peers status for details"
	}
	var b strings.Builder
	b.WriteString(line + ".\n")
	b.WriteString(machines.String())
	if r.certificateHostname != "" {
		writeCertificateHint(&b, r.certificateHostname)
	}
	return b.String()
}

var certificateHostnamePattern = regexp.MustCompile(`^[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?(?:\.[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?)*$`)

func firstCertificateHostname(routes []traefikapi.Route) string {
	for _, route := range routes {
		for _, host := range route.Hosts {
			if !host.IsRegexp && len(host.Value) <= 253 && certificateHostnamePattern.MatchString(host.Value) {
				return host.Value
			}
		}
	}
	return ""
}

func writeCertificateHint(b *strings.Builder, hostname string) {
	fmt.Fprintf(b, "  Over HTTPS each needs a certificate here, for example:\n    spark-http-proxy certs generate '%s'\n", hostname)
}

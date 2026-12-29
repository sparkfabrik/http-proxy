package main

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/sparkfabrik/http-proxy/pkg/netbird"
	"github.com/sparkfabrik/http-proxy/pkg/tailscale"
	"github.com/sparkfabrik/http-proxy/pkg/termfmt"
)

const noProxyHint = `"no proxy" means the device answered but does not run spark-http-proxy, or is off.`

// Render turns a cycle into the default plain report.
func (r *Report) Render() string {
	return r.render(time.Now(), false, false)
}

func (r *Report) render(now time.Time, color, all bool) string {
	var b, notes strings.Builder
	seenFixes := make(map[string]bool)
	addFix := func(lines []string, fix string) []string {
		if fix == "" || seenFixes[fix] {
			return lines
		}
		seenFixes[fix] = true
		return append(lines, fix)
	}
	fmt.Fprintln(&b, termfmt.Header.Render("Peer routing", color)+" · last cycle "+
		r.UpdatedAt.Format("15:04:05")+" ("+reportDuration(now.Sub(r.UpdatedAt))+" ago)")
	if r.LocalError != "" {
		writeReportBlock(&notes, termfmt.Error, color, "Local routing table",
			"The local routing table could not be read ("+r.LocalError+"). Previous peer routes were kept only for addresses that still passed this cycle's trust checks."+r.retryHint(),
			r.LocalFix)
	}

	networks := r.Networks
	if len(networks) == 0 {
		networks = []NetworkReport{{
			Name: tailscaleNetwork, Enabled: true, Trust: "same Tailscale user",
			Source: r.Source, SourceError: r.SourceError, Fix: tailscaleStatusFix, Peers: r.Peers,
		}}
	}
	hasNoProxy := false
	for _, network := range networks {
		fmt.Fprintln(&b)
		name := "Tailscale"
		if network.Name == netbirdNetwork {
			name = "NetBird"
		}
		if !network.Enabled {
			fmt.Fprintf(&b, "%s  disabled · enable with: spark-http-proxy peers enable %s\n",
				termfmt.Dim.Render("○ "+name, color), network.Name)
			continue
		}
		fmt.Fprintf(&b, "%s%senabled · trust: %s\n",
			termfmt.OK.Render("●", color)+" "+termfmt.Header.Render(name, color), networkHeadingGap(name), cleanText(network.trustText(r.UpdatedAt)))
		if network.Name == netbirdNetwork && network.SnapshotOwner != "" {
			indent := strings.Repeat(" ", utf8.RuneCountInString("● ")+len("Tailscale")+2)
			fmt.Fprintln(&b, indent+termfmt.Dim.Render("device list: "+snapshotLocation(), color))
			fmt.Fprintln(&b, indent+termfmt.Dim.Render("added or removed a device? run on each machine: spark-http-proxy peers login netbird", color))
		}

		var candidates, others, mobile []PeerReport
		for _, peer := range network.Peers {
			switch {
			case peer.outsideTrust():
				others = append(others, peer)
			case peer.State == mobileDevice:
				mobile = append(mobile, peer)
			case peer.Reason != "not probed this cycle" || len(peer.Hosts) != 0:
				candidates = append(candidates, peer)
			}
		}
		suffix := sharedDNSSuffix(candidates)
		var rows []PeerReport
		var noProxy, offline []string
		var nextCheck time.Time
		for _, peer := range candidates {
			if !all && peerStateLabel(peer) == netbird.Offline {
				offline = append(offline, shortName(peer.Name, suffix))
				continue
			}
			if !all && peerStateLabel(peer) == "no proxy" {
				noProxy = append(noProxy, shortName(peer.Name, suffix))
				if peer.RetryAt.After(r.UpdatedAt) && (nextCheck.IsZero() || peer.RetryAt.Before(nextCheck)) {
					nextCheck = peer.RetryAt
				}
			} else {
				rows = append(rows, peer)
			}
		}
		if all {
			rows = append(rows, mobile...)
			suffix = sharedDNSSuffix(rows)
		}
		if len(rows) != 0 {
			b.WriteString(peerTable(rows, suffix, r.UpdatedAt, color, false))
		}
		if len(offline) != 0 {
			slices.Sort(offline)
			line := strings.Join(offline, ", ") + ": offline on NetBird"
			if len(offline) > 3 {
				line = fmt.Sprintf("%d devices offline on NetBird · --all lists them", len(offline))
			}
			fmt.Fprintln(&b, "  "+termfmt.Dim.Render(cleanText(line), color))
		}
		if len(noProxy) != 0 {
			slices.Sort(noProxy)
			line := strings.Join(noProxy, ", ") + ": no proxy running"
			if len(noProxy) > 3 {
				line = fmt.Sprintf("%d machines without a running proxy", len(noProxy))
			}
			if !nextCheck.IsZero() {
				line += " (next check in " + reportDuration(nextCheck.Sub(r.UpdatedAt)) + ")"
			}
			if len(noProxy) > 3 {
				line += " · --all lists them"
			}
			fmt.Fprintln(&b, "  "+termfmt.Dim.Render(cleanText(line), color))
		}
		if network.SourceError == "" && r.LocalError == "" {
			fmt.Fprintln(&b, "  "+renderSummary(network.Name, candidates))
		}
		if all && len(others) != 0 {
			fmt.Fprintln(&b, "\n  "+termfmt.Header.Render("Outside trust", color))
			b.WriteString(peerTable(others, sharedDNSSuffix(others), r.UpdatedAt, color, true))
		}

		var problems, warnings, warningFixes []string
		if network.SourceError != "" {
			message := "Source failure (" + network.SourceError + ")."
			if r.RefreshInterval != "" {
				message += " Retried every " + r.RefreshInterval + "."
			}
			problems = addFix(append(problems, message), network.Fix)
		}
		for _, peer := range candidates {
			switch state := peerStateLabel(peer); state {
			case "no proxy":
				hasNoProxy = hasNoProxy || all
			case netbird.NotOnNetwork:
				warningFixes = addFix(warningFixes, "Check NetBird on the saved device.")
				warningFixes = addFix(warningFixes, snapshotFix)
			case netbird.SavedIPDiffers:
				warningFixes = addFix(warningFixes, snapshotFix)
			case overlapState:
				warnings = append(warnings, shortName(peer.Name, suffix)+" ("+peer.Address+"): "+peer.Reason)
				warningFixes = addFix(warningFixes, peer.Fix)
			case "proxy", "forwarding", viaNetBird:
				if peer.newerSnapshot {
					warnings = append(warnings, shortName(peer.Name, suffix)+" has a newer device list than this machine.")
					warningFixes = addFix(warningFixes, snapshotFix)
				}
			default:
				problems = addFix(problems, peer.Fix)
			}
			for _, rule := range peer.RejectedRules {
				problems = append(problems, "Rules refused for not naming a host on every alternative: "+shortName(peer.Name, suffix)+": "+rule)
				problems = addFix(problems, peer.Fix)
			}
		}
		if network.Name == netbirdNetwork {
			for _, warning := range r.Warnings {
				if warning.Peer == "" {
					warnings = append(warnings, warning.Message)
					warningFixes = addFix(warningFixes, warning.Fix)
				}
			}
		}
		writeReportBlock(&notes, termfmt.Error, color, name+" problems", problems...)
		writeReportBlock(&notes, termfmt.Warning, color, name+" warnings", append(warnings, warningFixes...)...)
	}
	b.WriteString(notes.String())
	if hasNoProxy {
		fmt.Fprintln(&b, "\n"+termfmt.Dim.Render(noProxyHint, color))
	}
	writeCollisions(&b, r.Collisions, color)
	if len(r.uncertified) != 0 {
		writeCertificateHint(&b, r.uncertified, color)
	}
	return b.String()
}

// writeCollisions says, once per pair of machines, where requests go and
// whether that is a problem.
func writeCollisions(b *strings.Builder, collisions []Collision, color bool) {
	type group struct {
		first Collision
		hosts []string
	}
	var groups []*group
	for _, c := range collisions {
		i := slices.IndexFunc(groups, func(g *group) bool {
			return g.first.ServedBy == c.ServedBy && g.first.ServedByNetwork == c.ServedByNetwork &&
				g.first.AlsoOn == c.AlsoOn && g.first.AlsoOnNetwork == c.AlsoOnNetwork
		})
		if i < 0 {
			groups = append(groups, &group{first: c})
			i = len(groups) - 1
		}
		if !slices.Contains(groups[i].hosts, c.Host) {
			groups[i].hosts = append(groups[i].hosts, c.Host)
		}
	}

	for _, g := range groups {
		c, count := g.first, plural(len(g.hosts), "hostname")
		if c.sameMachine {
			name := machineLabel(c.ServedBy)
			writeReportBlock(b, termfmt.Dim, color, name+" is reachable over both Tailscale and NetBird",
				count+" forwarded over "+networkTitle(c.ServedByNetwork)+". Nothing is broken.",
				"Its proxy is too old to be recognised as one machine. To clear this note, run there: spark-http-proxy upgrade")
			continue
		}
		winner, also := c.ServedBy, c.AlsoOn
		if c.ServedByNetwork != "" && c.ServedByNetwork != c.AlsoOnNetwork {
			winner += " (" + networkTitle(c.ServedByNetwork) + ")"
			also += " (" + networkTitle(c.AlsoOnNetwork) + ")"
		}
		title, fix := count+" on two machines: requests from here go to "+winner+", not to "+also,
			"To reach "+also+" instead, stop the container on "+winner+"."
		if c.ServedBy == localOwner {
			title = count + " on two machines: requests from here go to this machine, not to " + also
			fix = "To reach " + also + " instead, stop the container here."
		}
		writeReportBlock(b, termfmt.Warning, color, title, strings.Join(g.hosts, ", "), fix)
	}
}

func networkTitle(name string) string {
	if name == netbirdNetwork {
		return "NetBird"
	}
	return "Tailscale"
}

func networkHeadingGap(name string) string {
	return strings.Repeat(" ", len("Tailscale")+2-len(name))
}

func (network NetworkReport) trustText(cycle time.Time) string {
	switch {
	case network.Name == netbirdNetwork && network.SnapshotOwner != "":
		return fmt.Sprintf("%d saved devices of %s (saved %s ago)", network.snapshotDevices, network.SnapshotOwner,
			reportDuration(cycle.Sub(network.SnapshotCreatedAt)))
	case network.Source == "socket":
		return network.Trust + " · daemon socket"
	case network.Name == tailscaleNetwork && network.Source == "file":
		return network.Trust + " · status file"
	default:
		return network.Trust
	}
}

func (peer PeerReport) outsideTrust() bool {
	return peer.untrustedReason != "" || peer.Reason == tailscale.SkipOtherUser || peer.State == netbird.NotSaved ||
		peer.Reason == "NetBird device snapshot unavailable"
}

func peerTable(peers []PeerReport, suffix string, cycle time.Time, color, outside bool) string {
	slices.SortStableFunc(peers, func(a, b PeerReport) int {
		aProxy := a.Status == statusOK || len(a.Hosts) != 0
		bProxy := b.Status == statusOK || len(b.Hosts) != 0
		if aProxy != bProxy {
			if aProxy {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Name, b.Name)
	})
	last := "HOSTNAMES"
	if outside {
		last = "REASON"
	}
	headers := []string{"MACHINE", "ADDRESS", "STATE", last}
	for i, header := range headers {
		headers[i] = termfmt.Header.Render(header, color)
	}
	rows := [][]string{headers}
	for _, peer := range peers {
		style, state := peerState(peer, cycle)
		detail := strings.Join(peer.Hosts, ", ")
		if outside {
			state, style, detail = "· skipped", termfmt.Dim, peer.Reason
			if peer.untrustedReason != "" {
				detail = peer.untrustedReason + " · " + detail
			}
		}
		if detail == "" && style == termfmt.OK {
			detail = "—"
		}
		address := peer.Address
		if address == "" {
			address = "—"
		}
		row := []string{cleanText(shortName(peer.Name, suffix)), cleanText(address), style.Render(cleanText(state), color)}
		if detail != "" {
			row = append(row, cleanText(detail))
		}
		rows = append(rows, row)
	}
	return termfmt.Table("  ", rows)
}

func peerState(peer PeerReport, cycle time.Time) (termfmt.Style, string) {
	state := peerStateLabel(peer)
	switch state {
	case "forwarding", "proxy":
		return termfmt.OK, "✓ " + state
	case "no proxy":
		if wait := peer.RetryAt.Sub(cycle); wait > 0 {
			state += " (retry " + reportDuration(wait) + ")"
		}
		return termfmt.Dim, "· " + state
	case viaNetBird, mobileDevice, netbird.Offline:
		return termfmt.Dim, "· " + state
	case netbird.SavedIPDiffers, netbird.NotOnNetwork, overlapState:
		return termfmt.Warning, "! " + state
	default:
		return termfmt.Error, "✗ " + state
	}
}

func peerStateLabel(peer PeerReport) string {
	switch {
	case len(peer.Hosts) > 0:
		return "forwarding"
	case peer.Status == statusOK:
		return "proxy"
	}
	switch peer.State {
	case netbird.SavedIPDiffers, netbird.NotOnNetwork, netbird.Offline, overlapState, viaNetBird, mobileDevice:
		return peer.State
	}
	switch peer.Status {
	case statusNoProxy, statusUndeclared, statusUnreachable:
		return "no proxy"
	case statusSkipped:
		if peer.Reason == tailscale.SkipOffline {
			return "no proxy"
		}
		if peer.Reason != "" {
			return peer.Reason
		}
	}
	return peer.Status
}

func renderSummary(network string, peers []PeerReport) string {
	var running, hostnames int
	for _, peer := range peers {
		if peer.Status == statusOK || len(peer.Hosts) > 0 || peer.State == viaNetBird {
			running++
			hostnames += len(peer.Hosts)
		}
	}
	machines := plural(len(peers), "machine")
	if network == netbirdNetwork {
		machines = fmt.Sprintf("%d of your devices", len(peers))
	}
	proxies := fmt.Sprintf("%d run the proxy", running)
	if running == 1 {
		proxies = "1 runs the proxy"
	}
	forwarded := "nothing forwarded"
	if hostnames != 0 {
		forwarded = plural(hostnames, "hostname") + " forwarded"
	}
	return strings.Join([]string{machines, proxies, forwarded}, " · ")
}

func sharedDNSSuffix(peers []PeerReport) string {
	if len(peers) == 0 {
		return ""
	}
	first := strings.TrimSuffix(peers[0].Name, ".")
	for i := strings.IndexByte(first, '.'); i >= 0; {
		suffix := first[i:]
		if len(suffix) < 2 {
			break
		}
		shared := true
		for _, peer := range peers[1:] {
			name := strings.TrimSuffix(peer.Name, ".")
			if len(name) <= len(suffix) || !strings.EqualFold(name[len(name)-len(suffix):], suffix) {
				shared = false
				break
			}
		}
		if shared {
			return suffix
		}
		next := strings.IndexByte(first[i+1:], '.')
		if next < 0 {
			break
		}
		i += next + 1
	}
	return ""
}

func shortName(name, suffix string) string {
	if suffix != "" {
		name = strings.TrimSuffix(name, ".")
		return name[:len(name)-len(suffix)]
	}
	return name
}

func reportDuration(duration time.Duration) string {
	duration = max(0, duration.Round(time.Second))
	switch {
	case duration >= 24*time.Hour:
		return fmt.Sprintf("%dd", duration/(24*time.Hour))
	case duration >= time.Hour:
		return fmt.Sprintf("%dh", duration/time.Hour)
	case duration >= time.Minute:
		return fmt.Sprintf("%dm", duration/time.Minute)
	}
	value := duration.String()
	if strings.HasSuffix(value, "m0s") {
		value = strings.TrimSuffix(value, "0s")
	}
	if strings.HasSuffix(value, "h0m") {
		value = strings.TrimSuffix(value, "0m")
	}
	return value
}

func writeReportBlock(b *strings.Builder, style termfmt.Style, color bool, title string, lines ...string) {
	if len(lines) == 0 {
		return
	}
	fmt.Fprintln(b, "\n"+style.Render(title, color))
	for _, line := range lines {
		if line != "" {
			fmt.Fprintln(b, "  "+style.Render(cleanText(line), color))
		}
	}
}

func cleanText(value string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, value)
}

// snapshotLocation names the device list as the user sees it on the host. The
// service only knows the path inside its container, so compose passes the host
// directory in.
func snapshotLocation() string {
	dir := os.Getenv("HTTP_PROXY_HOST_STATE_DIR")
	if dir == "" {
		return "netbird-snapshot.json in the proxy state directory"
	}
	for _, home := range []string{"/home/", "/Users/"} {
		if rest, ok := strings.CutPrefix(dir, home); ok {
			if _, after, found := strings.Cut(rest, "/"); found {
				dir = "~/" + after
			}
			break
		}
	}
	return strings.TrimSuffix(dir, "/") + "/netbird-snapshot.json"
}

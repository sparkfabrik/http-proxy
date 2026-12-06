package main

import (
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/sparkfabrik/http-proxy/pkg/termfmt"
	"github.com/sparkfabrik/http-proxy/pkg/traefikapi"
)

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

func (r *Report) brief(color bool) string {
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
				fmt.Fprintf(&machines, "  %s  %s\n", cleanText(peer.Name), cleanText(strings.Join(peer.Hosts, ", ")))
			}
		}
	}
	if r.LocalError != "" {
		details = append(details, "local routing table unavailable")
	}
	var outdated, overlap int
	for _, warning := range r.Warnings {
		if warning.untrusted {
			continue
		}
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
	style := termfmt.Dim
	if forwarding > 0 {
		style = termfmt.OK
	}
	var b strings.Builder
	b.WriteString(style.Render(line+".", color))
	if len(details) != 0 {
		b.WriteString(" " + termfmt.Warning.Render(strings.Join(details, ", ")+".", color) + " Run spark-http-proxy peers status for details.")
	}
	b.WriteByte('\n')
	b.WriteString(machines.String())
	if r.certificateHostname != "" {
		writeCertificateHint(&b, r.certificateHostname, color)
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

func writeCertificateHint(b *strings.Builder, hostname string, color bool) {
	fmt.Fprintf(b, "  %s\n    spark-http-proxy certs generate '%s'\n",
		termfmt.Header.Render("Over HTTPS each needs a certificate here, for example:", color), hostname)
}

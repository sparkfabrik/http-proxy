package main

import (
	"fmt"
	"os"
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

// summaryStateFile holds the forwarded hostnames used by the hosts command.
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

// status renders the peer rows for the host CLI. The caller supplies its
// executable name in place of {{cli}} without parsing the report.
func (r *Report) status(color, historical bool) string {
	var rows [][]string
	for _, network := range r.Networks {
		name, noun := "Tailscale", "machine"
		if network.Name == netbirdNetwork {
			name, noun = "NetBird", "device"
		}
		style, mark, message := r.networkStatus(network, noun)
		if historical {
			style, mark = termfmt.Dim, "○"
			message += " · not current"
		}
		rows = append(rows, []string{fmt.Sprintf("%-11s", name), style.Render(mark, color) + " " + cleanText(message)})
	}
	if len(rows) == 0 {
		return ""
	}
	text := termfmt.Table("", rows)
	if len(r.uncertified) != 0 {
		text += fmt.Sprintf("             HTTPS needs a certificate here · {{cli}} certs generate '%s'\n", certificateDomains(r.uncertified)[0])
	}
	return text
}

func (r *Report) networkStatus(network NetworkReport, noun string) (termfmt.Style, string, string) {
	switch {
	case !network.Enabled:
		return termfmt.Dim, "○", "disabled · enable with: {{cli}} peers enable " + network.Name
	case network.SourceError != "":
		return termfmt.Error, "✗", "status unavailable · " + strings.ReplaceAll(network.Fix, "spark-http-proxy", "{{cli}}")
	case r.LocalError != "":
		return termfmt.Error, "✗", "local routing table unavailable · " + strings.ReplaceAll(r.LocalFix, "spark-http-proxy", "{{cli}}")
	}

	var proxies, hosts int
	var eligible []PeerReport
	var machines []string
	var warning bool
	var problemFix string
	for _, peer := range network.Peers {
		if peer.outsideTrust() || peer.State == mobileDevice {
			continue
		}
		eligible = append(eligible, peer)
		if len(peer.Hosts) != 0 || peer.Status == statusOK || peer.State == viaNetBird {
			proxies++
		}
		hosts += len(peer.Hosts)
		style, _ := peerState(peer, r.UpdatedAt)
		if style == termfmt.Error && problemFix == "" {
			problemFix = peer.Fix
		}
		warning = warning || style == termfmt.Warning || style == termfmt.Error || len(peer.RejectedRules) != 0 || peer.newerSnapshot
	}
	for _, entry := range r.Warnings {
		warning = warning || network.Name == netbirdNetwork && entry.Peer == ""
	}
	suffix := sharedDNSSuffix(eligible)
	for _, peer := range eligible {
		if len(peer.Hosts) != 0 {
			machines = append(machines, shortName(peer.Name, suffix))
		}
	}
	slices.Sort(machines)
	machines = slices.Compact(machines)

	message := plural(proxies, noun) + " run the proxy · no hostnames shared with you"
	if proxies == 1 {
		message = plural(proxies, noun) + " runs the proxy · no hostnames shared with you"
	}
	if hosts != 0 {
		message = plural(hosts, "hostname") + " from " + strings.Join(machines, ", ")
	}
	if problemFix != "" {
		return termfmt.Error, "✗", message + " · " + strings.ReplaceAll(problemFix, "spark-http-proxy", "{{cli}}")
	}
	if warning {
		return termfmt.Warning, "!", message + " · discovery warnings"
	}
	return termfmt.OK, "●", message
}

var certificateHostnamePattern = regexp.MustCompile(`^[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?(?:\.[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?)*$`)

func certificateHostnames(routes []traefikapi.Route) []string {
	var hostnames []string
	for _, route := range routes {
		for _, host := range route.Hosts {
			if !host.IsRegexp && len(host.Value) <= 253 && certificateHostnamePattern.MatchString(host.Value) {
				hostnames = append(hostnames, host.Value)
			}
		}
	}
	return hostnames
}

// certificateNames are the names of the certificates this proxy serves. The
// certs command names each file after its domain, and the entrypoint lists the
// files here, so the certificates themselves need not be readable.
func (d *discovery) certificateNames() []string {
	data, err := os.ReadFile(filepath.Join(d.config.TraefikDynamicDir, "auto-tls.yml"))
	if err != nil {
		return nil
	}
	var names []string
	for line := range strings.Lines(string(data)) {
		if _, file, found := strings.Cut(line, "certFile:"); found {
			name := strings.TrimSuffix(filepath.Base(strings.TrimSpace(file)), ".pem")
			names = append(names, strings.ReplaceAll(name, "_wildcard_", "*"))
		}
	}
	return names
}

// certified applies the rule browsers do: a wildcard matches one label.
func certified(hostname string, certificates []string) bool {
	_, parent, _ := strings.Cut(hostname, ".")
	return slices.ContainsFunc(certificates, func(name string) bool {
		return strings.EqualFold(name, hostname) || strings.EqualFold(name, "*."+parent)
	})
}

// certificateDomains are the fewest domains to generate for the hostnames: a
// wildcard where several share a parent. Browsers reject one directly under a
// top-level domain, so those hostnames stay as they are.
func certificateDomains(hostnames []string) []string {
	siblings := make(map[string]int)
	for _, hostname := range hostnames {
		_, parent, _ := strings.Cut(hostname, ".")
		siblings[parent]++
	}
	var domains []string
	for _, hostname := range hostnames {
		domain := hostname
		if _, parent, _ := strings.Cut(hostname, "."); siblings[parent] > 1 && strings.Contains(parent, ".") {
			domain = "*." + parent
		}
		if !slices.Contains(domains, domain) {
			domains = append(domains, domain)
		}
	}
	return domains
}

func writeCertificateHint(b *strings.Builder, hostnames []string, color bool) {
	fmt.Fprintf(b, "\n%s\n", termfmt.Warning.Render(
		"Browsers show a security warning on https:// for "+plural(len(hostnames), "hostname")+": no certificate on this machine", color))
	for _, domain := range certificateDomains(hostnames) {
		fmt.Fprintf(b, "  spark-http-proxy certs generate '%s'\n", domain)
	}
}

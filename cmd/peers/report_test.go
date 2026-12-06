package main

import (
	"github.com/sparkfabrik/http-proxy/pkg/netbird"
	"strings"
	"testing"
	"time"

	"github.com/sparkfabrik/http-proxy/pkg/config"
	"github.com/sparkfabrik/http-proxy/pkg/traefikapi"
)

func TestStatusShowsForwardedMachinesAndCertificateExample(t *testing.T) {
	cfg := &config.TailscaleConfig{Enabled: true}
	probe := &fakeProbe{routes: map[string][]traefikapi.Route{
		"http://http-proxy:8080": {hostRoute("local.loc")},
		peerURL("100.64.0.2"):    {wildcardRoute("^.*[.]remote[.]loc$"), hostRoute("local.loc"), hostRoute("app.loc"), hostRoute("api.loc")},
		peerURL("100.64.0.3"):    {hostRoute("docs.loc")},
	}}
	d := testDiscovery(t, cfg, fakeSource{document: tailnetStatus}, probe)
	report := d.runCycle(t.Context())
	wantCommand := "spark-http-proxy certs generate 'app.loc'"
	for _, out := range []string{report.render(report.UpdatedAt, false, true), report.Render()} {
		for _, want := range []string{
			"machine-b", "app.loc, api.loc", "machine-c", "docs.loc",
			"Over HTTPS each needs a certificate here, for example:", wantCommand,
		} {
			if !strings.Contains(out, want) {
				t.Errorf("report lacks %q:\n%s", want, out)
			}
		}
	}
	requireReportText(t, report.status(false, false),
		"Tailscale    ● 4 hostnames from machine-b, machine-c",
		"HTTPS needs a certificate here · {{cli}} certs generate 'app.loc'")
	requireReportText(t, report.status(false, true),
		"Tailscale    ○ 4 hostnames from machine-b, machine-c · not current",
		"NetBird      ○ disabled · enable with: {{cli}} peers enable netbird · not current")
}

func TestStatusSaysNothingForwardedWithoutCertificateAdvice(t *testing.T) {
	cfg := &config.TailscaleConfig{Enabled: true}
	probe := &fakeProbe{routes: map[string][]traefikapi.Route{"http://http-proxy:8080": nil}}
	d := testDiscovery(t, cfg, fakeSource{document: tailnetStatus}, probe)
	report := d.runCycle(t.Context())
	requireReportText(t, report.status(false, false),
		"Tailscale    ● 0 machines run the proxy · no hostnames shared with you")
	if got := report.Render(); strings.Contains(got, "certs generate") {
		t.Errorf("report suggests a certificate without forwarding:\n%s", got)
	}
}

func TestStatusShowsPerNetworkProblemsAndWarnings(t *testing.T) {
	r := Report{Networks: []NetworkReport{
		{Name: tailscaleNetwork, Enabled: true, SourceError: "status file missing",
			Fix: "Run spark-http-proxy peers refresh."},
		{Name: netbirdNetwork, Enabled: true, Peers: []PeerReport{
			{Name: "desktop", Status: statusOK, newerSnapshot: true},
		}},
	}}
	requireReportText(t, r.status(false, false),
		"Tailscale    ✗ status unavailable · Run {{cli}} peers refresh.",
		"NetBird      ! 1 device runs the proxy · no hostnames shared with you · discovery warnings")
	requireReportText(t, r.status(true, false),
		"Tailscale    \x1b[31m✗\x1b[0m", "NetBird      \x1b[33m!\x1b[0m")
	r.Networks[0].SourceError = ""
	r.LocalError = "connection refused"
	r.LocalFix = "Check spark-http-proxy logs traefik."
	requireReportText(t, r.status(false, false),
		"Tailscale    ✗ local routing table unavailable · Check {{cli}} logs traefik.")
}

func TestCertificateExampleRequiresALiteralHostname(t *testing.T) {
	routes := []traefikapi.Route{
		wildcardRoute("remote.loc"),
		hostRoute("bad'hostname.loc"),
	}
	if got := firstCertificateHostname(routes); got != "" {
		t.Errorf("certificate example used an invalid or non-literal hostname %q", got)
	}
}

func TestRenderBothNetworks(t *testing.T) {
	cycle := time.Date(2026, 12, 6, 14, 45, 41, 0, time.UTC)
	retry := cycle.Add(time.Minute)
	proxy := func(name, address string) PeerReport {
		return PeerReport{Name: name, Address: address, Status: statusOK, Contacted: true}
	}
	noProxy := func(name, address string) PeerReport {
		return PeerReport{Name: name, Address: address, Status: statusUnreachable, RetryAt: retry}
	}
	r := Report{UpdatedAt: cycle, Networks: []NetworkReport{
		{Name: tailscaleNetwork, Enabled: true, Source: "socket", Trust: "same Tailscale user",
			Peers: []PeerReport{
				proxy("arch-desktop.peers.example.com", "100.126.69.71"),
				noProxy("GL-MT6000.peers.example.com", "100.104.57.105"),
				{Name: "build-node.peers.example.com", Address: "100.110.0.13", Status: statusUnreachable, RetryAt: cycle.Add(40 * time.Minute)},
				noProxy("laptop.peers.example.com", "100.110.0.14"),
				noProxy("media-pc.peers.example.com", "100.110.0.15"),
				noProxy("travel-router.peers.example.com", "100.110.0.16"),
				{Name: "guest.other.example.com", Address: "100.110.0.17", Status: statusSkipped, Reason: "belongs to another user"},
				{Name: "overlap-guest.other.example.com", Address: "100.80.0.1", Status: statusSkipped,
					State: overlapState, Reason: "address is in both ranges", untrustedReason: "belongs to another user"},
			}},
		{Name: netbirdNetwork, Enabled: true, SnapshotOwner: "developer@example.com", SnapshotCreatedAt: cycle.Add(-time.Minute),
			snapshotDevices: 5, Peers: []PeerReport{
				proxy("arch-desktop.netbird.example.com", "10.250.99.171"),
				noProxy("dev-laptop.netbird.example.com", "10.250.137.3"),
				noProxy("build-node.netbird.example.com", "10.250.137.4"),
				noProxy("workstation.netbird.example.com", "10.250.137.5"),
				{Name: "visitor.netbird.example.com", Address: "10.250.137.6", Status: statusSkipped,
					State: "not in the device snapshot", Reason: "not in the device snapshot"},
			}},
	}}
	now := cycle.Add(12 * time.Second)
	plain := r.render(now, false, false)
	requireReportText(t, plain, "last cycle 14:45:41 (12s ago)", "daemon socket",
		"5 saved devices of developer@example.com (saved 1m ago)", "✓ proxy",
		"5 machines without a running proxy (next check in 1m) · --all lists them",
		"build-node, dev-laptop, workstation: no proxy running (next check in 1m)",
		"6 machines · 1 runs the proxy · nothing forwarded", "4 of your devices · 1 runs the proxy · nothing forwarded")
	for _, hidden := range []string{"guest", "visitor", "Outside trust", "not contacted", "100.104.57.105", "· no proxy (retry 1m)", ".peers.example.com", ".netbird.example.com", "\x1b"} {
		if strings.Contains(plain, hidden) {
			t.Errorf("default report contains %q:\n%s", hidden, plain)
		}
	}
	if strings.Count(plain, "MACHINE") != 2 || strings.Contains(plain, noProxyHint) {
		t.Errorf("expected two tables and no hint:\n%s", plain)
	}
	all := r.render(now, false, true)
	requireReportText(t, all, noProxyHint, "100.104.57.105", "· no proxy (retry 1m)", "guest", "visitor", "belongs to another user · address is in both ranges", "not in the device snapshot")
	if strings.Count(all, "Outside trust") != 2 || strings.Count(all, "MACHINE") != 4 {
		t.Errorf("expected two additional tables:\n%s", all)
	}
	colored := r.render(now, true, false)
	requireReportText(t, colored, "\x1b[32m✓ proxy\x1b[0m", "\x1b[2m5 machines without a running proxy", "\x1b[1mMACHINE\x1b[0m")
	t.Logf("\n%s", plain)
}

func TestRenderProblemsAndDisabledNetwork(t *testing.T) {
	r := Report{UpdatedAt: time.Now(), RefreshInterval: "10s", LocalError: "connection refused",
		LocalFix: "Run spark-http-proxy peers refresh.", Networks: []NetworkReport{
			{Name: tailscaleNetwork, Enabled: true, SourceError: "status file missing", Fix: tailscaleStatusFix},
			{Name: netbirdNetwork},
		}}
	plain := r.Render()
	requireReportText(t, plain, "Tailscale problems", "Source failure (status file missing). Retried every 10s.",
		tailscaleStatusFix, "Previous peer routes were kept only for addresses that still passed",
		"The next attempt", r.LocalFix, "○ NetBird  disabled · enable with: spark-http-proxy peers enable netbird")
	if strings.Contains(plain, "MACHINE") || strings.Contains(plain, "nothing forwarded") {
		t.Errorf("failed cycle shows a successful result:\n%s", plain)
	}
	requireReportText(t, r.render(r.UpdatedAt, true, false), "\x1b[31mTailscale problems\x1b[0m")
}

func TestRenderRowStatesAndCollisions(t *testing.T) {
	r := Report{UpdatedAt: time.Now(), Peers: []PeerReport{
		{Name: "laptop", Status: statusOK, Hosts: []string{"app.loc"}},
		{Name: "desktop", Status: statusNoProxy},
		{Name: "phone", Status: statusSkipped, Reason: "no IPv4 tailnet address", Fix: tailscaleStatusFix},
	}, Collisions: []Collision{{Host: "shared.loc", ServedBy: "local", AlsoOn: "laptop"}}}
	plain := r.Render()
	requireReportText(t, plain, "✓ forwarding", "desktop: no proxy running", "✗ no IPv4 tailnet address", tailscaleStatusFix,
		"shared.loc is served by local, and also offered by laptop",
		"3 machines · 1 runs the proxy · 1 hostname forwarded")
	if strings.Contains(plain, "(retry") {
		t.Errorf("report claims a retry without a retry time:\n%s", plain)
	}
}

func TestSharedDNSSuffix(t *testing.T) {
	peers := []PeerReport{{Name: "desktop.eu.example.org."}, {Name: "laptop.US.Example.org"}}
	suffix := sharedDNSSuffix(peers)
	if suffix != ".example.org" || shortName(peers[0].Name, suffix) != "desktop.eu" || shortName(peers[1].Name, suffix) != "laptop.US" {
		t.Errorf("unexpected suffix %q or short names", suffix)
	}
	peers = append(peers, PeerReport{Name: "router"})
	if suffix := sharedDNSSuffix(peers); suffix != "" {
		t.Errorf("mixed names have a shared suffix %q", suffix)
	}
}

func requireReportText(t *testing.T, report string, values ...string) {
	t.Helper()
	for _, value := range values {
		if !strings.Contains(report, value) {
			t.Errorf("report lacks %q:\n%s", value, report)
		}
	}
}

func TestOfflineDevicesCollapseIntoOneLine(t *testing.T) {
	cycle := time.Date(2026, 12, 6, 14, 45, 41, 0, time.UTC)
	r := Report{UpdatedAt: cycle, Networks: []NetworkReport{
		{Name: tailscaleNetwork},
		{Name: netbirdNetwork, Enabled: true, SnapshotOwner: "developer@example.com", SnapshotCreatedAt: cycle, snapshotDevices: 3,
			Peers: []PeerReport{
				{Name: "laptop.netbird.example.com", Address: "10.250.0.2", Status: statusSkipped, State: netbird.Offline, Reason: netbird.Offline},
				{Name: "tablet.netbird.example.com", Address: "10.250.0.3", Status: statusSkipped, State: netbird.Offline, Reason: netbird.Offline},
			}},
	}}
	plain := r.render(cycle, false, false)
	if !strings.Contains(plain, "laptop, tablet: offline on NetBird") || strings.Contains(plain, "MACHINE") {
		t.Errorf("offline devices were not collapsed into one line:\n%s", plain)
	}
	if all := r.render(cycle, false, true); !strings.Contains(all, "· offline on NetBird") {
		t.Errorf("--all lost the offline rows:\n%s", all)
	}
}

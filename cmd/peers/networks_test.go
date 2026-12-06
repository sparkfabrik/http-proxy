package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/sparkfabrik/http-proxy/pkg/config"
	"github.com/sparkfabrik/http-proxy/pkg/tailscale"
	"github.com/sparkfabrik/http-proxy/pkg/traefikapi"
)

const nbStatus = `{
	"daemonStatus":"Connected",
	"netbirdIp":"10.12.0.1/16",
	"management":{"url":"https://vpn.test"},
	"peers":{"total":3,"details":[
		{"fqdn":"machine-b","netbirdIp":"10.12.0.2"},
		{"fqdn":"changed","netbirdIp":"10.12.0.3"},
		{"fqdn":"unknown","netbirdIp":"10.12.0.4"}
	]}
}`

const nbSnapshot = `{
	"owner":"Paolo","userId":"subject","managementUrl":"https://vpn.test",
	"createdAt":%q,"devices":[
		{"name":"machine-b","ip":"10.12.0.2"},
		{"name":"changed","ip":"10.12.0.9"},
		{"name":"absent","ip":"10.12.0.8"}
	]
}`

func configureNetBird(t *testing.T, d *discovery, enabled bool, status, snapshot string) {
	t.Helper()
	dir := t.TempDir()
	d.netbird = config.NetBirdConfig{
		Enabled: enabled, StatusFile: filepath.Join(dir, "status.json"), StatusMaxAge: 10 * time.Minute,
		SnapshotFile: filepath.Join(dir, "snapshot.json"),
	}
	writePeerFixture(t, d.netbird.StatusFile, status)
	writePeerFixture(t, d.netbird.SnapshotFile, fmt.Sprintf(snapshot, time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)))
}

func writePeerFixture(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func networkPeer(t *testing.T, network NetworkReport, name string) PeerReport {
	t.Helper()
	for _, peer := range network.Peers {
		if peer.Name == name {
			return peer
		}
	}
	t.Fatalf("no %s peer %q in %+v", network.Name, name, network.Peers)
	return PeerReport{}
}

func TestBothNetworksShareOwnershipAndReportTrust(t *testing.T) {
	probe := &fakeProbe{
		routes: map[string][]traefikapi.Route{
			"http://http-proxy:8080": {hostRoute("local.loc")},
			peerURL("100.64.0.2"):    {hostRoute("ts.loc"), hostRoute("shared.loc")},
			peerURL("100.64.0.3"):    nil,
			peerURL("10.12.0.2"):     {hostRoute("nb.loc"), hostRoute("shared.loc"), hostRoute("local.loc")},
			peerURL("10.12.0.3"):     {hostRoute("invalid.loc")},
			peerURL("10.12.0.4"):     {hostRoute("unknown.loc")},
		},
	}
	cfg := &config.TailscaleConfig{Enabled: true, Source: config.TailscaleSourceFile}
	d := testDiscovery(t, cfg, fakeSource{document: tailnetStatus}, probe)
	configureNetBird(t, d, true, nbStatus, nbSnapshot)
	now := time.Now().UTC()
	d.now = func() time.Time { return now }
	writePeerFixture(t, d.netbird.SnapshotFile, fmt.Sprintf(nbSnapshot, now.Add(-365*24*time.Hour).Format(time.RFC3339Nano)))
	report := d.runCycle(t.Context())
	wantCalls := []string{cfg.LocalAPIURL, peerURL("100.64.0.2"), peerURL("100.64.0.3"), peerURL("10.12.0.2")}
	if len(probe.calls) != len(wantCalls) {
		t.Fatalf("probes = %v, want only verified peers and local proxy", probe.calls)
	}
	for _, call := range wantCalls {
		if !slices.Contains(probe.calls, call) {
			t.Errorf("missing probe %s in %v", call, probe.calls)
		}
	}
	if len(report.Collisions) != 2 {
		t.Errorf("collisions = %+v, want local and cross-network collisions", report.Collisions)
	}
	for _, file := range []string{"tailscale-peer-machine-b.yaml", "tailscale-peer-netbird--machine-b.yaml"} {
		if _, err := os.Stat(filepath.Join(cfg.TraefikDynamicDir, file)); err != nil {
			t.Errorf("missing separate config %q: %v", file, err)
		}
	}

	if err := d.writeReport(report); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(cfg.StateFile)
	if err != nil {
		t.Fatal(err)
	}
	var saved Report
	if err := json.Unmarshal(raw, &saved); err != nil {
		t.Fatal(err)
	}
	ts, nb := saved.Networks[0], saved.Networks[1]
	if ts.Name != "tailscale" || ts.Trust == "" || nb.Name != "netbird" || nb.Trust == "" ||
		nb.SnapshotOwner != "Paolo" || nb.SnapshotAge != "8760h0m0s" || nb.NotContacted != 2 {
		t.Fatalf("network report = %+v", saved.Networks)
	}
	for _, tc := range []struct {
		network     NetworkReport
		name, state string
	}{
		{ts, "machine-c", "proxy no hostnames"},
		{nb, "machine-b", "forwarding"},
		{nb, "changed", "saved IP differs"},
		{nb, "absent", "not on the network"},
	} {
		if p := networkPeer(t, tc.network, tc.name); p.State != tc.state {
			t.Errorf("peer %+v, want state %q", p, tc.state)
		}
	}
	out := report.Render()
	for _, want := range []string{"Tailscale", "NetBird", "saved devices of Paolo", "3 of your devices", "forwarding", "saved IP differs", "not on the network", "peers login netbird", "machine-b (netbird)", "machine-b (tailscale)"} {
		if !strings.Contains(out, want) {
			t.Errorf("report lacks %q:\n%s", want, out)
		}
	}
}

func TestInstallationDuplicateUsesNetBirdAndLegacyDoesNotMerge(t *testing.T) {
	for _, legacy := range []bool{false, true} {
		t.Run(fmt.Sprintf("legacy=%v", legacy), func(t *testing.T) {
			probe := &fakeProbe{routes: map[string][]traefikapi.Route{
				"http://http-proxy:8080": nil,
				peerURL("100.64.0.2"):    {hostRoute("ts.loc")},
				peerURL("10.12.0.2"):     {hostRoute("nb.loc")},
			}}
			if !legacy {
				probe.installationIDs = map[string]string{
					peerURL("100.64.0.2"): "installation-a",
					peerURL("10.12.0.2"):  "installation-a",
				}
			}
			cfg := &config.TailscaleConfig{Enabled: true}
			d := testDiscovery(t, cfg, fakeSource{document: tailnetStatus}, probe)
			configureNetBird(t, d, true, nbStatus, nbSnapshot)

			report := d.runCycle(t.Context())
			nb := networkPeer(t, report.Networks[1], "machine-b")
			if !slices.Equal(nb.Hosts, []string{"nb.loc"}) {
				t.Fatalf("NetBird report = %+v", nb)
			}
			ts := networkPeer(t, report.Networks[0], "machine-b")
			if legacy {
				if !slices.Equal(ts.Hosts, []string{"ts.loc"}) {
					t.Fatalf("legacy Tailscale report = %+v", ts)
				}
			} else if ts.State != viaNetBird || !ts.Contacted || len(ts.Hosts) != 0 || !strings.Contains(report.Render(), viaNetBird) {
				t.Fatalf("duplicate Tailscale report = %+v", ts)
			}
			if retry := networkPeer(t, report.Networks[0], "machine-c"); retry.State != "no proxy/retry" || retry.RetryAt.IsZero() || retry.Fix == "" {
				t.Fatalf("retry report = %+v", retry)
			}
		})
	}
}

func TestOverlapUsesBothStatusesEvenWithOneRoutingNetworkDisabled(t *testing.T) {
	for _, disabled := range []string{"", tailscaleNetwork, netbirdNetwork} {
		t.Run("disabled="+disabled, func(t *testing.T) {
			probe := &fakeProbe{routes: map[string][]traefikapi.Route{
				"http://http-proxy:8080": nil,
				peerURL("100.64.0.2"):    {hostRoute("ts.loc")},
				peerURL("100.64.0.32"):   {hostRoute("outside.loc")},
				peerURL("100.64.0.10"):   {hostRoute("nb.loc")},
			}}
			tsStatus := `{"BackendState":"Running","Self":{"UserID":1},
				"Peer":{
					"overlap":{"HostName":"inside","Online":true,"UserID":1,"TailscaleIPs":["100.64.0.2"]},
					"other-user":{"HostName":"other-user","Online":true,"UserID":2,"TailscaleIPs":["100.64.0.11"]},
					"outside":{"HostName":"outside","Online":true,"UserID":1,"TailscaleIPs":["100.64.0.32"]}
				}}`
			cfg := &config.TailscaleConfig{Enabled: disabled != tailscaleNetwork}
			d := testDiscovery(t, cfg, fakeSource{document: tsStatus}, probe)
			status := `{"daemonStatus":"Connected","netbirdIp":"100.64.0.1/28","management":{"url":"https://vpn.test"},
				"peers":{"total":1,"details":[{"fqdn":"machine-b","netbirdIp":"100.64.0.10"}]}}`
			snapshot := strings.ReplaceAll(nbSnapshot, "10.12.0.", "100.64.0.")
			snapshot = strings.ReplaceAll(snapshot, "100.64.0.2", "100.64.0.10")
			configureNetBird(t, d, disabled != netbirdNetwork, status, snapshot)

			if disabled == tailscaleNetwork {
				path := filepath.Join(t.TempDir(), "tailscale.json")
				writePeerFixture(t, path, tsStatus)
				d.overlapSource = tailscale.NewFileSource(path, time.Minute)
				d.source = fakeSource{err: os.ErrNotExist}
			}

			report := d.runCycle(t.Context())
			if slices.Contains(probe.calls, peerURL("100.64.0.2")) || slices.Contains(probe.calls, peerURL("100.64.0.10")) {
				t.Fatalf("overlapping address was probed: %v", probe.calls)
			}
			if disabled != tailscaleNetwork {
				peer := networkPeer(t, report.Networks[0], "inside")
				if peer.State != overlapState || !strings.Contains(peer.Reason, "100.64.0.0/28") || peer.Fix == "" {
					t.Errorf("Tailscale overlap result = %+v", peer)
				}
				if strings.Contains(report.Render(), "other-user") || slices.Contains(probe.calls, peerURL("100.64.0.11")) {
					t.Errorf("untrusted overlapping peer reached the default view or was probed: %v", probe.calls)
				}
				requireReportText(t, report.render(report.UpdatedAt, false, true), "other-user", "belongs to another user · address is in both")
				if !slices.Contains(probe.calls, peerURL("100.64.0.32")) {
					t.Errorf("non-overlapping Tailscale peer was skipped: %v", probe.calls)
				}
			}
			if disabled != netbirdNetwork {
				peer := networkPeer(t, report.Networks[1], "machine-b")
				if peer.State != overlapState || !strings.Contains(report.Render(), overlapState) {
					t.Errorf("NetBird overlap result = %+v", peer)
				}
			}
		})
	}
}

func TestUntrustedRoutesWithdrawDuringLocalAPIFailure(t *testing.T) {
	for _, failure := range []string{"snapshot missing", "server mismatch", "status stale", "status malformed", "tailscale unavailable", "overlap"} {
		t.Run(failure, func(t *testing.T) {
			probe := &fakeProbe{routes: map[string][]traefikapi.Route{
				"http://http-proxy:8080": nil,
				peerURL("100.64.0.2"):    {hostRoute("ts.loc")},
				peerURL("10.12.0.2"):     {hostRoute("nb.loc")},
			}}
			cfg := &config.TailscaleConfig{Enabled: true}
			d := testDiscovery(t, cfg, fakeSource{document: tailnetStatus}, probe)
			configureNetBird(t, d, true, nbStatus, nbSnapshot)
			d.runCycle(t.Context())

			tsFile := filepath.Join(cfg.TraefikDynamicDir, "tailscale-peer-machine-b.yaml")
			nbFile := filepath.Join(cfg.TraefikDynamicDir, "tailscale-peer-netbird--machine-b.yaml")
			for _, file := range []string{tsFile, nbFile} {
				if _, err := os.Stat(file); err != nil {
					t.Fatal(err)
				}
			}
			withdraw, keep := nbFile, tsFile
			switch failure {
			case "snapshot missing":
				if err := os.Remove(d.netbird.SnapshotFile); err != nil {
					t.Fatal(err)
				}
			case "server mismatch":
				writePeerFixture(t, d.netbird.StatusFile, strings.Replace(nbStatus, "https://vpn.test", "https://other.test", 1))
			case "status stale":
				keep = ""
				old := time.Now().Add(-24 * time.Hour)
				if err := os.Chtimes(d.netbird.StatusFile, old, old); err != nil {
					t.Fatal(err)
				}
			case "status malformed":
				keep = ""
				writePeerFixture(t, d.netbird.StatusFile, "{")
			case "tailscale unavailable":
				d.source = fakeSource{err: os.ErrNotExist}
				withdraw, keep = tsFile, nbFile
			case "overlap":
				writePeerFixture(t, d.netbird.StatusFile, strings.ReplaceAll(nbStatus, "10.12.0.", "100.64.0."))
				keep = ""
			}

			probe.calls = nil
			probe.errs = map[string]error{cfg.LocalAPIURL: traefikapi.ErrUnreachable}
			report := d.runCycle(t.Context())
			if report.LocalError == "" || !slices.Equal(probe.calls, []string{cfg.LocalAPIURL}) {
				t.Fatalf("aborted cycle = %+v, calls %v", report, probe.calls)
			}
			if _, err := os.Stat(withdraw); !os.IsNotExist(err) {
				t.Errorf("untrusted route survived: %s (%v)", withdraw, err)
			}
			if keep != "" {
				if _, err := os.Stat(keep); err != nil {
					t.Errorf("verified route was withdrawn: %s (%v)", keep, err)
				}
			} else if _, err := os.Stat(tsFile); !os.IsNotExist(err) {
				t.Errorf("newly overlapping Tailscale route survived: %v", err)
			}
			if failure != "tailscale unavailable" && failure != "overlap" && (report.Networks[1].SourceError == "" || report.Networks[1].Fix == "") {
				t.Errorf("NetBird source problem was not reported: %+v", report.Networks[1])
			}
		})
	}
}

func TestHiddenNetBirdStatusShowsProfileClaimHint(t *testing.T) {
	cfg := &config.TailscaleConfig{}
	probe := &fakeProbe{routes: map[string][]traefikapi.Route{"http://http-proxy:8080": nil}}
	d := testDiscovery(t, cfg, fakeSource{err: os.ErrNotExist}, probe)
	status := `{"daemonStatus":"Connected","netbirdIp":"","management":{"url":""},"peers":{"total":0,"details":null}}`
	configureNetBird(t, d, true, status, nbSnapshot)
	report := d.runCycle(t.Context())
	want := "Run sudo netbird profile claim default, then spark-http-proxy peers refresh."
	if got := report.Networks[1].Fix; got != want || !strings.Contains(report.Render(), want) {
		t.Errorf("hidden status hint = %q, want %q in both reports", got, want)
	}
}

func TestUnknownNetBirdRangeWithdrawsTailscaleRoutesInsideCGNAT(t *testing.T) {
	for _, tt := range []struct {
		name       string
		want       string
		shouldSkip bool
	}{
		{name: "hidden", want: "profile claim default", shouldSkip: true},
		{name: "stale", want: "freshness window", shouldSkip: true},
		{name: "malformed", want: "decode NetBird status", shouldSkip: true},
		{name: "unreadable", want: "decode NetBird status", shouldSkip: true},
		{name: "marker", want: "status is unavailable", shouldSkip: true},
		{name: "disconnected"},
		{name: "absent"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			probe := &fakeProbe{routes: map[string][]traefikapi.Route{
				"http://http-proxy:8080": nil,
				peerURL("100.64.0.2"):    {hostRoute("inside.loc")},
				peerURL("192.0.2.3"):     {hostRoute("outside.loc")},
			}}
			cfg := &config.TailscaleConfig{Enabled: true}
			tsStatus := strings.Replace(tailnetStatus, "100.64.0.3", "192.0.2.3", 1)
			d := testDiscovery(t, cfg, fakeSource{document: tsStatus}, probe)
			configureNetBird(t, d, false, nbStatus, nbSnapshot)
			d.runCycle(t.Context())
			route := filepath.Join(cfg.TraefikDynamicDir, "tailscale-peer-machine-b.yaml")
			if _, err := os.Stat(route); err != nil {
				t.Fatal(err)
			}
			path := d.netbird.StatusFile
			switch tt.name {
			case "hidden":
				writePeerFixture(t, path, `{"daemonStatus":"Connected","peers":{"total":0,"details":null}}`)
			case "stale":
				old := time.Now().Add(-time.Hour)
				if err := os.Chtimes(path, old, old); err != nil {
					t.Fatal(err)
				}
			case "malformed":
				writePeerFixture(t, path, "{")
			case "unreadable":
				d.netbird.StatusFile = t.TempDir()
			case "marker":
				writePeerFixture(t, path, `{"statusUnavailable":true}`)
			case "disconnected":
				writePeerFixture(t, path, `{"daemonStatus":"Idle"}`)
			case "absent":
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
			}

			probe.calls = nil
			report := d.runCycle(t.Context())
			if !slices.Contains(probe.calls, peerURL("192.0.2.3")) {
				t.Errorf("address outside CGNAT was skipped: %v", probe.calls)
			}
			peer := networkPeer(t, report.Networks[0], "machine-b")
			_, err := os.Stat(route)
			if !tt.shouldSkip {
				if err != nil || peer.State != "forwarding" || !peer.Contacted {
					t.Fatalf("absent or disconnected NetBird blocked Tailscale: %+v, %v", peer, err)
				}
				return
			}
			if !os.IsNotExist(err) || peer.Contacted || slices.Contains(probe.calls, peerURL("100.64.0.2")) ||
				peer.State != overlapState || !strings.Contains(peer.Reason, "NetBird's IPv4 range is unknown") ||
				peer.Fix == "" || !strings.Contains(report.Render(), tt.want) {
				t.Errorf("Tailscale did not fail closed: peer %+v, calls %v, route stat %v", peer, probe.calls, err)
			}
		})
	}
}

func TestUnknownTailscaleStatusSkipsNetBirdInsideCGNAT(t *testing.T) {
	for _, tt := range []struct {
		state string
		skip  bool
	}{
		{`{"statusUnavailable":true}`, true},
		{`{"BackendState":"Stopped"}`, false},
		{"", false},
	} {
		t.Run(tt.state, func(t *testing.T) {
			cfg := &config.TailscaleConfig{}
			probe := &fakeProbe{routes: map[string][]traefikapi.Route{
				"http://http-proxy:8080": nil,
				peerURL("100.64.0.2"):    {hostRoute("nb.loc")},
			}}
			d := testDiscovery(t, cfg, fakeSource{err: os.ErrNotExist}, probe)
			configureNetBird(t, d, true,
				strings.ReplaceAll(nbStatus, "10.12.0.", "100.64.0."),
				strings.ReplaceAll(nbSnapshot, "10.12.0.", "100.64.0."))
			path := filepath.Join(t.TempDir(), "tailscale-status.json")
			if tt.state != "" {
				writePeerFixture(t, path, tt.state)
			}
			d.overlapSource = tailscale.NewFileSource(path, time.Minute)
			report := d.runCycle(t.Context())
			peer := networkPeer(t, report.Networks[1], "machine-b")
			if tt.skip {
				if peer.State != overlapState || peer.Contacted || !strings.Contains(peer.Reason, "Tailscale's IPv4 range is unknown") ||
					!strings.Contains(peer.Fix, "peers refresh") {
					t.Errorf("NetBird did not fail closed: %+v", peer)
				}
			} else if peer.State != "forwarding" || !peer.Contacted {
				t.Errorf("absent or disconnected Tailscale blocked NetBird: %+v", peer)
			}
		})
	}
}

func TestFailedNetBirdProbeDoesNotMergeTailscaleInstallation(t *testing.T) {
	results := []probeResult{
		{candidate: candidate{network: tailscaleNetwork}, status: statusOK, installationID: "shared"},
		{candidate: candidate{network: netbirdNetwork}, status: statusNoProxy, installationID: "shared"},
	}
	mergeInstallations(results)
	if results[0].status != statusOK || results[0].state == viaNetBird {
		t.Fatalf("a NetBird route table failure suppressed Tailscale: %+v", results[0])
	}
}

func TestPhonesAndTVsAreNeverProbed(t *testing.T) {
	tsStatus := `{"BackendState":"Running","Self":{"UserID":1},
		"Peer":{
			"phone":{"HostName":"work-phone.peers.example.test","OS":"iOS","Online":true,"UserID":1,"TailscaleIPs":["100.64.0.2"]},
			"desktop":{"HostName":"mac-mini.peers.example.test","OS":"macOS","Online":true,"UserID":1,"TailscaleIPs":["100.64.0.3"]}
		}}`
	nbStatus := `{"daemonStatus":"Connected","netbirdIp":"10.250.0.1/16","management":{"url":"https://vpn.test"},
		"peers":{"total":2,"details":[
			{"fqdn":"living-room-tv.example.test","netbirdIp":"10.250.0.2"},
			{"fqdn":"dev-desktop.example.test","netbirdIp":"10.250.0.3"}
		]}}`
	snapshot := `{"owner":"developer@example.test","userId":"subject","managementUrl":"https://vpn.test","createdAt":%q,"devices":[
		{"name":"local.example.test","ip":"10.250.0.1","os":"Linux"},
		{"name":"living-room-tv.example.test","ip":"10.250.0.2","os":"tvOS 18.0"},
		{"name":"dev-desktop.example.test","ip":"10.250.0.3"}
	]}`
	cfg := &config.TailscaleConfig{Enabled: true, Source: "socket", RefreshInterval: time.Minute}
	probe := &fakeProbe{routes: map[string][]traefikapi.Route{
		"http://http-proxy:8080": nil,
		peerURL("100.64.0.2"):    nil,
		peerURL("10.250.0.2"):    nil,
		peerURL("10.250.0.3"):    nil,
	}}
	d := testDiscovery(t, cfg, fakeSource{document: tsStatus}, probe)
	configureNetBird(t, d, true, nbStatus, snapshot)
	cycle := time.Date(2026, 12, 6, 14, 45, 41, 0, time.UTC)
	d.now = func() time.Time { return cycle }
	if err := os.Chtimes(d.netbird.StatusFile, cycle, cycle); err != nil {
		t.Fatal(err)
	}
	writePeerFixture(t, d.netbird.SnapshotFile, fmt.Sprintf(snapshot, cycle.Add(-time.Minute).Format(time.RFC3339)))
	// An existing delay is still summarized without attempting another probe.
	d.states["desktop"] = &probeState{status: statusUnreachable, nextAttempt: cycle.Add(40 * time.Minute)}

	report := d.runCycle(t.Context())
	wantCalls := []string{cfg.LocalAPIURL, peerURL("10.250.0.3")}
	if !slices.Equal(probe.calls, wantCalls) {
		t.Fatalf("probes = %v, want %v", probe.calls, wantCalls)
	}
	for i, name := range []string{"work-phone.peers.example.test", "living-room-tv.example.test"} {
		if peer := networkPeer(t, report.Networks[i], name); peer.State != mobileDevice || peer.Contacted {
			t.Errorf("mobile peer was not skipped: %+v", peer)
		}
	}
	now := cycle.Add(12 * time.Second)
	plain := report.render(now, false, false)
	requireReportText(t, plain, "mac-mini: no proxy running (next check in 40m)",
		"1 machine · 0 run the proxy", "dev-desktop", "✓ proxy", "1 of your devices · 1 runs the proxy")
	if strings.Contains(plain, "work-phone") || strings.Contains(plain, "living-room-tv") || strings.Contains(plain, "100.64.0.3") {
		t.Errorf("default report shows hidden rows:\n%s", plain)
	}
	all := report.render(now, false, true)
	requireReportText(t, all, "work-phone", "living-room-tv", "100.64.0.3", "no proxy (retry 40m)")
	if strings.Count(all, mobileDevice) != 2 || strings.Contains(all, "next check") {
		t.Errorf("full report did not show per-device states:\n%s", all)
	}
	t.Logf("\n%s", plain)
}

func TestMobilePeerOS(t *testing.T) {
	for _, name := range []string{"iOS", " iPadOS 18.3 ", "iPhone OS 18.3", "Android 15", "ANDROID TV", "tvOS 18", "Apple TV"} {
		if !isMobilePeerOS(name) {
			t.Errorf("OS %q was eligible for probing", name)
		}
	}
	for _, name := range []string{"", "Linux", "macOS 15", "Windows 11", "Darwin"} {
		if isMobilePeerOS(name) {
			t.Errorf("OS %q was skipped", name)
		}
	}
}

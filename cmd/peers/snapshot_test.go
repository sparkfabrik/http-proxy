package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sparkfabrik/http-proxy/pkg/config"
	"github.com/sparkfabrik/http-proxy/pkg/traefikapi"
)

func TestSnapshotWarningsNameOnlyTrustedAdoptedPeers(t *testing.T) {
	now := time.Now().UTC()
	probe := &fakeProbe{routes: map[string][]traefikapi.Route{
		"http://http-proxy:8080": nil,
		peerURL("10.12.0.2"):     {hostRoute("netbird.loc")},
		peerURL("10.12.0.4"):     {hostRoute("untrusted.loc")},
	}}
	cfg := &config.TailscaleConfig{}
	d := testDiscovery(t, cfg, fakeSource{err: os.ErrNotExist}, probe)
	configureNetBird(t, d, true, nbStatus, nbSnapshot)
	created := now.Add(-91 * 24 * time.Hour)
	writePeerFixture(t, d.netbird.SnapshotFile, strings.ReplaceAll(nbSnapshot, "%q", "\""+created.Format(time.RFC3339Nano)+"\""))
	probeRemote := d.probe
	d.probe = func(ctx context.Context, address string) (traefikapi.Result, error) {
		result, err := probeRemote(ctx, address)
		result.SnapshotCreatedAt = now.Add(-time.Hour)
		return result, err
	}
	report := d.runCycle(t.Context())
	wantWarnings := []string{"at least 90 days old", "not on the network", "saved IP differs", "machine-b has a newer device list than this machine."}
	text := report.Render()
	for _, want := range wantWarnings {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q:\n%s", want, text)
		}
	}
	if strings.Count(text, snapshotFix) != 1 {
		t.Errorf("snapshot fix is repeated or missing: %s", text)
	}
	if strings.Contains(text, "unknown") || len(report.Warnings) != len(wantWarnings) {
		t.Errorf("unexpected warnings: %+v", report.Warnings)
	}
	if p := networkPeer(t, report.Networks[1], "machine-b"); len(p.Hosts) != 1 || p.Hosts[0] != "netbird.loc" {
		t.Fatalf("snapshot warnings blocked forwarding: %+v", p)
	}
	requireReportText(t, report.status(false, false),
		"NetBird      ! 1 hostname from machine-b · discovery warnings")
	path := filepath.Join(cfg.TraefikDynamicDir, traefikapi.SnapshotMiddlewareName+".yaml")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if isPeerConfigFile(filepath.Base(path)) || !strings.Contains(string(data), created.Format(time.RFC3339Nano)) {
		t.Errorf("snapshot timestamp missing or stored in a forwarded route file: %s", data)
	}
	for _, private := range []string{"Paolo", "subject", "10.12.0.2", "machine-b"} {
		if strings.Contains(string(data), private) {
			t.Errorf("snapshot middleware leaked %q", private)
		}
	}
}

func TestCheckStatusWarnsOnOverlapAndRejectsStoppedTailscale(t *testing.T) {
	dir := t.TempDir()
	ts, nb := filepath.Join(dir, "ts.json"), filepath.Join(dir, "nb.json")
	t.Setenv("HTTP_PROXY_TAILSCALE_STATUS_FILE", ts)
	t.Setenv("HTTP_PROXY_NETBIRD_STATUS_FILE", nb)
	writePeerFixture(t, nb, strings.ReplaceAll(nbStatus, "10.12.0.", "100.80.0."))
	writePeerFixture(t, ts, strings.Replace(tailnetStatus, "{", "{\"BackendState\":\"Running\",", 1))
	var warning strings.Builder
	if err := checkStatus(t.Context(), netbirdNetwork, &warning); err != nil || !strings.Contains(warning.String(), "overlaps") {
		t.Fatalf("overlap warning = %q, err = %v", warning.String(), err)
	}
	writePeerFixture(t, ts, strings.Replace(tailnetStatus, "{", "{\"BackendState\":\"Stopped\",", 1))
	if err := checkStatus(t.Context(), tailscaleNetwork, &warning); err == nil || !strings.Contains(err.Error(), "not connected") {
		t.Fatalf("stopped Tailscale error = %v", err)
	}
}

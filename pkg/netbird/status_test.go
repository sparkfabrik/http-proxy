package netbird

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

const fullStatus = `{
	"daemonStatus": "Connected",
	"netbirdIp": "100.80.27.10/16",
	"management": {"url":"https://vpn.example.test:443", "connected":true},
	"peers": {"total":3, "connected":1, "details":[
		{"fqdn":"LAPTOP.vpn.example.test.", "netbirdIp":"100.80.27.20", "status":"Connected"},
		{"fqdn":"desk.vpn.example.test", "netbirdIp":"100.80.27.25", "status":"Disconnected"},
		{"fqdn":"unknown.vpn.example.test", "netbirdIp":"100.80.27.30"}
	]}
}`

const savedDevices = `{
	"owner":"Paolo", "userId":"user-a", "managementUrl":"https://vpn.example.test:443",
	"createdAt":"2026-01-02T03:04:05Z",
	"devices":[
		{"name":"laptop.vpn.example.test","ip":"::ffff:100.80.27.20"},
		{"name":"desk.vpn.example.test","ip":"100.80.27.24"},
		{"name":"local.vpn.example.test","ip":"100.80.27.10"},
		{"name":"absent.vpn.example.test","ip":"100.80.27.12"}
	]
}`

func writeFixture(t *testing.T, data string, modified time.Time) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fixture.json")
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, modified, modified); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestReadStatusMatchesNetBirdJSON(t *testing.T) {
	written := time.Now().Add(-time.Minute).Truncate(time.Second)
	status, err := ReadStatus(writeFixture(t, fullStatus, written), time.Now(), 10*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if status.Range.String() != "100.80.0.0/16" || !status.UpdatedAt.Equal(written) {
		t.Fatalf("unexpected status range or timestamp: %+v", status)
	}

	snapshot, err := ReadSnapshot(writeFixture(t, savedDevices, written))
	if err != nil {
		t.Fatal(err)
	}
	matches, err := snapshot.MatchPeers(status)
	if err != nil {
		t.Fatal(err)
	}
	want := []Match{
		{Name: "laptop.vpn.example.test", Address: "100.80.27.20"},
		{Name: "desk.vpn.example.test", Address: "100.80.27.25", State: SavedIPDiffers},
		{Name: "unknown.vpn.example.test", Address: "100.80.27.30", State: NotSaved},
		{Name: "absent.vpn.example.test", Address: "100.80.27.12", State: NotOnNetwork},
	}
	if !reflect.DeepEqual(matches, want) {
		t.Fatalf("matches = %+v, want %+v", matches, want)
	}
	status.Management.URL = "https://other.example.test:443"
	if matches, err := snapshot.MatchPeers(status); !errors.Is(err, ErrServerMismatch) || len(matches) != 0 {
		t.Fatalf("management mismatch = %v, %v", matches, err)
	}
}

func TestReadStatusDistinguishesHiddenEmptyAndBroken(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	tests := []struct {
		name, data string
		age        time.Duration
		message    string
	}{
		{"hidden", `{"daemonStatus":"Connected","netbirdIp":"","management":{"url":""},"peers":{"total":0,"connected":0,"details":null}}`, 0, ErrHidden.Error()},
		{"empty", `{"daemonStatus":"Connected","netbirdIp":"100.80.27.10/16","management":{"url":"https://vpn.example.test:443"},"peers":{"total":0,"connected":0,"details":null}}`, 0, ""},
		{"disconnected", `{"daemonStatus":"Idle"}`, 0, "not connected"},
		{"invalid range", strings.Replace(fullStatus, "/16", "", 1), 0, "no valid IPv4 interface range"},
		{"missing peers", strings.Replace(fullStatus, `"peers":`, `"unknown":`, 1), 0, "incomplete peer list"},
		{"invalid detail", strings.Replace(fullStatus, "100.80.27.20", "not-an-address", 1), 0, "invalid or duplicate"},
		{"duplicate address", strings.Replace(fullStatus, "100.80.27.20", "100.80.27.25", 1), 0, "invalid or duplicate"},
		{"malformed", fullStatus + "{}", 0, "decode NetBird status"},
		{"stale", fullStatus, time.Hour, "freshness window"},
		{"future", fullStatus, -time.Hour, "freshness window"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			status, err := ReadStatus(writeFixture(t, tt.data, now.Add(-tt.age)), now, 10*time.Minute)
			if tt.message == "" {
				if err != nil || len(status.Peers.Details) != 0 {
					t.Fatalf("empty status = %+v, %v", status, err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tt.message) {
				t.Fatalf("error = %v, want %q", err, tt.message)
			}
		})
	}
	if _, err := ReadStatus(filepath.Join(t.TempDir(), "missing"), now, time.Minute); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing status error = %v", err)
	}
}

func TestReadSnapshotRejectsUnusableTrustInput(t *testing.T) {
	now := time.Date(2026, 1, 3, 0, 0, 0, 0, time.UTC)
	tests := []struct {
		name, data string
		message    string
	}{
		{"invalid JSON", savedDevices + "{}", "decode"},
		{"missing user", strings.Replace(savedDevices, "user-a", "", 1), "missing required fields"},
		{"invalid address", strings.Replace(savedDevices, "100.80.27.24", "::1", 1), "invalid or duplicate"},
		{"repeated DNS name", strings.Replace(savedDevices, "desk.vpn.example.test", "LAPTOP.vpn.example.test.", 1), "invalid or duplicate"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := ReadSnapshot(writeFixture(t, tt.data, now)); err == nil || !strings.Contains(err.Error(), tt.message) {
				t.Fatalf("error = %v, want %q", err, tt.message)
			}
		})
	}
	if _, err := ReadSnapshot(filepath.Join(t.TempDir(), "missing")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing snapshot error = %v", err)
	}
}

func TestMatchPeersRequiresValidIPv4Addresses(t *testing.T) {
	for _, tt := range []struct {
		name, savedIP, peerIP string
	}{
		{"both malformed", "invalid", "invalid"},
		{"both IPv6", "2001:db8::1", "2001:db8::1"},
		{"invalid saved IP", "invalid", "100.80.27.20"},
		{"invalid peer IP", "100.80.27.20", "invalid"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			snapshot := Snapshot{
				ManagementURL: "https://vpn.example.test",
				Devices:       []Device{{Name: "laptop.vpn.example.test", IP: tt.savedIP}},
			}
			var status Status
			status.Management.URL = snapshot.ManagementURL
			status.Peers.Details = []Peer{{FQDN: "laptop.vpn.example.test", IP: tt.peerIP}}
			matches, err := snapshot.MatchPeers(&status)
			if err != nil {
				t.Fatal(err)
			}
			for _, match := range matches {
				if match.State == "" {
					t.Errorf("invalid addresses yielded a candidate: %+v", match)
				}
			}
		})
	}
}

func TestAPeerThatIsNotConnectedOrIdleIsOffline(t *testing.T) {
	for status, want := range map[string]bool{"Connected": true, "Idle": true, "": true, "Connecting": false, "Disconnected": false} {
		if got := (Peer{Status: status}).Reachable(); got != want {
			t.Errorf("Reachable(%q) = %v, want %v", status, got, want)
		}
	}
}

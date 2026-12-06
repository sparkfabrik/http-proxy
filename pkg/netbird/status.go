// Package netbird reads NetBird status and verifies peers against a device snapshot.
package netbird

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"time"
)

var (
	ErrHidden         = errors.New("NetBird peer details are hidden")
	ErrServerMismatch = errors.New("NetBird status and snapshot use different management URLs")
)

const (
	SavedIPDiffers = "saved IP differs"
	NotOnNetwork   = "not on the network"
	NotSaved       = "not in the device snapshot"
	Offline        = "offline on NetBird"
)

// Status is the subset of NetBird v0.84.1's status --json output used for discovery.
type Status struct {
	StatusUnavailable bool   `json:"statusUnavailable"`
	DaemonStatus      string `json:"daemonStatus"`
	IP                string `json:"netbirdIp"`
	Management        struct {
		URL string `json:"url"`
	} `json:"management"`
	Peers struct {
		Total   *int   `json:"total"`
		Details []Peer `json:"details"`
	} `json:"peers"`

	Range     netip.Prefix `json:"-"`
	UpdatedAt time.Time    `json:"-"`
}

type Peer struct {
	FQDN   string `json:"fqdn"`
	IP     string `json:"netbirdIp"`
	Status string `json:"status"`
}

// Reachable reports a peer NetBird can carry traffic to: connected, or idle
// with its connection opened on the first packet. A status-less document from
// an older client counts as reachable.
func (p Peer) Reachable() bool {
	switch p.Status {
	case "", "Connected", "Idle":
		return true
	}
	return false
}

// Disconnected reports daemon states that explicitly say the VPN is down.
func (s *Status) Disconnected() bool {
	if s.StatusUnavailable {
		return false
	}
	switch s.DaemonStatus {
	case "Idle", "NeedsLogin", "LoginFailed", "SessionExpired":
		return true
	default:
		return false
	}
}

// ReadStatus reads and validates the host-written document.
func ReadStatus(path string, now time.Time, maxAge time.Duration) (*Status, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open NetBird status: %w", err)
	}
	defer file.Close()

	info, err := file.Stat()
	if err != nil {
		return nil, fmt.Errorf("stat NetBird status: %w", err)
	}
	age := now.Sub(info.ModTime())
	if age < 0 || age > maxAge {
		return nil, fmt.Errorf("NetBird status timestamp is outside the freshness window (age %s, maximum %s)", age.Round(time.Second), maxAge)
	}
	var status Status
	if err := decodeFile(file, &status); err != nil {
		return nil, fmt.Errorf("decode NetBird status: %w", err)
	}
	status.UpdatedAt = info.ModTime().UTC()
	if status.StatusUnavailable {
		return &status, errors.New("NetBird client is installed but status is unavailable")
	}
	if status.DaemonStatus != "Connected" {
		return &status, fmt.Errorf("NetBird is not connected (daemon status %q)", status.DaemonStatus)
	}
	// The CLI emits a zero-valued overview when the daemon withholds FullStatus.
	// A full status with zero peers also has null details, but has a local IP
	// and a management URL.
	if status.IP == "" && status.Management.URL == "" && status.Peers.Details == nil && status.Peers.Total != nil && *status.Peers.Total == 0 {
		return &status, ErrHidden
	}
	prefix, err := netip.ParsePrefix(status.IP)
	if err != nil || !prefix.Addr().Is4() {
		return &status, errors.New("NetBird status has no valid IPv4 interface range")
	}
	status.Range = prefix.Masked()
	if !validManagementURL(status.Management.URL) {
		return &status, errors.New("NetBird management URL must be an absolute HTTPS URL")
	}
	if status.Peers.Total == nil || *status.Peers.Total != len(status.Peers.Details) {
		return &status, errors.New("NetBird status has an incomplete peer list")
	}
	names := make(map[string]bool)
	addresses := make(map[netip.Addr]bool)
	for i, peer := range status.Peers.Details {
		addr, ok := ipv4(peer.IP)
		name := dnsName(peer.FQDN)
		if !ok || name == "" || addr == prefix.Addr() || !status.Range.Contains(addr) || names[name] || addresses[addr] {
			return &status, fmt.Errorf("NetBird status has an invalid or duplicate name or address for peer %d", i+1)
		}
		names[name], addresses[addr] = true, true
	}
	return &status, nil
}

// Snapshot is the host's record of devices owned by the signed-in user.
type Snapshot struct {
	Owner         string    `json:"owner"`
	UserID        string    `json:"userId"`
	ManagementURL string    `json:"managementUrl"`
	CreatedAt     time.Time `json:"createdAt"`
	Devices       []Device  `json:"devices"`
}

type Device struct {
	// Name is the management API's dns_label (the peer FQDN), not its
	// display name. Compare DNS names case-insensitively without a final dot.
	Name string `json:"name"`
	IP   string `json:"ip"`
	OS   string `json:"os,omitempty"`
}

func ReadSnapshot(path string) (*Snapshot, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open NetBird device snapshot: %w", err)
	}
	defer file.Close()

	var snapshot Snapshot
	if err := decodeFile(file, &snapshot); err != nil {
		return nil, fmt.Errorf("decode NetBird device snapshot: %w", err)
	}
	if err := snapshot.validate(); err != nil {
		return nil, err
	}
	return &snapshot, nil
}

func (snapshot *Snapshot) validate() error {
	if strings.TrimSpace(snapshot.Owner) == "" || strings.TrimSpace(snapshot.UserID) == "" ||
		!validManagementURL(snapshot.ManagementURL) || snapshot.CreatedAt.IsZero() || snapshot.Devices == nil {
		return errors.New("NetBird device snapshot is missing required fields")
	}
	seen := make(map[string]bool)
	for _, device := range snapshot.Devices {
		name := dnsName(device.Name)
		if _, ok := ipv4(device.IP); !ok || name == "" || seen[name] {
			return errors.New("NetBird device snapshot has an invalid or duplicate device")
		}
		seen[name] = true
	}

	return nil
}

// StatusFix gives the operator the same recovery command during discovery and login.
func StatusFix(err error) string {
	if errors.Is(err, ErrHidden) {
		return "Run sudo netbird profile claim default, then spark-http-proxy peers refresh."
	}
	return "Run netbird status. If disconnected, run netbird up, then spark-http-proxy peers refresh."
}

func decodeFile(file *os.File, out any) error {
	// Read one inode, even if the host publishes a newer document by rename.
	data, err := io.ReadAll(file)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, out)
}

func validManagementURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil && u.Fragment == ""
}

func dnsName(raw string) string {
	name := strings.ToLower(strings.TrimSuffix(raw, "."))
	for _, label := range strings.Split(name, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return ""
		}
		for _, ch := range label {
			if !(ch >= 'a' && ch <= 'z' || ch >= '0' && ch <= '9' || ch == '-') {
				return ""
			}
		}
	}
	return name
}

func ipv4(raw string) (netip.Addr, bool) {
	addr, err := netip.ParseAddr(raw)
	addr = addr.Unmap()
	return addr, err == nil && addr.Is4()
}

type Match struct {
	Name    string
	Address string
	State   string
	OS      string
}

// MatchPeers compares the management URL exactly, then compares each peer
// against the saved DNS name and IPv4 address. It also reports absent devices.
func (s *Snapshot) MatchPeers(status *Status) ([]Match, error) {
	if s.ManagementURL != status.Management.URL {
		return nil, ErrServerMismatch
	}
	type savedDevice struct {
		address netip.Addr
		os      string
	}
	saved := make(map[string]savedDevice, len(s.Devices))
	for _, device := range s.Devices {
		if addr, ok := ipv4(device.IP); ok {
			saved[dnsName(device.Name)] = savedDevice{address: addr, os: device.OS}
		}
	}

	var matches []Match
	seen := make(map[string]bool)
	for _, peer := range status.Peers.Details {
		name := dnsName(peer.FQDN)
		addr, ok := ipv4(peer.IP)
		if !ok {
			continue
		}
		expected, ok := saved[name]
		match := Match{Name: name, Address: addr.String(), OS: expected.os}
		switch {
		case !ok:
			match.State = NotSaved
		case expected.address != addr:
			match.State = SavedIPDiffers
		case !peer.Reachable():
			match.State = Offline
		}
		matches = append(matches, match)
		seen[name] = true
	}

	local, _ := netip.ParsePrefix(status.IP)
	for name, device := range saved {
		if !seen[name] && device.address != local.Addr() {
			matches = append(matches, Match{Name: name, Address: device.address.String(), State: NotOnNetwork, OS: device.os})
		}
	}
	return matches, nil
}

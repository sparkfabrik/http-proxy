// Package netbirdlogin uses NetBird's device login to save the user's devices.
package netbirdlogin

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/sparkfabrik/http-proxy/pkg/netbird"
)

type Options struct {
	StatusFile   string
	StatusMaxAge time.Duration
	SnapshotFile string
	Issuer       string
	ClientID     string
}

type login struct {
	http *http.Client
	wait func(context.Context, time.Duration) error
}

// Run prints the browser instructions and saves the snapshot after verifying ownership.
func Run(ctx context.Context, opts Options, out io.Writer) error {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	defer transport.CloseIdleConnections()
	return newLogin(transport).run(ctx, opts, out)
}

func newLogin(transport *http.Transport) *login {
	transport.Proxy = nil
	return &login{
		http: &http.Client{
			Transport: transport,
			Timeout:   10 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		wait: waitForPoll,
	}
}

func (l *login) run(ctx context.Context, opts Options, out io.Writer) error {
	status, err := netbird.ReadStatus(opts.StatusFile, time.Now(), opts.StatusMaxAge)
	if err != nil {
		return fmt.Errorf("%w. %s", err, netbird.StatusFix(err))
	}
	management, err := httpsURL(status.Management.URL)
	if err != nil || management.RawQuery != "" || management.ForceQuery {
		return errors.New("NetBird management URL must be HTTPS and have no query")
	}
	derivedIssuer := opts.Issuer == ""
	if derivedIssuer {
		opts.Issuer = management.JoinPath("oauth2").String()
	}
	issuer, err := httpsURL(opts.Issuer)
	if err != nil || issuer.RawQuery != "" || issuer.ForceQuery {
		return errors.New("NetBird issuer must be an HTTPS URL without a query")
	}
	clientID := cmp.Or(opts.ClientID, "netbird-cli")

	token, err := l.authorize(ctx, issuer, derivedIssuer, clientID, out)
	if err != nil {
		return err
	}
	local, err := netip.ParsePrefix(status.IP)
	if err != nil {
		return errors.New("NetBird status has no valid IPv4 interface range")
	}
	snapshot, other, err := l.ownedDevices(ctx, management, token, local.Addr())
	if err != nil {
		return err
	}
	if err := context.Cause(ctx); err != nil {
		return err
	}
	snapshot.ManagementURL = status.Management.URL
	snapshot.CreatedAt = time.Now().UTC()
	if err := snapshot.Write(opts.SnapshotFile); err != nil {
		return err
	}
	fmt.Fprintf(out, "✓ %s: %d other devices saved\n", snapshot.Owner, len(other))
	for _, device := range other {
		name, _, _ := strings.Cut(device.Name, ".")
		fmt.Fprintf(out, "  %s (%s)\n", name, device.IP)
	}
	return nil
}

// ownedDevices is the only consumer of the token. Both URLs are constructed
// from the management URL that was verified before starting device login.
func (l *login) ownedDevices(ctx context.Context, management *url.URL, token string, local netip.Addr) (netbird.Snapshot, []netbird.Device, error) {
	var user struct {
		ID    string `json:"id"`
		Email string `json:"email"`
	}
	if _, err := l.request(ctx, "NetBird current user", management.JoinPath("api/users/current"), nil, token, &user); err != nil {
		return netbird.Snapshot{}, nil, err
	}
	if strings.TrimSpace(user.ID) == "" || !singleLine(user.Email) {
		return netbird.Snapshot{}, nil, errors.New("NetBird current user response is missing an ID or email")
	}

	var peers []struct {
		Name   string `json:"dns_label"`
		IP     string `json:"ip"`
		UserID string `json:"user_id"`
		OS     string `json:"os"`
	}
	if _, err := l.request(ctx, "NetBird peers", management.JoinPath("api/peers"), nil, token, &peers); err != nil {
		return netbird.Snapshot{}, nil, err
	}
	if peers == nil {
		return netbird.Snapshot{}, nil, errors.New("NetBird peers response is missing the peer list")
	}

	snapshot := netbird.Snapshot{Owner: user.Email, UserID: user.ID}
	var others []netbird.Device
	localOwned := false
	for _, peer := range peers {
		if peer.UserID != user.ID || peer.IP == "" {
			continue
		}
		addr, err := netip.ParseAddr(peer.IP)
		if err != nil {
			return netbird.Snapshot{}, nil, errors.New("NetBird peers response has an invalid device address")
		}
		addr = addr.Unmap()
		if !addr.Is4() {
			continue
		}
		device := netbird.Device{Name: peer.Name, IP: addr.String(), OS: strings.TrimSpace(peer.OS)}
		snapshot.Devices = append(snapshot.Devices, device)
		if addr == local {
			localOwned = true
		} else {
			others = append(others, device)
		}
	}
	if !localOwned {
		return netbird.Snapshot{}, nil, errors.New("this device is not yours on this NetBird account")
	}
	if len(others) == 0 {
		return netbird.Snapshot{}, nil, errors.New("no other device of yours")
	}
	slices.SortFunc(snapshot.Devices, func(a, b netbird.Device) int { return cmp.Compare(a.Name, b.Name) })
	slices.SortFunc(others, func(a, b netbird.Device) int { return cmp.Compare(a.Name, b.Name) })
	return snapshot, others, nil
}

func singleLine(value string) bool {
	return strings.TrimSpace(value) != "" && strings.IndexFunc(value, unicode.IsControl) == -1
}

func httpsURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
		return nil, errors.New("expected an absolute HTTPS URL")
	}
	return u, nil
}

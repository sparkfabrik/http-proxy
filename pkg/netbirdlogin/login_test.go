package netbirdlogin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sparkfabrik/http-proxy/pkg/netbird"
)

const (
	discoveryPath = "/oauth2/.well-known/openid-configuration"
	devicePath    = "/oauth2/device"
	tokenPath     = "/oauth2/token"
	currentPath   = "/api/users/current"
	peersPath     = "/api/peers"
	accessToken   = "fixture-access-token"
	refreshToken  = "fixture-refresh-token"
	idToken       = "fixture-id-token"
	oldSnapshot   = "previous snapshot bytes\n"
)

const ownedPeers = `[
	{"dns_label":"local.example.test","ip":"10.12.0.1","user_id":"user-a","os":"Linux 6.12"},
	{"dns_label":"laptop.example.test","ip":"::ffff:10.12.0.2","user_id":"user-a","os":"tvOS 18.0"},
	{"dns_label":"other-user.example.test","ip":"10.12.0.3","user_id":"user-b"},
	{"dns_label":"ipv6.example.test","ip":"2001:db8::1","user_id":"user-a"}
]`

type response struct {
	code int
	body string
}

func (r response) write(w http.ResponseWriter) {
	if r.code != 0 {
		w.WriteHeader(r.code)
	}
	fmt.Fprint(w, r.body)
}

func serveFixture(t *testing.T, w http.ResponseWriter, r *http.Request, clientID string) {
	t.Helper()
	if r.URL.Path == currentPath || r.URL.Path == peersPath {
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer "+accessToken {
			t.Error("management API did not receive an authenticated GET")
		}
	} else if r.Header.Get("Authorization") != "" {
		t.Error("the OAuth endpoints received an authorization header")
	}

	base := "https://" + r.Host
	switch r.URL.Path {
	case discoveryPath:
		writeJSON(t, w, map[string]string{
			"issuer": base + "/oauth2", "device_authorization_endpoint": base + devicePath, "token_endpoint": base + tokenPath,
		})
	case devicePath:
		if err := r.ParseForm(); err != nil || r.Method != http.MethodPost ||
			r.PostForm.Get("scope") != "openid email" || r.PostForm.Get("client_id") != clientID || len(r.PostForm) != 2 {
			t.Error("unexpected device authorization form")
		}
		writeJSON(t, w, map[string]any{
			"device_code": "opaque-device-code", "user_code": "START-123",
			"verification_uri": base + "/verify", "verification_uri_complete": base + "/verify?code=START-123",
			"expires_in": 120, "interval": 2,
		})
	case tokenPath:
		if err := r.ParseForm(); err != nil || r.Method != http.MethodPost ||
			r.PostForm.Get("grant_type") != deviceGrant || r.PostForm.Get("client_id") != clientID ||
			r.PostForm.Get("device_code") != "opaque-device-code" || len(r.PostForm) != 3 {
			t.Error("unexpected token request form")
		}
		writeJSON(t, w, map[string]string{"access_token": accessToken, "id_token": idToken, "refresh_token": refreshToken})
	case currentPath:
		fmt.Fprint(w, `{"id":"user-a","email":"owner@example.test"}`)
	case peersPath:
		fmt.Fprint(w, ownedPeers)
	default:
		t.Errorf("unexpected request to %s", r.URL.Path)
		http.NotFound(w, r)
	}
}

func writeJSON(t *testing.T, w http.ResponseWriter, value any) {
	t.Helper()
	if err := json.NewEncoder(w).Encode(value); err != nil {
		t.Error(err)
	}
}

func newFixture(t *testing.T, handler http.HandlerFunc) (*httptest.Server, *login, Options) {
	t.Helper()
	server := httptest.NewTLSServer(handler)
	t.Cleanup(server.Close)
	l := newLogin(server.Client().Transport.(*http.Transport).Clone())
	t.Cleanup(l.http.CloseIdleConnections)
	l.wait = func(context.Context, time.Duration) error { return nil }
	dir := t.TempDir()
	opts := Options{
		StatusFile: filepath.Join(dir, "netbird-status.json"), StatusMaxAge: 10 * time.Minute,
		SnapshotFile: filepath.Join(dir, "netbird-snapshot.json"),
	}
	writeStatus(t, opts.StatusFile, server.URL)
	writeFile(t, opts.SnapshotFile, oldSnapshot)
	return server, l, opts
}

func writeStatus(t *testing.T, path, management string) {
	t.Helper()
	writeFile(t, path, fmt.Sprintf(`{"daemonStatus":"Connected","netbirdIp":"10.12.0.1/16","management":{"url":%q},"peers":{"total":0,"details":null}}`, management))
}

func writeFile(t *testing.T, path, contents string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
}

func assertUnchanged(t *testing.T, path string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil || string(data) != oldSnapshot {
		t.Fatalf("snapshot changed on failure: %v", err)
	}
}

func TestLoginSavesOnlyOwnedIPv4DevicesAndDiscardsTokens(t *testing.T) {
	server, l, opts := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		serveFixture(t, w, r, "netbird-cli")
	})
	before, err := os.Open(opts.SnapshotFile)
	if err != nil {
		t.Fatal(err)
	}
	defer before.Close()
	var out bytes.Buffer
	if err := l.run(t.Context(), opts, &out); err != nil {
		t.Fatal(err)
	}
	previous, err := io.ReadAll(before)
	if err != nil || string(previous) != oldSnapshot {
		t.Fatal("snapshot inode was overwritten in place")
	}

	snapshot, err := netbird.ReadSnapshot(opts.SnapshotFile)
	if err != nil {
		t.Fatal(err)
	}
	wantDevices := []netbird.Device{
		{Name: "laptop.example.test", IP: "10.12.0.2", OS: "tvOS 18.0"},
		{Name: "local.example.test", IP: "10.12.0.1", OS: "Linux 6.12"},
	}
	if snapshot.Owner != "owner@example.test" || snapshot.UserID != "user-a" || snapshot.ManagementURL != server.URL ||
		snapshot.CreatedAt.IsZero() || !reflect.DeepEqual(snapshot.Devices, wantDevices) {
		t.Fatalf("unexpected snapshot: %+v", snapshot)
	}
	info, err := os.Stat(opts.SnapshotFile)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Errorf("snapshot mode = %o, want 0600", got)
	}
	wantOutput := "Sign in to save the list of your devices:\n" + server.URL + "/verify?code=START-123\n✓ owner@example.test: 1 other devices saved\n  laptop.example.test (10.12.0.2)\n"
	if out.String() != wantOutput {
		t.Errorf("unexpected login output")
	}
	raw, err := os.ReadFile(opts.SnapshotFile)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{accessToken, refreshToken, idToken, "opaque-device-code"} {
		if strings.Contains(out.String(), secret) || bytes.Contains(raw, []byte(secret)) {
			t.Error("login persisted or printed unexpected authorization data")
		}
	}
}

func TestLoginHonorsSlowDownAndPrintsVerificationCode(t *testing.T) {
	var tokenCalls atomic.Int32
	server, l, opts := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case devicePath:
			fmt.Fprintf(w, `{"device_code":"opaque-device-code","user_code":"START-123","verification_uri":%q,"expires_in":120}`, "https://"+r.Host+"/verify")
			return
		case tokenPath:
			switch tokenCalls.Add(1) {
			case 1:
				response{400, `{"error":"authorization_pending"}`}.write(w)
				return
			case 2:
				response{400, `{"error":"slow_down"}`}.write(w)
				return
			case 3:
				response{400, `{"error":"authorization_pending"}`}.write(w)
				return
			}
		}
		serveFixture(t, w, r, "custom-client")
	})
	opts.ClientID = "custom-client"
	var waits []time.Duration
	l.wait = func(_ context.Context, d time.Duration) error {
		waits = append(waits, d)
		return nil
	}
	var out bytes.Buffer
	if err := l.run(t.Context(), opts, &out); err != nil {
		t.Fatal(err)
	}
	want := []time.Duration{5 * time.Second, 5 * time.Second, 10 * time.Second, 10 * time.Second}
	if !reflect.DeepEqual(waits, want) {
		t.Errorf("poll intervals = %v, want %v", waits, want)
	}
	if !strings.HasPrefix(out.String(), "Sign in to save the list of your devices:\n"+server.URL+"/verify\nCode: START-123\n") {
		t.Error("login did not print the verification link and separate code")
	}
}

func TestLoginFailureLeavesSnapshotUntouched(t *testing.T) {
	tests := []struct {
		name, path string
		reply      response
		want       string
	}{
		{"missing device flow", discoveryPath, response{200, `{}`}, "this NetBird server does not offer device login"},
		{"discovery invalid JSON", discoveryPath, response{200, `{}` + "trailing"}, "NetBird issuer discovery: invalid JSON response"},
		{"issuer unavailable", discoveryPath, response{503, refreshToken}, "NetBird issuer discovery: HTTP 503"},
		{"insecure device endpoint", discoveryPath, response{200, `{"issuer":"ORIGIN/oauth2","device_authorization_endpoint":"http://127.0.0.1/device"}`}, "device authorization endpoint must be HTTPS"},
		{"insecure token endpoint", discoveryPath, response{200, `{"issuer":"ORIGIN/oauth2","device_authorization_endpoint":"ORIGIN/oauth2/device","token_endpoint":"http://127.0.0.1/token"}`}, "token endpoint must be HTTPS"},
		{"device login HTTP failure", devicePath, response{403, refreshToken}, "NetBird device authorization: HTTP 403"},
		{"token rejected", tokenPath, response{400, `{"error":"invalid_grant","error_description":"fixture-refresh-token"}`}, "NetBird device token request failed (HTTP 400)"},
		{"expired", tokenPath, response{400, `{"error":"expired_token"}`}, errExpired.Error()},
		{"API unavailable", currentPath, response{503, accessToken}, "NetBird current user: HTTP 503"},
		{"malformed peers", peersPath, response{200, `{"not":"a list"}`}, "NetBird peers: invalid JSON response"},
		{"foreign local device", peersPath, response{200, strings.Replace(ownedPeers, `"10.12.0.1","user_id":"user-a"`, `"10.12.0.1","user_id":"user-b"`, 1)}, "this device is not yours on this NetBird account"},
		{"no other device", peersPath, response{200, strings.Replace(ownedPeers, `"::ffff:10.12.0.2","user_id":"user-a"`, `"::ffff:10.12.0.2","user_id":"user-b"`, 1)}, "no other device of yours"},
		{"invalid snapshot device", peersPath, response{200, strings.Replace(ownedPeers, "laptop.example.test", "invalid dns!", 1)}, "invalid or duplicate device"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, l, opts := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == tt.path {
					reply := tt.reply
					reply.body = strings.ReplaceAll(reply.body, "ORIGIN", "https://"+r.Host)
					reply.write(w)
					return
				}
				serveFixture(t, w, r, "netbird-cli")
			})
			err := l.run(t.Context(), opts, io.Discard)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("expected login failure containing %q", tt.want)
			}
			for _, secret := range []string{accessToken, refreshToken, idToken} {
				if strings.Contains(err.Error(), secret) {
					t.Error("login error included a token")
				}
			}
			assertUnchanged(t, opts.SnapshotFile)
		})
	}
}

func TestLoginRejectsInvalidInputsBeforeAnyNetworkRequest(t *testing.T) {
	tests := []struct {
		name, want string
		change     func(*testing.T, *Options)
	}{
		{"HTTP management", "management URL must be an absolute HTTPS URL", func(t *testing.T, o *Options) {
			writeStatus(t, o.StatusFile, "http://127.0.0.1")
		}},
		{"HTTP issuer", "issuer must be an HTTPS URL", func(_ *testing.T, o *Options) { o.Issuer = "http://127.0.0.1" }},
		{"missing status", "Run netbird status.", func(t *testing.T, o *Options) { o.StatusFile = filepath.Join(t.TempDir(), "absent") }},
		{"stale status", "outside the freshness window", func(t *testing.T, o *Options) {
			old := time.Now().Add(-time.Hour)
			if err := os.Chtimes(o.StatusFile, old, old); err != nil {
				t.Fatal(err)
			}
		}},
		{"hidden status", "Run sudo netbird profile claim default, then spark-http-proxy peers refresh.", func(t *testing.T, o *Options) {
			writeFile(t, o.StatusFile, `{"daemonStatus":"Connected","netbirdIp":"","management":{"url":""},"peers":{"total":0,"details":null}}`)
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, l, opts := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
				t.Error("a network request was made with an invalid input")
				http.Error(w, "unexpected request", http.StatusBadRequest)
			})
			tt.change(t, &opts)
			if err := l.run(t.Context(), opts, io.Discard); err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("login error = %v, want %q", err, tt.want)
			}
			assertUnchanged(t, opts.SnapshotFile)
		})
	}
}

func TestLoginUsesExternalIssuerWithoutSendingItTheBearerToken(t *testing.T) {
	issuer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("external issuer received a bearer token")
		}
		serveFixture(t, w, r, "netbird-cli")
	}))
	defer issuer.Close()

	_, l, opts := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != currentPath && r.URL.Path != peersPath {
			t.Error("issuer discovery or login went to the management server")
		}
		serveFixture(t, w, r, "netbird-cli")
	})
	opts.Issuer = issuer.URL + "/oauth2"
	if err := l.run(t.Context(), opts, io.Discard); err != nil {
		t.Fatal(err)
	}
}

func TestLoginDoesNotFollowRedirectsOrUseProxyEnvironment(t *testing.T) {
	foreign := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("unexpected request to a proxy or redirect target")
		http.Error(w, "unexpected request", http.StatusBadRequest)
	}))
	defer foreign.Close()
	t.Setenv("HTTP_PROXY", foreign.URL)
	t.Setenv("HTTPS_PROXY", foreign.URL)
	t.Setenv("NO_PROXY", "")

	for _, path := range []string{discoveryPath, devicePath, tokenPath, currentPath, peersPath} {
		t.Run(path, func(t *testing.T) {
			_, l, opts := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == path {
					http.Redirect(w, r, foreign.URL+"/redirected", http.StatusTemporaryRedirect)
					return
				}
				serveFixture(t, w, r, "netbird-cli")
			})
			// A loopback URL wouldn't use a proxy even with ProxyFromEnvironment.
			if l.http.Transport.(*http.Transport).Proxy != nil {
				t.Fatal("login client has a proxy callback")
			}
			if err := l.run(t.Context(), opts, io.Discard); err == nil || !strings.Contains(err.Error(), "HTTP 307") {
				t.Fatalf("login error = %v, want the redirect status", err)
			}
			assertUnchanged(t, opts.SnapshotFile)
		})
	}
}

func TestLoginStopsPollingWhenTheLinkExpires(t *testing.T) {
	_, l, opts := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == devicePath {
			fmt.Fprintf(w, `{"device_code":"opaque-device-code","verification_uri_complete":%q,"expires_in":1,"interval":5}`, "https://"+r.Host+"/verify")
			return
		}
		if r.URL.Path == tokenPath {
			t.Error("token requested after link expired")
		}
		serveFixture(t, w, r, "netbird-cli")
	})
	l.wait = waitForPoll
	if err := l.run(t.Context(), opts, io.Discard); !errors.Is(err, errExpired) {
		t.Fatalf("login error = %v, want expiry", err)
	}
	assertUnchanged(t, opts.SnapshotFile)
}

func TestLoginReportsUnreachableIssuer(t *testing.T) {
	_, l, opts := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "unexpected call to management", http.StatusBadRequest)
	})
	issuer := httptest.NewTLSServer(nil)
	opts.Issuer = issuer.URL + "/oauth2"
	issuer.Close()
	if err := l.run(t.Context(), opts, io.Discard); err == nil || !strings.Contains(err.Error(), "NetBird issuer discovery: server unreachable") {
		t.Fatalf("login error = %v, want unreachable issuer", err)
	}
	assertUnchanged(t, opts.SnapshotFile)
}

func TestDerivedIssuerAcceptsTheImplicitHTTPSPort(t *testing.T) {
	expected, err := httpsURL("https://vpn.example.test:443/oauth2")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		advertised string
		derived    bool
		want       bool
	}{
		{"https://vpn.example.test/oauth2", true, true},
		{"https://vpn.example.test/oauth2", false, false},
		{"https://vpn.example.test:443/oauth2", false, true},
		{"https://vpn.example.test:444/oauth2", true, false},
		{"https://vpn.example.test/other", true, false},
		{"https://other.example.test/oauth2", true, false},
	} {
		if got := matchesIssuer(expected, tc.advertised, tc.derived); got != tc.want {
			t.Errorf("matchesIssuer(%q, derived=%v) = %v, want %v", tc.advertised, tc.derived, got, tc.want)
		}
	}
}

func TestLoginReportsUnreachableManagementAPI(t *testing.T) {
	issuer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		serveFixture(t, w, r, "netbird-cli")
	}))
	defer issuer.Close()
	server, l, opts := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		t.Error("closed management API received a request")
		http.Error(w, "unexpected call", http.StatusBadRequest)
	})
	opts.Issuer = issuer.URL + "/oauth2"
	server.Close()
	if err := l.run(t.Context(), opts, io.Discard); err == nil || !strings.Contains(err.Error(), "NetBird current user: server unreachable") {
		t.Fatalf("login error = %v, want unreachable management API", err)
	}
	assertUnchanged(t, opts.SnapshotFile)
}

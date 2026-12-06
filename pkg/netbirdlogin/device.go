package netbirdlogin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const deviceGrant = "urn:ietf:params:oauth:grant-type:device_code"
const defaultPollInterval = 5 * time.Second
const tokenRequest = "NetBird device token"

var errExpired = errors.New("the link expired, run peers login netbird again")

type deviceAuthorization struct {
	DeviceCode      string `json:"device_code"`
	UserCode        string `json:"user_code"`
	VerificationURI string `json:"verification_uri"`
	CompleteURI     string `json:"verification_uri_complete"`
	ExpiresIn       int64  `json:"expires_in"`
	Interval        int64  `json:"interval"`
}

func (l *login) authorize(ctx context.Context, issuer *url.URL, derivedIssuer bool, clientID string, out io.Writer) (string, error) {
	var metadata struct {
		Issuer         string `json:"issuer"`
		DeviceEndpoint string `json:"device_authorization_endpoint"`
		TokenEndpoint  string `json:"token_endpoint"`
	}
	if _, err := l.request(ctx, "NetBird issuer discovery", issuer.JoinPath(".well-known/openid-configuration"), nil, "", &metadata); err != nil {
		return "", err
	}
	if metadata.DeviceEndpoint == "" {
		return "", errors.New("this NetBird server does not offer device login")
	}
	if !matchesIssuer(issuer, metadata.Issuer, derivedIssuer) {
		return "", errors.New("NetBird issuer discovery returned a different issuer")
	}
	deviceURL, err := httpsURL(metadata.DeviceEndpoint)
	if err != nil {
		return "", errors.New("NetBird device authorization endpoint must be HTTPS")
	}
	tokenURL, err := httpsURL(metadata.TokenEndpoint)
	if err != nil {
		return "", errors.New("NetBird token endpoint must be HTTPS")
	}

	var device deviceAuthorization
	form := url.Values{"client_id": {clientID}, "scope": {"openid email"}}
	if _, err := l.request(ctx, "NetBird device authorization", deviceURL, form, "", &device); err != nil {
		return "", err
	}
	const maxSeconds = math.MaxInt64 / int64(time.Second)
	if device.DeviceCode == "" || device.ExpiresIn <= 0 || device.ExpiresIn > maxSeconds || device.Interval < 0 || device.Interval > maxSeconds {
		return "", errors.New("NetBird device authorization returned an invalid code or duration")
	}
	expires := time.Duration(device.ExpiresIn) * time.Second
	pollCtx, cancel := context.WithTimeoutCause(ctx, expires, errExpired)
	defer cancel()
	if err := printVerification(out, device); err != nil {
		return "", err
	}
	return l.poll(pollCtx, tokenURL, clientID, device, expires)
}

func matchesIssuer(expected *url.URL, advertised string, derived bool) bool {
	if expected.String() == advertised {
		return true
	}
	if !derived {
		return false
	}
	// NetBird inserts :443 in its management URL even when the embedded
	// provider's issuer omits it. Compare the inferred URL at the same origin.
	actual, err := httpsURL(advertised)
	if err != nil {
		return false
	}
	inferred := *expected
	inferred.Host = strings.TrimSuffix(inferred.Host, ":443")
	actual.Host = strings.TrimSuffix(actual.Host, ":443")
	return inferred.String() == actual.String()
}

func printVerification(out io.Writer, device deviceAuthorization) error {
	link := device.CompleteURI
	if link == "" {
		link = device.VerificationURI
		if !singleLine(device.UserCode) {
			return errors.New("NetBird device authorization did not return a user code")
		}
	}
	if _, err := httpsURL(link); err != nil {
		return errors.New("NetBird verification URL must be HTTPS")
	}
	if _, err := fmt.Fprintln(out, "Sign in to save the list of your devices:"); err != nil {
		return errors.New("could not print the NetBird login link")
	}
	var err error
	if device.CompleteURI != "" {
		_, err = fmt.Fprintln(out, link)
	} else {
		_, err = fmt.Fprintf(out, "%s\nCode: %s\n", link, device.UserCode)
	}
	if err != nil {
		return errors.New("could not print the NetBird login link")
	}
	return nil
}

func (l *login) poll(ctx context.Context, endpoint *url.URL, clientID string, device deviceAuthorization, expires time.Duration) (string, error) {
	interval := time.Duration(device.Interval) * time.Second
	if interval == 0 {
		interval = defaultPollInterval
	}
	form := url.Values{"grant_type": {deviceGrant}, "client_id": {clientID}, "device_code": {device.DeviceCode}}
	for {
		if err := l.wait(ctx, interval); err != nil {
			return "", err
		}
		var response struct {
			AccessToken string `json:"access_token"`
			Error       string `json:"error"`
		}
		status, err := l.request(ctx, tokenRequest, endpoint, form, "", &response)
		if err != nil {
			return "", err
		}
		if status != http.StatusBadRequest {
			if response.AccessToken == "" || response.Error != "" {
				return "", errors.New("NetBird token response did not contain an access token")
			}
			return response.AccessToken, nil
		}
		switch response.Error {
		case "authorization_pending":
		case "slow_down":
			// Waiting past expiry has the same effect as waiting until expiry.
			interval = min(interval, max(0, expires-defaultPollInterval)) + defaultPollInterval
		case "expired_token":
			return "", errExpired
		case "access_denied":
			return "", errors.New("NetBird device login was denied")
		default:
			return "", errors.New("NetBird device token request failed (HTTP 400)")
		}
	}
}

func waitForPoll(ctx context.Context, interval time.Duration) error {
	timer := time.NewTimer(interval)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return context.Cause(ctx)
	case <-timer.C:
		return context.Cause(ctx)
	}
}

// request reports only the operation and status on errors. OAuth response bodies
// and request URLs can contain credentials and are never included in errors.
func (l *login) request(ctx context.Context, operation string, endpoint *url.URL, form url.Values, token string, out any) (int, error) {
	method := http.MethodGet
	var body io.Reader
	if form != nil {
		method = http.MethodPost
		body = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint.String(), body)
	if err != nil {
		return 0, fmt.Errorf("%s: invalid request", operation)
	}
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := l.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return 0, context.Cause(ctx)
		}
		return 0, fmt.Errorf("%s: server unreachable or TLS verification failed", operation)
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 && !(operation == tokenRequest && resp.StatusCode == http.StatusBadRequest) {
		return resp.StatusCode, fmt.Errorf("%s: HTTP %d", operation, resp.StatusCode)
	}
	const maxJSON = 16 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxJSON+1))
	if err != nil {
		return resp.StatusCode, fmt.Errorf("%s: could not read response", operation)
	}
	if len(data) > maxJSON || json.Unmarshal(data, out) != nil {
		return resp.StatusCode, fmt.Errorf("%s: invalid JSON response", operation)
	}
	return resp.StatusCode, nil
}

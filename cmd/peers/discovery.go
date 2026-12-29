package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/sparkfabrik/http-proxy/pkg/config"
	"github.com/sparkfabrik/http-proxy/pkg/logger"
	"github.com/sparkfabrik/http-proxy/pkg/netbird"
	"github.com/sparkfabrik/http-proxy/pkg/statefile"
	"github.com/sparkfabrik/http-proxy/pkg/tailscale"
	"github.com/sparkfabrik/http-proxy/pkg/traefikapi"
	"gopkg.in/yaml.v3"
)

const (
	// peerAPIPort is where a proxy publishes its read-only routing table.
	peerAPIPort = 30000

	// The entrypoints of the peer a forwarded request is sent to.
	peerHTTPPort  = 80
	peerHTTPSPort = 443

	probeTimeout = 2 * time.Second

	// maxProbeBackoff caps the exponential wait for a failed peer probe.
	maxProbeBackoff = 15 * time.Minute

	// Traefik has to read the dynamic directory.
	configFilePermissions = 0644
	configDirPermissions  = 0755

	// Private directory, readable files.
	stateFilePermissions = 0644
	stateDirPermissions  = 0700
)

// Outcomes reported for a machine that discovery considered.
const (
	statusOK          = "ok"
	statusNoProxy     = "no proxy"
	statusUndeclared  = "not this proxy"
	statusUnreachable = "unreachable"
	statusSkipped     = "skipped"
)

// localOwner names the local machine in a collision report.
const localOwner = "local"

// probeFunc reads the routable routes of the proxy answering at baseURL.
type probeFunc func(ctx context.Context, baseURL string) (traefikapi.Result, error)

// candidate is a machine about to be probed, or the reason it is not, keyed by
// node key, which is unique per machine.
type candidate struct {
	id              string
	network         string
	name            string
	address         string
	skipReason      string
	skipState       string
	fix             string
	untrustedReason string
}

// probeState is what is known about a machine between cycles.
type probeState struct {
	failures    int
	nextAttempt time.Time
	status      string
	reason      string
}

// Report is the outcome of one cycle, written where the command line reads it.
type Report struct {
	UpdatedAt       time.Time `json:"updatedAt"`
	Enabled         bool      `json:"enabled"`
	RefreshInterval string    `json:"refreshInterval"`
	Source          string    `json:"source"`
	// SourceUpdatedAt is when the status document the cycle used was produced.
	SourceUpdatedAt time.Time       `json:"sourceUpdatedAt,omitzero"`
	SourceError     string          `json:"sourceError,omitempty"`
	LocalError      string          `json:"localError,omitempty"`
	Peers           []PeerReport    `json:"peers"`
	Collisions      []Collision     `json:"collisions,omitempty"`
	Networks        []NetworkReport `json:"networks"`
	LocalFix        string          `json:"localFix,omitempty"`
	Warnings        []PeerWarning   `json:"warnings,omitempty"`
	// Forwarded hostnames no certificate on this machine covers.
	uncertified []string
}

// PeerReport is one machine's contribution, or why it made none.
type PeerReport struct {
	Name      string `json:"name"`
	Address   string `json:"address,omitempty"`
	Status    string `json:"status"`
	Reason    string `json:"reason,omitempty"`
	State     string `json:"state,omitempty"`
	Fix       string `json:"fix,omitempty"`
	Contacted bool   `json:"contacted"`
	// RetryAt is always after the cycle that produced the report.
	RetryAt time.Time `json:"retryAt,omitzero"`
	Hosts   []string  `json:"hosts,omitempty"`
	// RejectedRules holds rules refused for not being host-constrained.
	RejectedRules   []string `json:"rejectedRules,omitempty"`
	newerSnapshot   bool
	untrustedReason string
}

// Collision names the machine serving a hostname and the one that also offered it.
type Collision struct {
	Host            string `json:"host"`
	ServedBy        string `json:"servedBy"`
	AlsoOn          string `json:"alsoOn"`
	ServedByNetwork string `json:"servedByNetwork,omitempty"`
	AlsoOnNetwork   string `json:"alsoOnNetwork,omitempty"`

	sameMachine bool
}

// discovery holds one cycle's collaborators and the state that outlives it.
type discovery struct {
	config *config.TailscaleConfig
	logger *logger.Logger
	source tailscale.Source
	probe  probeFunc
	states map[string]*probeState
	now    func() time.Time

	netbird       config.NetBirdConfig
	overlapSource tailscale.Source
	applied       map[string]ownedRoutes
	sourceFailing bool
	stateOwner    statefile.Owner
	enableOrigins [2]string
}

func newDiscovery(cfg *config.TailscaleConfig, log *logger.Logger, source tailscale.Source, probe probeFunc) *discovery {
	return &discovery{
		config: cfg,
		logger: log,
		source: source,
		probe:  probe,
		states: make(map[string]*probeState),
		now:    time.Now,
	}
}

// httpProbe asks the machine what it is, then reads its routing table.
func httpProbe(ctx context.Context, baseURL string) (traefikapi.Result, error) {
	client := traefikapi.NewWithTimeout(baseURL, probeTimeout)

	info, err := client.PeerInfo(ctx)
	if err != nil {
		return traefikapi.Result{}, err
	}
	if !info.Declared {
		return traefikapi.Result{}, traefikapi.ErrUndeclared
	}

	routers, err := client.Routers(ctx)
	result := traefikapi.Routes(routers)
	result.InstallationID = info.InstallationID
	result.SnapshotCreatedAt = info.SnapshotCreatedAt
	return result, err
}

// runCycle discovers, probes, resolves ownership and rewrites the configuration.
func (d *discovery) runCycle(ctx context.Context) *Report {
	report := d.newReport()
	candidates := d.discoverNetworks(ctx, report)
	if err := d.publishSnapshot(report.Networks[1].SnapshotCreatedAt); err != nil {
		d.logger.Warn("Could not publish NetBird snapshot time", "error", err)
	}
	d.withdrawIneligible(candidates)

	local, err := d.localHosts(ctx)
	if err != nil {
		report.LocalError = err.Error()
		report.LocalFix = "Check spark-http-proxy logs traefik, then run spark-http-proxy peers refresh."
		d.logger.Error("Failed to read the local routing table", "error", err, "url", d.config.LocalAPIURL)
		// During a local API outage, only keep already applied routes whose
		// peer and address still pass the current cycle's trust and overlap checks.
		results := make([]probeResult, 0, len(candidates))
		for _, c := range candidates {
			reason := c.skipReason
			if reason == "" {
				reason = "not probed this cycle"
			}
			results = append(results, probeResult{candidate: c, status: statusSkipped, state: c.skipState, reason: reason})
		}
		var retained []ownedRoutes
		for _, previous := range d.applied {
			retained = append(retained, previous)
		}
		report.recordPeers(results, retained, d.certificateNames())
		report.snapshotWarnings(results)
		return report
	}

	probed := d.probeCandidates(ctx, candidates)
	mergeInstallations(probed)
	owned, collisions := resolveOwnership(probed, local)

	applied := make(map[string]ownedRoutes, len(owned))
	var forwarding []ownedRoutes
	for _, result := range owned {
		if len(result.routes) == 0 || result.slug == "" {
			continue
		}
		fileName := peerConfigFileName(result.slug)
		if err := d.writeConfig(fileName, peerTraefikConfig(result.slug, result.address, result.routes)); err != nil {
			d.logger.Error("Failed to write peer configuration", "error", err, "peer", result.name)
			previous := d.applied[fileName]
			if previous.id != result.id || previous.address != result.address || !slices.Equal(previous.hosts, result.hosts) {
				continue
			}
			result = previous
		}
		applied[fileName] = result
		forwarding = append(forwarding, result)
	}

	d.applied = applied
	d.reconcileApplied()
	report.recordPeers(probed, forwarding, d.certificateNames())
	report.snapshotWarnings(probed)
	report.Collisions = collisions
	return report
}

// Withdraw stale trust before waiting on any API, including the local one.
func (d *discovery) withdrawIneligible(candidates []candidate) {
	eligible := make(map[string]string, len(candidates))
	for _, c := range candidates {
		if c.skipReason == "" {
			eligible[c.id] = c.address
		}
	}
	for file, previous := range d.applied {
		if eligible[previous.id] != previous.address {
			delete(d.applied, file)
		}
	}
	d.reconcileApplied()
}

func (d *discovery) reconcileApplied() {
	keep := make(map[string]struct{}, len(d.applied))
	for file := range d.applied {
		keep[file] = struct{}{}
	}
	if err := d.reconcileConfigs(keep); err != nil {
		d.logger.Error("Failed to reconcile peer configuration", "error", err)
	}
}

// discover reads the Tailscale status and applies the same-user filter.
func (d *discovery) discover(ctx context.Context) ([]candidate, *tailscale.Status, error) {
	status, err := d.source.Status(ctx)
	if err != nil {
		d.reportSourceFailure(err)
		return nil, nil, err
	}
	d.reportSourceRecovery()

	peers := status.Peers()
	candidates := make([]candidate, 0, len(peers))
	for _, peer := range peers {
		c := candidate{
			id: peer.ID, network: tailscaleNetwork, name: peer.Name, address: peer.Address,
			skipReason: peer.SkipReason,
		}
		if isMobilePeerOS(peer.OS) {
			if peer.SkipReason == tailscale.SkipOtherUser {
				c.untrustedReason = peer.SkipReason
			}
			c.skipReason, c.skipState = mobileDevice, mobileDevice
		} else if peer.SkipReason == tailscale.SkipOffline || peer.SkipReason == tailscale.SkipNoAddress {
			c.fix = "Check tailscale status on that device and run tailscale up if disconnected."
		}
		candidates = append(candidates, c)
	}
	return candidates, status, nil
}

// reportSourceFailure logs a failing source once, then stops repeating it.
func (d *discovery) reportSourceFailure(err error) {
	if d.sourceFailing {
		d.logger.Debug("Peer source is still failing", "error", err)
		return
	}
	d.sourceFailing = true
	d.logger.Error("Failed to read the tailnet status, contributing no peer routes this cycle",
		"error", err, "source", d.config.Source)
}

func (d *discovery) reportSourceRecovery() {
	if !d.sourceFailing {
		return
	}
	d.sourceFailing = false
	d.logger.Info("Peer discovery recovered", "source", d.config.Source)
}

// sortCandidates orders machines by name, then by identity.
func sortCandidates(candidates []candidate) []candidate {
	slices.SortStableFunc(candidates, func(a, b candidate) int {
		return cmp.Or(cmp.Compare(a.name, b.name), cmp.Compare(a.id, b.id))
	})
	return candidates
}

// probeResult is what one machine gave this cycle.
type probeResult struct {
	candidate
	status            string
	state             string
	reason            string
	retryAt           time.Time
	contacted         bool
	installationID    string
	snapshotCreatedAt time.Time
	routes            []traefikapi.Route
	rejected          []string
}

func (d *discovery) probeCandidates(ctx context.Context, candidates []candidate) []probeResult {
	results := make([]probeResult, 0, len(candidates))
	for _, c := range candidates {
		results = append(results, d.probeCandidate(ctx, c))
	}
	return results
}

func (d *discovery) probeCandidate(ctx context.Context, c candidate) probeResult {
	if c.skipReason != "" {
		delete(d.states, c.id)
		return probeResult{candidate: c, status: statusSkipped, state: c.skipState, reason: c.skipReason}
	}

	state := d.states[c.id]
	if state != nil && d.now().Before(state.nextAttempt) {
		return probeResult{
			candidate: c,
			status:    state.status,
			reason:    state.reason,
			retryAt:   state.nextAttempt.UTC(),
		}
	}

	result, err := d.probe(ctx, fmt.Sprintf("http://%s:%d", c.address, peerAPIPort))
	if err != nil {
		status := d.recordFailure(c, err)
		return probeResult{
			candidate: c, status: status, reason: err.Error(), retryAt: d.states[c.id].nextAttempt.UTC(),
			contacted: true, installationID: result.InstallationID,
		}
	}

	for _, rule := range result.Rejected {
		d.logger.Warn("Refusing a peer rule that is not constrained by a hostname",
			"peer", c.name, "address", c.address, "rule", rule,
			"hint", "every alternative of the rule has to name a host, or it would match requests this machine serves")
	}

	delete(d.states, c.id)
	return probeResult{
		candidate: c, status: statusOK, routes: result.Routes, rejected: result.Rejected,
		contacted: true, installationID: result.InstallationID, snapshotCreatedAt: result.SnapshotCreatedAt,
	}
}

// recordFailure pushes a failing machine further out and reports its status.
func (d *discovery) recordFailure(c candidate, err error) string {
	status := statusNoProxy
	switch {
	case errors.Is(err, traefikapi.ErrUnreachable):
		status = statusUnreachable
	case errors.Is(err, traefikapi.ErrUndeclared):
		status = statusUndeclared
	}

	state := d.states[c.id]
	if state == nil {
		state = &probeState{}
		d.states[c.id] = state
	}
	state.failures++
	state.status = status
	state.reason = err.Error()
	state.nextAttempt = d.now().Add(backoff(d.config.RefreshInterval, state.failures))

	d.logger.Debug("Peer probe failed",
		"peer", c.name, "address", c.address, "status", status, "failures", state.failures, "error", err)

	return status
}

// backoff doubles the interval per consecutive failure, up to a ceiling.
func backoff(interval time.Duration, failures int) time.Duration {
	delay := min(interval, maxProbeBackoff)
	for range failures - 1 {
		if delay >= maxProbeBackoff/2 {
			return maxProbeBackoff
		}
		delay *= 2
	}
	return delay
}

// ownedRoutes is what one machine keeps after ownership is resolved.
type ownedRoutes struct {
	id      string
	name    string
	slug    string
	address string
	hosts   []string
	routes  []traefikapi.Route
}

// owner is the machine holding a hostname.
type owner struct {
	id           string
	name         string
	network      string
	installation string
	routes       []traefikapi.Route
}

// sameMachineTwice reports whether a peer looks like the holder reached over
// the other network. Proxies that declare an installation are merged earlier,
// so for two that declare none it goes by the name and the hostnames offered.
func (o owner) sameMachineTwice(result probeResult) bool {
	return o.network != "" && o.network != result.network &&
		o.installation == "" && result.installationID == "" &&
		strings.EqualFold(machineLabel(o.name), machineLabel(result.name)) &&
		slices.Equal(offeredHosts(o.routes), offeredHosts(result.routes))
}

func offeredHosts(routes []traefikapi.Route) []string {
	var hosts []string
	for _, route := range routes {
		for _, host := range route.Hosts {
			hosts = append(hosts, host.Value)
		}
	}
	slices.Sort(hosts)
	return slices.Compact(hosts)
}

// machineLabel is a machine's name without its network's domain.
func machineLabel(name string) string {
	label, _, _ := strings.Cut(name, ".")
	return label
}

// resolveOwnership drops routes for a hostname already served and reports each
// drop, giving it to the local machine, then to the first peer in name order.
func resolveOwnership(results []probeResult, local *localRoutes) ([]ownedRoutes, []Collision) {
	owners := make(map[string]owner)
	slugs := make(map[string]string)
	netbirdSlugs := make(map[string]string)
	owned := make([]ownedRoutes, 0, len(results))
	var collisions []Collision

	for _, result := range results {
		if result.status != statusOK {
			continue
		}

		var slug string
		if result.network == netbirdNetwork {
			// A double hyphen cannot occur in a legacy Tailscale slug.
			slug = "netbird--" + uniqueSlug(netbirdSlugs, result.id, result.name, result.address)
		} else {
			slug = uniqueSlug(slugs, result.id, result.name, result.address)
		}
		machine := ownedRoutes{
			id:      result.id,
			name:    result.name,
			slug:    slug,
			address: result.address,
		}

		for _, route := range result.routes {
			if host, holder, taken := claimedElsewhere(route.Hosts, local, owners, result.id); taken {
				collisions = append(collisions, Collision{
					Host: host, ServedBy: holder.name, ServedByNetwork: holder.network,
					AlsoOn: result.name, AlsoOnNetwork: result.network,
					sameMachine: holder.sameMachineTwice(result),
				})
				continue
			}
			for _, host := range route.Hosts {
				if _, claimed := owners[host.Value]; !claimed {
					owners[host.Value] = owner{id: result.id, name: result.name, network: result.network, installation: result.installationID, routes: result.routes}
					machine.hosts = append(machine.hosts, host.Value)
				}
			}
			machine.routes = append(machine.routes, route)
		}

		owned = append(owned, machine)
	}

	return owned, collisions
}

// claimedElsewhere reports the first hostname another machine already serves,
// counting a machine's own second claim as its own.
func claimedElsewhere(hosts []traefikapi.Host, local *localRoutes, owners map[string]owner, machineID string) (string, owner, bool) {
	for _, host := range hosts {
		if local != nil && local.serves(host) {
			return host.Value, owner{name: localOwner}, true
		}
		if holder, claimed := owners[host.Value]; claimed && holder.id != machineID {
			return host.Value, holder, true
		}
	}
	return "", owner{}, false
}

// localRoutes is what this machine serves: literal hostnames and compiled
// wildcards.
type localRoutes struct {
	literals map[string]struct{}
	patterns []*regexp.Regexp
	// patternText matches a peer offering the same wildcard verbatim.
	patternText map[string]struct{}
}

// serves reports whether this machine answers for a hostname a peer claims,
// literal or wildcard on either side.
func (l *localRoutes) serves(host traefikapi.Host) bool {
	if host.IsRegexp {
		if _, taken := l.patternText[host.Value]; taken {
			return true
		}
		// Matches the pattern against each hostname.
		pattern, err := compileHostPattern(host.Value)
		if err != nil {
			return false
		}
		for literal := range l.literals {
			if pattern.MatchString(literal) {
				return true
			}
		}
		return false
	}

	if _, taken := l.literals[host.Value]; taken {
		return true
	}
	for _, pattern := range l.patterns {
		if pattern.MatchString(host.Value) {
			return true
		}
	}
	return false
}

// compileHostPattern compiles a peer-supplied pattern, refusing an absurd one.
func compileHostPattern(pattern string) (*regexp.Regexp, error) {
	if len(pattern) > traefikapi.MaxHostPatternLength {
		return nil, fmt.Errorf("host pattern is longer than %d characters", traefikapi.MaxHostPatternLength)
	}
	return regexp.Compile(pattern)
}

// localHosts returns what the local containers serve, read from the local
// proxy's API, without the routes a previous cycle forwarded.
func (d *discovery) localHosts(ctx context.Context) (*localRoutes, error) {
	result, err := d.probe(ctx, d.config.LocalAPIURL)
	if err != nil {
		return nil, err
	}

	local := &localRoutes{
		literals:    make(map[string]struct{}),
		patternText: make(map[string]struct{}),
	}

	for _, route := range result.Routes {
		for _, host := range route.Hosts {
			if !host.IsRegexp {
				local.literals[host.Value] = struct{}{}
				continue
			}
			local.patternText[host.Value] = struct{}{}
			pattern, err := compileHostPattern(host.Value)
			if err != nil {
				d.logger.Warn("Ignoring a local wildcard hostname that will not compile",
					"pattern", host.Value, "error", err)
				continue
			}
			local.patterns = append(local.patterns, pattern)
		}
	}

	return local, nil
}

// peerTraefikConfig builds one machine's forwarding configuration. An HTTPS
// request goes to the peer's HTTPS entrypoint, so the peer itself tells the
// application which scheme the browser used, and no forwarded header has to be
// trusted. A hostname the peer serves only over HTTP is still answered over
// HTTPS here, through the peer's plain entrypoint.
func peerTraefikConfig(slug, address string, routes []traefikapi.Route) *config.TraefikConfig {
	traefikConfig := config.NewTraefikConfig()
	plainService := traefikapi.PeerRouterPrefix + slug
	// A slug has no underscore, so this cannot be another machine's service.
	secureService := plainService + "_https"

	secureHosts := make(map[string]bool)
	for _, route := range routes {
		for _, host := range route.Hosts {
			secureHosts[host.Value] = secureHosts[host.Value] || route.HTTPS
		}
	}

	for i, route := range routes {
		// Copies the peer's rule and priority unchanged.
		if !route.HTTPSOnly {
			traefikConfig.HTTP.Routers[fmt.Sprintf("%s-%d", plainService, i)] = &config.Router{
				Rule:        route.Rule,
				Service:     plainService,
				Priority:    route.Priority,
				EntryPoints: []string{"http"},
			}
		}

		service := secureService
		if !route.HTTPS {
			if slices.ContainsFunc(route.Hosts, func(host traefikapi.Host) bool { return secureHosts[host.Value] }) {
				// Another route answers this hostname over HTTPS on the peer.
				continue
			}
			service = plainService
		}
		traefikConfig.HTTP.Routers[fmt.Sprintf("%s-tls-%d", plainService, i)] = &config.Router{
			Rule:        route.Rule,
			Service:     service,
			Priority:    route.Priority,
			EntryPoints: []string{"https"},
			TLS:         &config.RouterTLSConfig{},
		}
	}

	urls := map[string]string{
		plainService:  fmt.Sprintf("http://%s:%d", address, peerHTTPPort),
		secureService: fmt.Sprintf("https://%s:%d", address, peerHTTPSPort),
	}
	for _, router := range traefikConfig.HTTP.Routers {
		traefikConfig.HTTP.Services[router.Service] = &config.Service{
			LoadBalancer: &config.LoadBalancer{Servers: []config.Server{{URL: urls[router.Service]}}},
		}
	}

	return traefikConfig
}

var unsafeSlugChars = regexp.MustCompile(`[^a-z0-9]+`)

// peerSlug reduces a name to characters safe in a file and router name.
func peerSlug(name string) string {
	slug := strings.Trim(unsafeSlugChars.ReplaceAllString(strings.ToLower(name), "-"), "-")
	if slug == "" {
		return "peer"
	}
	return slug
}

// uniqueSlug gives each machine a distinct slug, falling back to its address.
func uniqueSlug(taken map[string]string, id, name, address string) string {
	candidates := []string{peerSlug(name), peerSlug(name) + "-" + peerSlug(address)}

	// Bounded by the machines already holding a slug.
	for i := 2; i <= len(taken)+2; i++ {
		candidates = append(candidates, fmt.Sprintf("%s-%s-%d", peerSlug(name), peerSlug(address), i))
	}

	for _, slug := range candidates {
		if holder, used := taken[slug]; !used || holder == id {
			taken[slug] = id
			return slug
		}
	}

	// Unreachable with the bound above.
	return ""
}

func peerConfigFileName(slug string) string {
	return fmt.Sprintf("%s%s.yaml", traefikapi.PeerRouterPrefix, slug)
}

// peerConfigFilePattern matches the files this service owns. It cannot match
// the per-container layer's twelve-character hexadecimal names.
var peerConfigFilePattern = regexp.MustCompile(`^tailscale-peer-[a-z0-9-]+\.yaml$`)

func isPeerConfigFile(name string) bool {
	return peerConfigFilePattern.MatchString(name)
}

func (d *discovery) writeConfig(fileName string, cfg *config.TraefikConfig) error {
	data, err := yaml.Marshal(cfg)
	if err != nil {
		return fmt.Errorf("failed to marshal peer configuration: %w", err)
	}
	if err := os.MkdirAll(d.config.TraefikDynamicDir, configDirPermissions); err != nil {
		return fmt.Errorf("failed to create the traefik dynamic directory: %w", err)
	}
	return writeFileAtomically(filepath.Join(d.config.TraefikDynamicDir, fileName), data, configFilePermissions)
}

// writeReport records a cycle outside the directory the proxy watches.
func (d *discovery) writeReport(report *Report) error {
	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal the peer report: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(d.config.StateFile), stateDirPermissions); err != nil {
		return fmt.Errorf("failed to create the state directory: %w", err)
	}
	if err := d.stateOwner.Write(d.config.StateFile, data, stateFilePermissions); err != nil {
		return err
	}
	contacted := report.contactedOnly()
	shortJSON, err := json.MarshalIndent(contacted, "", "  ")
	if err != nil {
		return err
	}
	now := d.now()
	for path, content := range map[string][]byte{
		renderedStateFile(d.config.StateFile):                            []byte(report.render(now, false, false)),
		derivedStateFile(d.config.StateFile, "-all.txt"):                 []byte(report.render(now, false, true)),
		derivedStateFile(d.config.StateFile, "-contacted.json"):          shortJSON,
		derivedStateFile(d.config.StateFile, "-color.txt"):               []byte(report.render(now, true, false)),
		derivedStateFile(d.config.StateFile, "-all-color.txt"):           []byte(report.render(now, true, true)),
		derivedStateFile(d.config.StateFile, "-status"):                  []byte(report.status(false, false)),
		derivedStateFile(d.config.StateFile, "-status-color"):            []byte(report.status(true, false)),
		derivedStateFile(d.config.StateFile, "-status-historical"):       []byte(report.status(false, true)),
		derivedStateFile(d.config.StateFile, "-status-historical-color"): []byte(report.status(true, true)),
	} {
		if err := d.stateOwner.Write(path, content, stateFilePermissions); err != nil {
			return err
		}
	}
	if err := d.writeSummary(report); err != nil {
		return err
	}
	// Written last, so a reader that sees it change knows the rest is on disk.
	return d.stateOwner.Write(completedStateFile(d.config.StateFile),
		[]byte(report.UpdatedAt.Format(time.RFC3339Nano)), stateFilePermissions)
}

// writeFileAtomically writes through a temporary file and a rename.
// writeSummary records what the current CLI reads.
func (d *discovery) writeSummary(report *Report) error {
	path := summaryStateFile(d.config.StateFile)
	if report.LocalError != "" {
		// During an aborted cycle, preserve an existing summary that cannot be read.
		if _, err := os.ReadFile(path); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("failed to read the previous summary %s: %w", path, err)
		}
	}

	var b strings.Builder
	var considered, contacted int
	var machines strings.Builder
	for _, network := range report.Networks {
		for _, peer := range network.Peers {
			if peer.State == viaNetBird || peer.State == netbird.NotOnNetwork || peer.State == netbird.Offline || peer.State == mobileDevice {
				continue
			}
			considered++
			if peer.Contacted {
				contacted++
			}
			if len(peer.Hosts) != 0 {
				fmt.Fprintf(&machines, "%s\t%s\n", peer.Name, strings.Join(peer.Hosts, ","))
			}
		}
	}

	if report.LocalError != "" {
		b.WriteString("aborted\n")
	} else {
		b.WriteString("ok\n")
	}
	fmt.Fprintf(&b, "%d %d\n", considered, contacted)
	b.WriteString(machines.String())
	return d.stateOwner.Write(path, []byte(b.String()), stateFilePermissions)
}

func writeFileAtomically(path string, data []byte, permissions os.FileMode) error {
	temp := path + ".tmp"
	if err := os.WriteFile(temp, data, permissions); err != nil {
		return fmt.Errorf("failed to write %s: %w", temp, err)
	}
	if err := os.Rename(temp, path); err != nil {
		os.Remove(temp)
		return fmt.Errorf("failed to rename %s: %w", temp, err)
	}
	return nil
}

// reconcileConfigs removes the files of machines that contributed nothing.
func (d *discovery) reconcileConfigs(keep map[string]struct{}) error {
	entries, err := os.ReadDir(d.config.TraefikDynamicDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("failed to read the traefik dynamic directory: %w", err)
	}

	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !isPeerConfigFile(name) {
			continue
		}
		if _, ok := keep[name]; ok {
			continue
		}

		if err := os.Remove(filepath.Join(d.config.TraefikDynamicDir, name)); err != nil {
			d.logger.Error("Failed to remove stale peer configuration", "error", err, "config_file", name)
			continue
		}
		d.logger.Info("Removed stale peer configuration", "config_file", name)
	}

	return nil
}

// candidateReports describes machines not probed this cycle.
// recordPeers pairs each outcome with the routes that are on disk.
func (r *Report) recordPeers(results []probeResult, owned []ownedRoutes, certificates []string) {
	snapshot := r.Networks[1]
	machines := make(map[string]ownedRoutes, len(owned))
	for _, machine := range owned {
		machines[machine.id] = machine
	}

	for _, result := range results {
		machine := machines[result.id]
		for _, hostname := range certificateHostnames(machine.routes) {
			if !certified(hostname, certificates) && !slices.Contains(r.uncertified, hostname) {
				r.uncertified = append(r.uncertified, hostname)
			}
		}
		peer := PeerReport{
			Name: result.name, Address: result.address, Status: result.status,
			State: result.state, Reason: result.reason, Fix: result.fix, Contacted: result.contacted,
			RetryAt: result.retryAt, Hosts: machine.hosts, RejectedRules: result.rejected,
			untrustedReason: result.untrustedReason,
			newerSnapshot: snapshot.Enabled && !snapshot.SnapshotCreatedAt.IsZero() &&
				result.status == statusOK && result.snapshotCreatedAt.After(snapshot.SnapshotCreatedAt),
		}
		switch {
		case len(peer.Hosts) > 0:
			peer.State = "forwarding"
		case peer.Status == statusOK:
			peer.State = "proxy no hostnames"
		case !peer.RetryAt.IsZero():
			peer.State = "no proxy/retry"
			peer.Fix = "Check spark-http-proxy status on that device."
		case peer.State == "":
			peer.State = statusSkipped
		}
		if peer.Fix == "" && len(peer.RejectedRules) > 0 {
			peer.Fix = "Add a hostname to every alternative of the router rule on that device."
		}
		network := &r.Networks[0]
		if result.network == netbirdNetwork {
			network = &r.Networks[1]
		}
		network.Peers = append(network.Peers, peer)
		if !peer.Contacted && peer.RetryAt.IsZero() && peer.State != netbird.NotOnNetwork && peer.State != netbird.Offline {
			network.NotContacted++
		}
	}
	r.Peers = r.Networks[0].Peers
}

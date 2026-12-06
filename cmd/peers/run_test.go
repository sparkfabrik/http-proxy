package main

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/sparkfabrik/http-proxy/pkg/config"
	"github.com/sparkfabrik/http-proxy/pkg/traefikapi"
)

// cycleTime reads the timestamp the last completed cycle wrote.
func cycleTime(t *testing.T, path string) time.Time {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		return time.Time{}
	}
	var report Report
	if err := json.Unmarshal(raw, &report); err != nil {
		return time.Time{}
	}
	return report.UpdatedAt
}

// awaitCycleAfter waits for a cycle later than the one given.
func awaitCycleAfter(t *testing.T, path string, previous time.Time, within time.Duration) (time.Time, bool) {
	t.Helper()
	deadline := time.Now().Add(within)
	for time.Now().Before(deadline) {
		if at := cycleTime(t, path); at.After(previous) {
			return at, true
		}
		time.Sleep(5 * time.Millisecond)
	}
	return time.Time{}, false
}

// runService starts the loop and returns once it has completed a first cycle.
func runService(t *testing.T, d *discovery, hup chan os.Signal) *sync.WaitGroup {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	var wg sync.WaitGroup
	wg.Go(func() { run(ctx, d, hup) })
	t.Cleanup(func() {
		cancel()
		wg.Wait()
	})
	if _, ran := awaitCycleAfter(t, d.config.StateFile, time.Time{}, 2*time.Second); !ran {
		t.Fatal("the service wrote no report on start")
	}
	return &wg
}

func TestASignalRunsACycleAndResetsPeerBackoff(t *testing.T) {
	const interval = time.Minute
	cfg := &config.TailscaleConfig{Enabled: true, RefreshInterval: interval}
	probe := &fakeProbe{routes: map[string][]traefikapi.Route{"http://http-proxy:8080": nil}}
	d := testDiscovery(t, cfg, fakeSource{document: tailnetStatus}, probe)
	for _, id := range []string{"nodekey:01", "nodekey:02"} {
		d.states[id] = &probeState{failures: 6, status: statusUnreachable, nextAttempt: time.Now().Add(40 * time.Minute)}
	}

	hup := make(chan os.Signal, 1)
	runService(t, d, hup)
	read := func() Report {
		t.Helper()
		data, err := os.ReadFile(cfg.StateFile)
		if err != nil {
			t.Fatal(err)
		}
		var report Report
		if err := json.Unmarshal(data, &report); err != nil {
			t.Fatal(err)
		}
		return report
	}
	first := read()
	for _, name := range []string{"machine-b", "machine-c"} {
		if peer := networkPeer(t, first.Networks[0], name); peer.Contacted {
			t.Fatalf("ordinary cycle ignored back-off for %s", name)
		}
	}
	hup <- syscall.SIGHUP

	if _, ran := awaitCycleAfter(t, d.config.StateFile, first.UpdatedAt, 2*time.Second); !ran {
		t.Fatal("a signal did not run a cycle: the loop waited for its interval")
	}
	forced := read()
	for _, name := range []string{"machine-b", "machine-c"} {
		peer := networkPeer(t, forced.Networks[0], name)
		if wait := peer.RetryAt.Sub(forced.UpdatedAt); !peer.Contacted || wait < interval || wait >= 2*interval {
			t.Errorf("%s did not restart its back-off on the forced cycle: contacted=%t, next retry in %s", name, peer.Contacted, wait)
		}
	}
}

func TestASignalResetsTheInterval(t *testing.T) {
	const interval = 2 * time.Second
	cfg := &config.TailscaleConfig{Enabled: true, RefreshInterval: interval}
	probe := &fakeProbe{routes: map[string][]traefikapi.Route{}}
	d := testDiscovery(t, cfg, fakeSource{document: tailnetStatus}, probe)

	hup := make(chan os.Signal, 1)
	runService(t, d, hup)
	first := cycleTime(t, d.config.StateFile)

	// Signalling part-way through the interval. The forced cycle must land now
	// rather than on the original schedule, and the interval must start again
	// from the forced cycle rather than run out what was left of it.
	time.Sleep(800 * time.Millisecond)
	hup <- syscall.SIGHUP

	forced, ran := awaitCycleAfter(t, d.config.StateFile, first, 800*time.Millisecond)
	if !ran {
		t.Fatal("the signalled cycle did not run promptly")
	}

	next, ran := awaitCycleAfter(t, d.config.StateFile, forced, 2*interval)
	if !ran {
		t.Fatal("the loop stopped after the signalled cycle")
	}
	if gap := next.Sub(forced); gap < interval*4/5 {
		t.Fatalf("the interval was not restarted: the next cycle came %s after the forced one, which is what was left of the original interval", gap)
	}
}

func TestTheCompletedFileHoldsTheTimestampAndNothingElse(t *testing.T) {
	cfg := &config.TailscaleConfig{Enabled: true, RefreshInterval: time.Hour}
	probe := &fakeProbe{routes: map[string][]traefikapi.Route{}}
	d := testDiscovery(t, cfg, fakeSource{document: tailnetStatus}, probe)

	written := time.Now().UTC()
	if err := d.writeReport(&Report{UpdatedAt: written, Source: "socket", Networks: d.newReport().Networks}); err != nil {
		t.Fatalf("writing the report: %v", err)
	}

	raw, err := os.ReadFile(completedStateFile(cfg.StateFile))
	if err != nil {
		t.Fatalf("reading the completed file: %v", err)
	}
	if got, want := string(raw), written.Format(time.RFC3339Nano); got != want {
		t.Errorf("the completed file holds %q, the CLI expects exactly %q", got, want)
	}
	for _, pair := range [][2]string{{".txt", "-color.txt"}, {"-status", "-status-color"}, {"-status-historical", "-status-historical-color"}} {
		for _, suffix := range pair {
			data, err := os.ReadFile(derivedStateFile(cfg.StateFile, suffix))
			if err != nil {
				t.Fatal(err)
			}
			if got, want := strings.Contains(string(data), "\x1b["), suffix == pair[1]; got != want {
				t.Errorf("unexpected colour in %s: %q", suffix, data)
			}
		}
	}
}

func TestTheCompletedFileDoesNotAdvanceWhenAnEarlierWriteFails(t *testing.T) {
	cfg := &config.TailscaleConfig{Enabled: true, RefreshInterval: time.Hour}
	probe := &fakeProbe{routes: map[string][]traefikapi.Route{}}
	d := testDiscovery(t, cfg, fakeSource{document: tailnetStatus}, probe)

	first := time.Now().UTC()
	if err := d.writeReport(&Report{UpdatedAt: first, Source: "socket"}); err != nil {
		t.Fatalf("writing the first report: %v", err)
	}

	// A rendered path that cannot be written, so the report write fails while
	// the state file succeeds: the barrier must not move past it.
	if err := os.Remove(renderedStateFile(cfg.StateFile)); err != nil {
		t.Fatalf("clearing the rendered report: %v", err)
	}
	if err := os.Mkdir(renderedStateFile(cfg.StateFile), 0o755); err != nil {
		t.Fatalf("blocking the rendered report: %v", err)
	}

	second := first.Add(time.Minute)
	if err := d.writeReport(&Report{UpdatedAt: second, Source: "socket"}); err == nil {
		t.Fatal("writing the report succeeded with an unwritable rendered path")
	}

	raw, err := os.ReadFile(completedStateFile(cfg.StateFile))
	if err != nil {
		t.Fatalf("reading the completed file: %v", err)
	}
	if got := string(raw); got != first.Format(time.RFC3339Nano) {
		t.Errorf("the barrier advanced to %q while the report was never written", got)
	}
}

func TestAFailedLocalReadIsRetriedWithoutWaitingTheInterval(t *testing.T) {
	// The local API is unreachable here, which is the startup race: Traefik is
	// not listening yet, so the cycle aborts and nothing is probed.
	cfg := &config.TailscaleConfig{Enabled: true, RefreshInterval: time.Hour}
	probe := &fakeProbe{routes: map[string][]traefikapi.Route{}}
	d := testDiscovery(t, cfg, fakeSource{document: tailnetStatus}, probe)

	hup := make(chan os.Signal, 1)
	runService(t, d, hup)
	first := cycleTime(t, d.config.StateFile)

	if _, ran := awaitCycleAfter(t, d.config.StateFile, first, 10*time.Second); !ran {
		t.Fatal("a cycle that could not read the local routing table waited the full interval before trying again")
	}
}

func TestACompletedCycleWaitsTheInterval(t *testing.T) {
	const interval = time.Second
	cfg := &config.TailscaleConfig{Enabled: true, RefreshInterval: interval, LocalAPIURL: "http://local"}
	probe := &fakeProbe{routes: map[string][]traefikapi.Route{"http://local": {}}}
	d := testDiscovery(t, cfg, fakeSource{document: tailnetStatus}, probe)

	hup := make(chan os.Signal, 1)
	runService(t, d, hup)
	first := cycleTime(t, d.config.StateFile)

	next, ran := awaitCycleAfter(t, d.config.StateFile, first, 3*interval)
	if !ran {
		t.Fatal("the loop stopped after a completed cycle")
	}
	if gap := next.Sub(first); gap < interval-100*time.Millisecond {
		t.Fatalf("a completed cycle was retried early, after %s, so the fast retry is not limited to failures", gap)
	}
}

func TestTheBackoffStaysBoundedHoweverLongTheFailureLasts(t *testing.T) {
	// The last of these is the largest duration there is. An interval near it
	// leaves room for the carried backoff to overflow while still being below
	// the interval, which a one-minute interval never reveals.
	for _, interval := range []time.Duration{time.Minute, time.Hour, 24 * time.Hour, math.MaxInt64} {
		retry := localRetryInitial

		// Far beyond the point where doubling a time.Duration overflows int64,
		// which it does after 34 consecutive failures from a two second start.
		for cycle := 1; cycle <= 1000; cycle++ {
			var wait time.Duration
			wait, retry = nextWait(true, retry, interval)

			if wait <= 0 {
				t.Fatalf("interval %v, cycle %d: wait is %v, so the timer fires at once and the loop spins", interval, cycle, wait)
			}
			if wait > interval {
				t.Fatalf("interval %v, cycle %d: wait is %v, longer than the interval", interval, cycle, wait)
			}
		}
	}
}

func TestTheBackoffStartsOverAfterASuccess(t *testing.T) {
	const interval = time.Minute
	retry := localRetryInitial
	for range 5 {
		_, retry = nextWait(true, retry, interval)
	}

	wait, next := nextWait(false, retry, interval)
	if wait != interval {
		t.Errorf("a completed cycle waited %v rather than the interval %v", wait, interval)
	}
	if next != localRetryInitial {
		t.Errorf("the backoff carried %v into the next failure instead of starting over", next)
	}
}

func readSummary(t *testing.T, stateFile string) string {
	t.Helper()
	raw, err := os.ReadFile(summaryStateFile(stateFile))
	if err != nil {
		t.Fatalf("reading the summary: %v", err)
	}
	return string(raw)
}

func TestTheSummaryDescribesACompletedCycle(t *testing.T) {
	cfg := &config.TailscaleConfig{Enabled: true, RefreshInterval: time.Hour}
	probe := &fakeProbe{routes: map[string][]traefikapi.Route{
		"http://http-proxy:8080": nil,
		peerURL("100.64.0.2"):    {hostRoute("app.loc"), hostRoute("api.loc")},
	}}
	d := testDiscovery(t, cfg, fakeSource{document: tailnetStatus}, probe)
	report := d.runCycle(t.Context())
	if err := d.writeReport(report); err != nil {
		t.Fatal(err)
	}
	if got, want := readSummary(t, cfg.StateFile), "ok\n3 2\nmachine-b\tapp.loc,api.loc\n"; got != want {
		t.Errorf("summary = %q, want %q", got, want)
	}
}

func TestAnAbortedCycleKeepsWhatIsStillInPlace(t *testing.T) {
	cfg := &config.TailscaleConfig{Enabled: true, RefreshInterval: time.Hour}
	probe := &fakeProbe{routes: map[string][]traefikapi.Route{
		"http://http-proxy:8080": nil,
		peerURL("100.64.0.2"):    {hostRoute("app.loc")},
		peerURL("100.64.0.3"):    {hostRoute("private.loc")},
	}}
	d := testDiscovery(t, cfg, fakeSource{document: tailnetStatus}, probe)
	if err := d.writeReport(d.runCycle(t.Context())); err != nil {
		t.Fatal(err)
	}
	retained := filepath.Join(cfg.TraefikDynamicDir, "tailscale-peer-machine-b.yaml")
	withdrawn := filepath.Join(cfg.TraefikDynamicDir, "tailscale-peer-machine-c.yaml")
	for _, path := range []string{retained, withdrawn} {
		if _, err := os.Stat(path); err != nil {
			t.Fatal(err)
		}
	}

	// Machine C now belongs to a different user, and the local API fails.
	d.source = fakeSource{document: strings.Replace(tailnetStatus,
		`"machine-c", "Online": true, "UserID": 1`, `"machine-c", "Online": true, "UserID": 2`, 1)}

	probe.errs = map[string]error{cfg.LocalAPIURL: traefikapi.ErrUnreachable}
	if err := d.writeReport(d.runCycle(t.Context())); err != nil {
		t.Fatal(err)
	}
	if got, want := readSummary(t, cfg.StateFile), "aborted\n3 0\nmachine-b\tapp.loc\n"; got != want {
		t.Errorf("summary = %q, want the retained routes with no probes (%q)", got, want)
	}

	if _, err := os.Stat(retained); err != nil {
		t.Errorf("trusted route was withdrawn: %v", err)
	}
	if _, err := os.Stat(withdrawn); !os.IsNotExist(err) {
		t.Errorf("untrusted route should be absent, stat error = %v", err)
	}

	d.source = fakeSource{err: os.ErrNotExist}
	if err := d.writeReport(d.runCycle(t.Context())); err != nil {
		t.Fatal(err)
	}
	if got, want := readSummary(t, cfg.StateFile), "aborted\n0 0\n"; got != want {
		t.Errorf("summary = %q, want the untrusted routes gone (%q)", got, want)
	}
}

func TestASummaryWithNothingForwardedIsStillOk(t *testing.T) {
	cfg := &config.TailscaleConfig{Enabled: true, RefreshInterval: time.Hour}
	probe := &fakeProbe{routes: map[string][]traefikapi.Route{"http://http-proxy:8080": nil}}
	d := testDiscovery(t, cfg, fakeSource{document: tailnetStatus}, probe)
	if err := d.writeReport(d.runCycle(t.Context())); err != nil {
		t.Fatal(err)
	}
	if got, want := readSummary(t, cfg.StateFile), "ok\n3 2\n"; got != want {
		t.Errorf("summary = %q, want %q", got, want)
	}
}

func TestTheBarrierDoesNotAdvanceWhenTheSummaryCannotBeWritten(t *testing.T) {
	cfg := &config.TailscaleConfig{Enabled: true, RefreshInterval: time.Hour}
	probe := &fakeProbe{routes: map[string][]traefikapi.Route{}}
	d := testDiscovery(t, cfg, fakeSource{document: tailnetStatus}, probe)

	first := time.Now().UTC()
	if err := d.writeReport(&Report{UpdatedAt: first}); err != nil {
		t.Fatalf("writing the first report: %v", err)
	}

	// A summary path that cannot be written, so the barrier must not move past
	// a cycle whose summary never landed.
	if err := os.Remove(summaryStateFile(cfg.StateFile)); err != nil {
		t.Fatalf("clearing the summary: %v", err)
	}
	if err := os.Mkdir(summaryStateFile(cfg.StateFile), 0o755); err != nil {
		t.Fatalf("blocking the summary: %v", err)
	}

	if err := d.writeReport(&Report{UpdatedAt: first.Add(time.Minute)}); err == nil {
		t.Fatal("writing the report succeeded with an unwritable summary path")
	}

	raw, err := os.ReadFile(completedStateFile(cfg.StateFile))
	if err != nil {
		t.Fatalf("reading the completed file: %v", err)
	}
	if got := string(raw); got != first.Format(time.RFC3339Nano) {
		t.Errorf("the barrier advanced to %q while the summary was never written", got)
	}
}

func TestAnUnreadableSummaryIsNotReplacedWithZeroes(t *testing.T) {
	cfg := &config.TailscaleConfig{Enabled: true, RefreshInterval: time.Hour}
	probe := &fakeProbe{routes: map[string][]traefikapi.Route{
		"http://http-proxy:8080": nil,
		peerURL("100.64.0.2"):    {hostRoute("app.loc")},
	}}
	d := testDiscovery(t, cfg, fakeSource{document: tailnetStatus}, probe)
	if err := d.writeReport(d.runCycle(t.Context())); err != nil {
		t.Fatal(err)
	}

	before := readSummary(t, cfg.StateFile)
	path := summaryStateFile(cfg.StateFile)
	if err := os.Chmod(path, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(path, 0o644) })
	if _, err := os.ReadFile(path); err == nil {
		t.Skip("process can read files with mode 000")
	}

	probe.errs = map[string]error{cfg.LocalAPIURL: traefikapi.ErrUnreachable}
	err := d.writeReport(d.runCycle(t.Context()))
	if !errors.Is(err, os.ErrPermission) {
		t.Errorf("writeReport error = %v, want the summary read permission error", err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if after := readSummary(t, cfg.StateFile); after != before {
		t.Errorf("summary changed from %q to %q", before, after)
	}
}

func TestRefreshAcknowledgesOnlyRequestsClaimedBeforeItsCycle(t *testing.T) {
	cfg := &config.TailscaleConfig{Enabled: true}
	d := testDiscovery(t, cfg, fakeSource{document: tailnetStatus}, &fakeProbe{})
	dir := filepath.Dir(cfg.StateFile)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	first := filepath.Join(dir, ".peers-refresh-first")
	second := filepath.Join(dir, ".peers-refresh-second")
	writePeerFixture(t, first, "")
	requests := d.refreshRequests()
	writePeerFixture(t, second, "")
	d.acknowledgeRefresh(requests)
	for path, want := range map[string]string{first: "done\n", second: ""} {
		got, err := os.ReadFile(path)
		if err != nil || string(got) != want {
			t.Errorf("%s = %q, want %q (err %v)", path, got, want, err)
		}
	}
	pending := d.refreshRequests()
	if len(pending) != 1 || pending[0] != second {
		t.Fatalf("next cycle's requests = %v, want only %s", pending, second)
	}
}

// Package main implements peer discovery: it asks a status source which
// machines belong to this user, reads the routing table each one publishes, and
// forwards a hostname this machine does not serve to the machine that does.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/sparkfabrik/http-proxy/pkg/config"
	"github.com/sparkfabrik/http-proxy/pkg/logger"
	"github.com/sparkfabrik/http-proxy/pkg/netbirdlogin"
	"github.com/sparkfabrik/http-proxy/pkg/statefile"
	"github.com/sparkfabrik/http-proxy/pkg/tailscale"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM, syscall.SIGQUIT)
	defer stop()

	switch {
	case len(os.Args) == 2 && os.Args[1] == "serve", startedByOldName(os.Args):
		serve(ctx)
	case len(os.Args) == 3 && os.Args[1] == "login" && os.Args[2] == "netbird":
		cfg := config.LoadNetBird()
		err := netbirdlogin.Run(ctx, netbirdlogin.Options{
			StatusFile: cfg.StatusFile, StatusMaxAge: cfg.StatusMaxAge, SnapshotFile: cfg.SnapshotFile,
			Issuer: os.Getenv("HTTP_PROXY_NETBIRD_ISSUER"), ClientID: os.Getenv("HTTP_PROXY_NETBIRD_CLIENT_ID"),
		}, os.Stdout)
		if err != nil {
			fmt.Fprintf(os.Stderr, "%s\n", err)
			os.Exit(1)
		}
	case len(os.Args) == 3 && os.Args[1] == "check-status" && (os.Args[2] == tailscaleNetwork || os.Args[2] == netbirdNetwork):
		if err := checkStatus(ctx, os.Args[2], os.Stderr); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	default:
		fmt.Fprintln(os.Stderr, "Usage: peers serve | peers login netbird")
		os.Exit(2)
	}
}

func serve(ctx context.Context) {
	cfg := config.LoadTailscale()
	if err := cfg.Validate(); err != nil {
		fmt.Fprintf(os.Stderr, "Invalid configuration: %v\n", err)
		os.Exit(1)
	}

	log := logger.NewWithEnv("peers")

	source, err := newSource(cfg)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Failed to select a peer source: %v\n", err)
		os.Exit(1)
	}

	owner, err := statefile.HostOwner()
	if err == nil {
		err = owner.HandBack("/state")
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "Host state ownership: %v\n", err)
		os.Exit(1)
	}

	d := newDiscovery(cfg, log, source, httpProbe)
	d.netbird = config.LoadNetBird()
	d.stateOwner = owner
	d.enableOrigins = [2]string{os.Getenv("HTTP_PROXY_TAILSCALE_ENABLED_ORIGIN"), os.Getenv("HTTP_PROXY_NETBIRD_ENABLED_ORIGIN")}
	if cfg.Source == config.TailscaleSourceSocket {
		// The host can publish Tailscale status even when peer routing does
		// not mount the daemon socket.
		d.overlapSource = tailscale.NewFileSource(cfg.StatusFile, cfg.StatusMaxAge)
	}

	// Clears the routes a previous enabled run left behind.
	if !cfg.Enabled && !d.netbird.Enabled {
		log.Info("Peer routing is disabled",
			"hint", "set HTTP_PROXY_TAILSCALE_ENABLED=true to enable it")
		if err := d.reconcileConfigs(nil); err != nil {
			log.Error("Failed to remove peer configuration", "error", err)
		}
		if err := d.writeReport(d.newReport()); err != nil {
			log.Error("Failed to write the peer report", "error", err)
		}
		<-ctx.Done()
		return
	}

	log.Info("Starting peer discovery",
		"source", cfg.Source,
		"refresh_interval", cfg.RefreshInterval.String(),
		"status_max_age", cfg.StatusMaxAge.String())

	hup := make(chan os.Signal, 1)
	signal.Notify(hup, syscall.SIGHUP)
	defer signal.Stop(hup)

	run(ctx, d, hup)

	// Withdraws every route on the way out.
	if err := d.reconcileConfigs(nil); err != nil {
		log.Error("Failed to withdraw peer routes on shutdown", "error", err)
	}
	log.Info("Shutting down gracefully")
}

// newSource builds the source of tailnet status documents.
func newSource(cfg *config.TailscaleConfig) (tailscale.Source, error) {
	switch cfg.Source {
	case config.TailscaleSourceSocket:
		return tailscale.NewSocketSource(cfg.TailscaleSocket, probeTimeout), nil
	case config.TailscaleSourceFile:
		return tailscale.NewFileSource(cfg.StatusFile, cfg.StatusMaxAge), nil
	default:
		return nil, fmt.Errorf("unknown peer source %q", cfg.Source)
	}
}

// The first wait after a cycle that could not read the local routing table.
const localRetryInitial = 2 * time.Second

// nextWait returns how long to wait after a cycle and the backoff to carry.
func nextWait(failed bool, retry, interval time.Duration) (wait, next time.Duration) {
	if !failed {
		return interval, localRetryInitial
	}
	// Never double past the interval: an unbounded retry overflows int64
	// nanoseconds after 34 failures and turns the wait negative, which fires
	// the timer at once and spins the loop.
	next = interval
	if retry < interval/2 {
		next = retry * 2
	}
	return min(retry, interval), next
}

// run polls until the context is cancelled, and runs a cycle at once on a signal.
func run(ctx context.Context, d *discovery, hup <-chan os.Signal) {
	timer := time.NewTimer(d.config.RefreshInterval)
	defer timer.Stop()

	retry := localRetryInitial
	forced := false

	for {
		var requested []string
		if forced {
			requested = d.refreshRequests()
		}
		report := d.runCycle(ctx)
		if err := d.writeReport(report); err != nil {
			d.logger.Error("Failed to write the peer report", "error", err, "state_file", d.config.StateFile)
		} else {
			d.acknowledgeRefresh(requested)
		}

		// A cycle that read nothing locally probed nothing, so it is retried
		// before the interval rather than after it. A forced cycle does not
		// clear the backoff: the signal does not fix whatever is failing, and a
		// cycle that succeeds clears it anyway.
		var wait time.Duration
		wait, retry = nextWait(report.LocalError != "", retry, d.config.RefreshInterval)

		timer.Stop()
		timer.Reset(wait)

		select {
		case <-ctx.Done():
			return
		case <-hup:
			forced = true
		case <-timer.C:
			forced = false
		}
	}
}

// startedByOldName reports a start from a compose file written before the
// binary was renamed, which runs it as tailscale-peers with no arguments.
func startedByOldName(args []string) bool {
	return len(args) == 1 && filepath.Base(args[0]) == "tailscale-peers"
}

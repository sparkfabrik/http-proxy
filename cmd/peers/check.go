package main

import (
	"context"
	"fmt"
	"io"
	"time"

	"github.com/sparkfabrik/http-proxy/pkg/config"
	"github.com/sparkfabrik/http-proxy/pkg/netbird"
	"github.com/sparkfabrik/http-proxy/pkg/tailscale"
)

func checkStatus(ctx context.Context, network string, out io.Writer) error {
	tsConfig, nbConfig := config.LoadTailscale(), config.LoadNetBird()
	ts, tsErr := tailscale.NewFileSource(tsConfig.StatusFile, tsConfig.StatusMaxAge).Status(ctx)
	nb, nbErr := netbird.ReadStatus(nbConfig.StatusFile, time.Now(), nbConfig.StatusMaxAge)
	if network == tailscaleNetwork {
		if tsErr != nil {
			return fmt.Errorf("%w. Run tailscale status, then tailscale up if disconnected", tsErr)
		}
		if ts.BackendState != "Running" {
			return fmt.Errorf("Tailscale is not connected. Run tailscale up and check tailscale status")
		}
		if ts.Self.UserID == 0 {
			return fmt.Errorf("Tailscale status is missing the local user. Run tailscale status and check the active profile")
		}
	} else if nbErr != nil {
		return fmt.Errorf("%w. %s", nbErr, netbird.StatusFix(nbErr))
	}
	if tsErr == nil && ts.BackendState == "Running" && nb != nil && nb.Range.Overlaps(tailscaleRange) {
		fmt.Fprintf(out, "NetBird's %s overlaps Tailscale's %s. Overlapping addresses are skipped while both VPNs are up.\n", nb.Range, tailscaleRange)
	}
	return nil
}

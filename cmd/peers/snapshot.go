package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/sparkfabrik/http-proxy/pkg/netbird"
	"github.com/sparkfabrik/http-proxy/pkg/statefile"
	"github.com/sparkfabrik/http-proxy/pkg/traefikapi"
)

const snapshotFix = "Run spark-http-proxy peers login netbird to update your device snapshot."

type PeerWarning struct {
	Peer      string `json:"peer,omitempty"`
	Address   string `json:"address,omitempty"`
	Message   string `json:"message"`
	Fix       string `json:"fix"`
	untrusted bool
}

func (d *discovery) publishSnapshot(created time.Time) error {
	path := filepath.Join(d.config.TraefikDynamicDir, traefikapi.SnapshotMiddlewareName+".yaml")
	if created.IsZero() {
		if err := os.Remove(path); !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	data := fmt.Appendf(nil, "http:\n  middlewares:\n    %s:\n      headers:\n        customResponseHeaders:\n          %s: %q\n",
		traefikapi.SnapshotMiddlewareName, traefikapi.SnapshotHeader, created.UTC().Format(time.RFC3339Nano))
	if previous, err := os.ReadFile(path); err == nil && bytes.Equal(previous, data) {
		return nil
	}
	if err := os.MkdirAll(d.config.TraefikDynamicDir, configDirPermissions); err != nil {
		return err
	}
	return (statefile.Owner{}).Write(path, data, configFilePermissions)
}

func (r *Report) snapshotWarnings(results []probeResult) {
	nb := r.Networks[1]
	haveSnapshot := nb.Enabled && !nb.SnapshotCreatedAt.IsZero()
	if haveSnapshot && r.UpdatedAt.Sub(nb.SnapshotCreatedAt) >= 90*24*time.Hour {
		r.Warnings = append(r.Warnings, PeerWarning{Message: "The NetBird snapshot is at least 90 days old. Devices may have been added.", Fix: snapshotFix})
	}
	for _, result := range results {
		switch {
		case result.skipState == overlapState:
			// Keep overlap details in the JSON report.
			r.Warnings = append(r.Warnings, PeerWarning{Peer: result.name, Address: result.address, Message: overlapState + ". " + result.skipReason, Fix: result.fix, untrusted: result.untrustedReason != ""})
		case result.network == netbirdNetwork && (result.skipState == netbird.NotOnNetwork || result.skipState == netbird.SavedIPDiffers):
			r.Warnings = append(r.Warnings, PeerWarning{Peer: result.name, Address: result.address, Message: result.skipState, Fix: snapshotFix})
		case haveSnapshot && result.status == statusOK && result.snapshotCreatedAt.After(nb.SnapshotCreatedAt):
			r.Warnings = append(r.Warnings, PeerWarning{Peer: result.name, Address: result.address, Message: "reports a newer NetBird snapshot", Fix: snapshotFix})
		}
	}
}

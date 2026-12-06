package main

import (
	"os"
	"path/filepath"
	"strings"
)

// A forced cycle claims the requests present before reading its inputs. This
// keeps a periodic cycle or another caller's earlier refresh from acknowledging it.
func (d *discovery) refreshRequests() []string {
	dir := filepath.Dir(d.config.StateFile)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var paths []string
	for _, entry := range entries {
		if !entry.Type().IsRegular() || !strings.HasPrefix(entry.Name(), ".peers-refresh-") {
			continue
		}
		if info, err := entry.Info(); err == nil && info.Size() == 0 {
			paths = append(paths, filepath.Join(dir, entry.Name()))
		}
	}
	return paths
}

func (d *discovery) acknowledgeRefresh(requests []string) {
	for _, path := range requests {
		// If the caller already stopped waiting, leave the state directory alone.
		if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() {
			continue
		}
		if err := d.stateOwner.Write(path, []byte("done\n"), 0o600); err != nil {
			d.logger.Error("Failed to acknowledge peer refresh", "error", err)
		}
	}
}

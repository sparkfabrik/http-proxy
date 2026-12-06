package netbird

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// Write atomically replaces the snapshot with a private file owned by the caller.
func (snapshot *Snapshot) Write(path string) error {
	if err := snapshot.validate(); err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".netbird-snapshot-*.tmp")
	if err != nil {
		return fmt.Errorf("create NetBird device snapshot: %w", err)
	}
	defer os.Remove(file.Name())
	defer file.Close()
	if err := file.Chmod(0o600); err != nil {
		return fmt.Errorf("set NetBird device snapshot permissions: %w", err)
	}
	if err := json.NewEncoder(file).Encode(snapshot); err != nil {
		return fmt.Errorf("write NetBird device snapshot: %w", err)
	}
	if err := file.Sync(); err != nil {
		return fmt.Errorf("sync NetBird device snapshot: %w", err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("close NetBird device snapshot: %w", err)
	}
	if err := os.Rename(file.Name(), path); err != nil {
		return fmt.Errorf("replace NetBird device snapshot: %w", err)
	}
	return nil
}

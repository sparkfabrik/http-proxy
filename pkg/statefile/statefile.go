// Package statefile publishes files for the host user from a container.
package statefile

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"syscall"

	"golang.org/x/sys/unix"
)

type Owner struct {
	uid, gid int
	set      bool
}

func HostOwner() (Owner, error) {
	uid, gid := os.Getenv("HTTP_PROXY_HOST_UID"), os.Getenv("HTTP_PROXY_HOST_GID")
	if uid == "" && gid == "" {
		return Owner{}, nil
	}
	u, uidErr := strconv.ParseUint(uid, 10, 31)
	g, gidErr := strconv.ParseUint(gid, 10, 31)
	if uidErr != nil || gidErr != nil {
		return Owner{}, fmt.Errorf("HTTP_PROXY_HOST_UID and HTTP_PROXY_HOST_GID must be numeric IDs")
	}
	return Owner{uid: int(u), gid: int(g), set: true}, nil
}

// HandBack changes only root-owned regular files directly inside dir.
func (o Owner) HandBack(dir string) error {
	if !o.set || os.Geteuid() != 0 {
		return nil
	}
	root, err := os.OpenRoot(dir)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer root.Close()
	directory, err := root.Open(".")
	if err != nil {
		return err
	}
	defer directory.Close()
	entries, err := directory.ReadDir(-1)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !entry.Type().IsRegular() {
			continue
		}
		// os.Root follows in-tree symlinks. Open the final name ourselves
		// so a symlink swapped in after ReadDir is skipped as well.
		fd, err := unix.Openat(int(directory.Fd()), entry.Name(), unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
		if errors.Is(err, unix.ENOENT) || errors.Is(err, unix.ELOOP) {
			continue
		}
		if err != nil {
			return fmt.Errorf("open state file %q: %w", entry.Name(), err)
		}
		f := os.NewFile(uintptr(fd), entry.Name())
		info, err := f.Stat()
		if err == nil && info.Mode().IsRegular() {
			stat := info.Sys().(*syscall.Stat_t)
			if stat.Uid == 0 && stat.Nlink == 1 {
				err = f.Chown(o.uid, o.gid)
			}
		}
		f.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

// Write publishes a complete file with the host's ownership and requested mode.
func (o Owner) Write(path string, data []byte, mode os.FileMode) error {
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if _, err := f.Write(data); err != nil {
		return err
	}
	if o.set && (o.uid != os.Geteuid() || o.gid != os.Getegid()) {
		if err := f.Chown(o.uid, o.gid); err != nil {
			return err
		}
	}
	if err := f.Chmod(mode); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

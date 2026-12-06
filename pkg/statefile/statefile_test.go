package statefile

import (
	"io"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
)

func TestWritePublishesAnOwnedRegularFile(t *testing.T) {
	t.Setenv("HTTP_PROXY_HOST_UID", strconv.Itoa(os.Getuid()))
	t.Setenv("HTTP_PROXY_HOST_GID", strconv.Itoa(os.Getgid()))
	owner, err := HostOwner()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "state")
	if err := os.WriteFile(path, []byte("previous"), 0o644); err != nil {
		t.Fatal(err)
	}
	previous, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer previous.Close()
	if err := owner.Write(path, []byte("current"), 0o600); err != nil {
		t.Fatal(err)
	}
	contents, err := io.ReadAll(previous)
	if err != nil || string(contents) != "previous" {
		t.Fatal("data was overwritten in place")
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	st := info.Sys().(*syscall.Stat_t)
	if int(st.Uid) != os.Getuid() || int(st.Gid) != os.Getgid() || info.Mode().Perm() != 0o600 {
		t.Fatalf("published file has uid=%d gid=%d mode=%o", st.Uid, st.Gid, info.Mode().Perm())
	}
}

func TestHandBackOnlyChangesRootOwnedStateFiles(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("changing a root-owned fixture requires root")
	}
	dir := t.TempDir()
	state := filepath.Join(dir, "state")
	if err := os.Mkdir(state, 0o755); err != nil {
		t.Fatal(err)
	}
	regular, outside := filepath.Join(state, "legacy.json"), filepath.Join(dir, "outside.json")
	for _, path := range []string{regular, outside} {
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	symlink := filepath.Join(state, "symlink")
	if err := os.Symlink(outside, symlink); err != nil {
		t.Fatal(err)
	}
	hardlink := filepath.Join(state, "hardlink")
	if err := os.Link(outside, hardlink); err != nil {
		t.Fatal(err)
	}
	owner := Owner{uid: 12345, gid: 12345, set: true}
	if err := owner.HandBack(state); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]int{regular: owner.uid, outside: 0, symlink: 0, hardlink: 0, state: 0} {
		info, err := os.Lstat(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := int(info.Sys().(*syscall.Stat_t).Uid); got != want {
			t.Errorf("%q owner = %d, want %d", path, got, want)
		}
	}
}

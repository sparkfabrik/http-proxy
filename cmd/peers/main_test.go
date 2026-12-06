package main

import "testing"

func TestTheOldBinaryNameStartsTheService(t *testing.T) {
	cases := []struct {
		args []string
		want bool
	}{
		{[]string{"/usr/local/bin/tailscale-peers"}, true},
		{[]string{"tailscale-peers"}, true},
		{[]string{"/usr/local/bin/tailscale-peers", "login", "netbird"}, false},
		{[]string{"/usr/local/bin/peers"}, false},
	}
	for _, c := range cases {
		if got := startedByOldName(c.args); got != c.want {
			t.Errorf("startedByOldName(%q) = %v, want %v", c.args, got, c.want)
		}
	}
}

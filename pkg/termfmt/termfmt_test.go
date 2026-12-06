package termfmt

import "testing"

func TestStyleAndTable(t *testing.T) {
	styled := OK.Render("✓ próxy", true)
	if styled != "\x1b[32m✓ próxy\x1b[0m" || OK.Render("✓ próxy", false) != "✓ próxy" {
		t.Fatalf("unexpected style: %q", styled)
	}
	rows := [][]string{
		{"STATE", "MACHINE", "ADDRESS"},
		{styled, "a-very-long-machine-name", "100.64.0.2"},
		{"offline", "é", "100.64.0.3"},
	}
	want := "  STATE    MACHINE                   ADDRESS\n" +
		"  ✓ próxy  a-very-long-machine-name  100.64.0.2\n" +
		"  offline  é                         100.64.0.3\n"
	if got := ansi.ReplaceAllString(Table("  ", rows), ""); got != want {
		t.Errorf("table = %q, want %q", got, want)
	}
}

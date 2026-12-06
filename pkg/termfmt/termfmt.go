// Package termfmt formats plain and ANSI terminal output.
package termfmt

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

type Style string

const (
	OK      Style = "32"
	Dim     Style = "2"
	Warning Style = "33"
	Error   Style = "31"
	Header  Style = "1"
)

func (s Style) Render(value string, color bool) string {
	if !color || value == "" {
		return value
	}
	return "\x1b[" + string(s) + "m" + value + "\x1b[0m"
}

var ansi = regexp.MustCompile("\x1b\\[[0-?]*[ -/]*[@-~]")

// Table aligns columns by rune count, ignoring ANSI control sequences.
// Rows may omit trailing cells.
func Table(indent string, rows [][]string) string {
	var widths []int
	for _, row := range rows {
		for len(widths) < len(row) {
			widths = append(widths, 0)
		}
		for i, cell := range row {
			widths[i] = max(widths[i], visibleWidth(cell))
		}
	}

	var b strings.Builder
	for _, row := range rows {
		b.WriteString(indent)
		for i, cell := range row {
			b.WriteString(cell)
			if i < len(row)-1 {
				b.WriteString(strings.Repeat(" ", widths[i]-visibleWidth(cell)+2))
			}
		}
		b.WriteByte('\n')
	}
	return b.String()
}

func visibleWidth(value string) int {
	return utf8.RuneCountInString(ansi.ReplaceAllString(value, ""))
}

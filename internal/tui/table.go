package tui

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
)

// col is a table column: its heading, width, alignment, and whether it
// is one to leave out on a narrow terminal.
type col struct {
	head  string
	width int
	right bool
	minor bool
	grow  bool // takes the room the others leave
}

// narrow is where minor columns go.
const narrow = 80

// fit cuts s to w cells, with "…" when cut, and pads it.
func fit(s string, w int, right bool) string {
	if w <= 0 {
		return ""
	}
	if lipgloss.Width(s) > w {
		r := []rune(s)
		for len(r) > 0 && lipgloss.Width(string(r))+1 > w {
			r = r[:len(r)-1]
		}
		s = string(r) + "…"
	}
	pad := strings.Repeat(" ", max(w-lipgloss.Width(s), 0))
	if right {
		return pad + s
	}
	return s + pad
}

// table lays rows out in width cells, the row at cursor marked (-1 none).
func table(cols []col, rows [][]string, width, cursor int) string {
	keep := make([]int, 0, len(cols))
	for i, c := range cols {
		if !c.minor || width >= narrow {
			keep = append(keep, i)
		}
	}
	used, grow := 2, -1
	for _, i := range keep {
		used += cols[i].width + 1
		if cols[i].grow {
			grow = i
		}
	}
	widths := map[int]int{}
	for _, i := range keep {
		widths[i] = cols[i].width
	}
	if grow >= 0 {
		widths[grow] = max(cols[grow].width+width-used, cols[grow].width)
		if used > width { // too narrow even so: the growing column gives way
			widths[grow] = max(cols[grow].width-(used-width), 4)
		}
	}
	line := func(cells []string, mark string) string {
		var b strings.Builder
		b.WriteString(mark)
		for _, i := range keep {
			v := ""
			if i < len(cells) {
				v = cells[i]
			}
			b.WriteString(fit(v, widths[i], cols[i].right))
			b.WriteByte(' ')
		}
		return strings.TrimRight(b.String(), " ")
	}
	heads := make([]string, len(cols))
	for i, c := range cols {
		heads[i] = c.head
	}
	out := []string{dim.Render(line(heads, "  "))}
	for r, cells := range rows {
		if r == cursor {
			out = append(out, selected.Render(line(cells, "› ")))
		} else {
			out = append(out, line(cells, "  "))
		}
	}
	return strings.Join(out, "\n")
}

var (
	dim      = lipgloss.NewStyle().Faint(true)
	bold     = lipgloss.NewStyle().Bold(true)
	selected = lipgloss.NewStyle().Reverse(true)
	accent   = lipgloss.NewStyle().Foreground(lipgloss.Color("6")).Bold(true)
	warn     = lipgloss.NewStyle().Foreground(lipgloss.Color("3"))
)

// bar is a bar of n eighths-of-a-cell blocks for v of top, at most w cells.
func bar(v, top float64, w int) string {
	if top <= 0 || v <= 0 || w <= 0 {
		return ""
	}
	eighths := int(v / top * float64(w*8))
	full, part := eighths/8, eighths%8
	s := strings.Repeat("█", full)
	if part > 0 {
		s += string([]rune("▏▎▍▌▋▊▉")[part-1])
	}
	if s == "" {
		s = "▏"
	}
	return s
}

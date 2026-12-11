// Package share draws code-speed's numbers as SVG to show others: the
// year in review, a GitHub profile card and the activity calendar. Pure
// functions of their input: no fonts embedded, nothing fetched, and never
// a project, a path or a session's title.
package share

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/daemonx666/code-speed/internal/engine"
)

// Options say how a picture reads.
type Options struct {
	// Theme is "light", "dark" or "auto" (the viewer's own, by
	// prefers-color-scheme: what GitHub shows each reader)
	Theme string
	// Lang is "zh-CN" or English
	Lang string
	// Money formats an amount; nil leaves every amount out
	Money func(micro int64) string
	// Count formats a count of tokens ("1.2M", "1.2万")
	Count func(n int64) string
}

func (o Options) zh() bool { return o.Lang == "zh-CN" }

func (o Options) count(n int64) string {
	if o.Count != nil {
		return o.Count(n)
	}
	return fmt.Sprint(n)
}

// palette is the panel's own colours.
type palette struct{ bg, card, fg, fg2, muted, line, accent, empty string }

var (
	light = palette{"#f4f4f6", "#ffffff", "#1c1c21", "#4b4b53", "#85858d", "#e3e3e8", "#4f46e5", "#ebebef"}
	dark  = palette{"#1a1a1e", "#232327", "#ededf1", "#b9b9c1", "#8b8b94", "#33333a", "#a5b4fc", "#2d2d33"}
)

func (p palette) css() string {
	return fmt.Sprintf(`.bg{fill:%s}.card{fill:%s}.fg{fill:%s}.fg2{fill:%s}.mu{fill:%s}.ln{stroke:%s}.ac{fill:%s}.l0{fill:%s}`+
		`.l1,.l2,.l3,.l4{fill:%s}.l1{fill-opacity:.22}.l2{fill-opacity:.45}.l3{fill-opacity:.7}`,
		p.bg, p.card, p.fg, p.fg2, p.muted, p.line, p.accent, p.empty, p.accent)
}

const font = `-apple-system,BlinkMacSystemFont,"SF Pro Text","Segoe UI","PingFang SC","Microsoft YaHei",system-ui,sans-serif`

// svg is a picture being drawn.
type svg struct{ b bytes.Buffer }

func newSVG(w, h int, title string, o Options) *svg {
	s := &svg{}
	fmt.Fprintf(&s.b, `<svg xmlns="http://www.w3.org/2000/svg" width="%d" height="%d" viewBox="0 0 %d %d" role="img" aria-label="%s">`,
		w, h, w, h, esc(title))
	fmt.Fprintf(&s.b, `<title>%s</title><style>text{font-family:%s}.b{font-weight:650}.n{font-variant-numeric:tabular-nums}`, esc(title), esc(font))
	switch o.Theme {
	case "dark":
		s.b.WriteString(dark.css())
	case "auto":
		s.b.WriteString(light.css() + "@media (prefers-color-scheme:dark){" + dark.css() + "}")
	default:
		s.b.WriteString(light.css())
	}
	s.b.WriteString(`</style>`)
	return s
}

func (s *svg) raw(format string, a ...any) { fmt.Fprintf(&s.b, format, a...) }

// text draws one line; anchor is "start", "middle" or "end".
func (s *svg) text(x, y float64, size float64, class, anchor, t string) {
	s.raw(`<text x="%.1f" y="%.1f" font-size="%.0f" class="%s" text-anchor="%s">%s</text>`, x, y, size, class, anchor, esc(t))
}

func (s *svg) rect(x, y, w, h, r float64, class, fill string) {
	style := ""
	if fill != "" {
		style = fmt.Sprintf(` style="fill:%s"`, esc(fill))
	}
	s.raw(`<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" rx="%.1f" class="%s"%s/>`, x, y, w, h, r, class, style)
}

func (s *svg) bytes() []byte {
	s.b.WriteString(`</svg>`)
	return s.b.Bytes()
}

func esc(t string) string {
	var b strings.Builder
	xml.EscapeText(&b, []byte(t))
	return b.String()
}

// cut shortens t to n characters with "…".
func cut(t string, n int) string {
	r := []rune(t)
	if len(r) <= n {
		return t
	}
	return string(r[:n-1]) + "…"
}

func speed(v float64) string {
	if v >= 100 {
		return fmt.Sprintf("%.0f", v)
	}
	return fmt.Sprintf("%.1f", v)
}

// levels splits the active days' values at their quartiles, as the
// panel's calendar does: 0 for none, 1–4 for more.
func levels(vals []int64) func(int64) int {
	var act []int64
	for _, v := range vals {
		if v > 0 {
			act = append(act, v)
		}
	}
	sort.Slice(act, func(i, j int) bool { return act[i] < act[j] })
	q := func(f float64) int64 {
		if len(act) == 0 {
			return 0
		}
		return act[min(len(act)-1, int(f*float64(len(act))))]
	}
	c1, c2, c3 := q(.25), q(.5), q(.75)
	return func(v int64) int {
		switch {
		case v <= 0:
			return 0
		case v <= c1:
			return 1
		case v <= c2:
			return 2
		case v <= c3:
			return 3
		}
		return 4
	}
}

// grid draws days as a week-column calendar from (x, y), cell big with
// gap between; weeks start on Sunday. It returns the columns drawn.
func (s *svg) grid(days []engine.ActDay, value func(engine.ActDay) int64, x, y, cell, gap float64) int {
	if len(days) == 0 {
		return 0
	}
	vals := make([]int64, len(days))
	for i, d := range days {
		vals[i] = value(d)
	}
	level := levels(vals)
	first, _ := time.Parse(time.DateOnly, days[0].Date)
	offset := int(first.Weekday())
	cols := 0
	for i, d := range days {
		k := i + offset
		col, row := k/7, k%7
		cols = max(cols, col+1)
		s.raw(`<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" rx="%.1f" class="l%d"><title>%s</title></rect>`,
			x+float64(col)*(cell+gap), y+float64(row)*(cell+gap), cell, cell, cell/5, level(vals[i]), esc(d.Date))
	}
	return cols
}

// months labels the first week starting in each month, above the grid.
func (s *svg) months(days []engine.ActDay, x, y, step float64, zh bool) {
	s.monthsSized(days, x, y, step, zh, 11)
}

func (s *svg) monthsSized(days []engine.ActDay, x, y, step float64, zh bool, size float64) {
	if len(days) == 0 {
		return
	}
	first, _ := time.Parse(time.DateOnly, days[0].Date)
	offset := int(first.Weekday())
	last, lastCol := "", -9
	for i, d := range days {
		k := i + offset
		if k%7 != 0 && i != 0 {
			continue
		}
		m := d.Date[5:7]
		col := k / 7
		if m == last || col-lastCol < 3 {
			continue
		}
		last, lastCol = m, col
		t, _ := time.Parse(time.DateOnly, d.Date)
		name := t.Format("Jan")
		if zh {
			name = fmt.Sprintf("%d月", int(t.Month()))
		}
		s.text(x+float64(col)*step, y, size, "mu", "start", name)
	}
}

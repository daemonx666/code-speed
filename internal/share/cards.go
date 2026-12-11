package share

import (
	"fmt"
	"time"

	"github.com/daemonx666/code-speed/internal/engine"
)

// words are the pictures' few labels.
type words struct {
	tokens, requests, activeDays, longest, days, agents, models, fastest, peakDay, busyDay string
	through, cost, costNote, made, current, all, last30, top, fastModel, streak            string
	none, less, more, cost30                                                               string
}

func wordsFor(o Options) words {
	if o.zh() {
		return words{tokens: "token", requests: "次请求", activeDays: "活跃天数", longest: "最长连续", days: "天",
			agents: "最常用的工具", models: "最常用的模型", fastest: "最快的模型", peakDay: "最快的一天", busyDay: "最忙的一天",
			through: "截至 %d 月 %d 日", cost: "API 价格折算 %s", costNote: "按 API 价格估算，不是实际账单", made: "生成于 %s",
			current: "当前连续", all: "全部 token", last30: "近 30 天 token", top: "最常用工具", fastModel: "最快模型",
			streak: "%d 天", none: "—", less: "少", more: "多", cost30: "近 30 天 · 按 API 价格"}
	}
	return words{tokens: "tokens", requests: "requests", activeDays: "Active days", longest: "Longest streak", days: "days",
		agents: "Top agents", models: "Top models", fastest: "Fastest model", peakDay: "Fastest day", busyDay: "Busiest day",
		through: "through %s", cost: "%s at API prices", costNote: "estimated from API list prices, not a bill", made: "Made %s",
		current: "Current streak", all: "All tokens", last30: "Tokens, 30 days", top: "Top agent", fastModel: "Fastest model",
		streak: "%d days", none: "—", less: "Less", more: "More", cost30: "30 days at API prices"}
}

func shortDate(date string, zh bool) string {
	t, err := time.Parse(time.DateOnly, date)
	if err != nil {
		return date
	}
	if zh {
		return fmt.Sprintf("%d 月 %d 日", int(t.Month()), t.Day())
	}
	return t.Format("Jan 2")
}

// Year draws the year in review, 1080×1350.
func Year(y engine.YearSummary, o Options) []byte {
	const W, H, pad = 1080, 1350, 72.0
	w := wordsFor(o)
	zh := o.zh()
	title := fmt.Sprintf("code-speed %d", y.Year)
	s := newSVG(W, H, title, o)
	s.rect(0, 0, W, H, 0, "card", "")
	// the year, and how far it goes
	s.text(pad, 100, 26, "ac b", "start", "code-speed")
	s.text(pad, 210, 108, "fg b n", "start", fmt.Sprint(y.Year))
	if y.Partial {
		t, _ := time.Parse(time.DateOnly, y.Through)
		through := fmt.Sprintf(w.through, t.Format("Jan 2"))
		if zh {
			through = fmt.Sprintf(w.through, int(t.Month()), t.Day())
		}
		s.text(pad+300, 210, 30, "mu", "start", through)
	}
	// the total, big, and three counts under it
	s.text(pad, 345, 96, "fg b n", "start", o.count(y.Tokens))
	s.text(pad, 395, 30, "mu", "start", w.tokens)
	stats := [][2]string{{o.count(y.Requests), w.requests}, {fmt.Sprint(y.ActiveDays), w.activeDays},
		{fmt.Sprintf(w.streak, y.Longest), w.longest}}
	for i, st := range stats {
		x := pad + float64(i)*312
		s.text(x, 490, 52, "fg b n", "start", st[0])
		s.text(x, 532, 24, "mu", "start", st[1])
	}
	s.raw(`<line x1="%.0f" y1="580" x2="%.0f" y2="580" class="ln" stroke-width="2"/>`, pad, W-pad)
	// top agents with their colours, and top models
	list := func(x float64, head string, rows []engine.Ranked) {
		s.text(x, 640, 24, "mu b", "start", head)
		var top int64
		for _, r := range rows {
			top = max(top, r.Tokens)
		}
		for i, r := range rows {
			yy := 690 + float64(i)*64
			color := r.Color
			if color == "" {
				color = light.accent
			}
			s.rect(x, yy-22, 16, 16, 8, "", color)
			s.text(x+30, yy-7, 28, "fg", "start", cut(r.Label, 18))
			s.text(x+438, yy-7, 26, "fg2 n", "end", o.count(r.Tokens))
		}
		if len(rows) == 0 {
			s.text(x, 690, 28, "mu", "start", w.none)
		}
	}
	list(pad, w.agents, y.Agents)
	list(pad+480, w.models, y.Models)
	// three records
	tiles := [][3]string{{w.fastest, w.none, ""}, {w.peakDay, w.none, ""}, {w.busyDay, w.none, ""}}
	if f := y.Fastest; f != nil {
		tiles[0] = [3]string{w.fastest, speed(f.P50) + " tok/s", cut(f.Model, 20)}
	}
	if y.PeakDay != "" {
		tiles[1] = [3]string{w.peakDay, speed(y.Peak) + " tok/s", shortDate(y.PeakDay, zh)}
	}
	if y.BusyDay != "" {
		tiles[2] = [3]string{w.busyDay, o.count(y.BusyTotal) + " " + w.tokens, shortDate(y.BusyDay, zh)}
	}
	tw := (W - 2*pad - 2*24) / 3
	for i, t := range tiles {
		x := pad + float64(i)*(tw+24)
		s.rect(x, 900, tw, 150, 18, "bg", "")
		s.text(x+24, 944, 22, "mu", "start", t[0])
		s.text(x+24, 994, 34, "fg b n", "start", t[1])
		s.text(x+24, 1030, 22, "fg2", "start", t[2])
	}
	// the year as a calendar
	cell := (W - 2*pad - 52*4) / 53
	s.monthsSized(y.Days, pad, 1104, cell+4, zh, 18)
	s.grid(y.Days, func(d engine.ActDay) int64 { return d.Tokens }, pad, 1118, cell, 4)
	// the cost, only when asked for
	if o.Money != nil {
		s.text(pad, 1296, 26, "fg b", "start", fmt.Sprintf(w.cost, o.Money(y.CostMicro)))
		s.text(pad, 1326, 18, "mu", "start", w.costNote)
	}
	s.text(W-pad, 1326, 18, "mu", "end", "code-speed")
	return s.bytes()
}

// Card items, at most MaxCardItems of them.
const (
	CardTokens30  = "tokens30"
	CardTokensAll = "tokensAll"
	CardStreak    = "streak"
	CardTop       = "top"
	CardFastest   = "fastest"
	CardHeat30    = "heat30"
	CardCost30    = "cost30"

	MaxCardItems = 4
)

// CardItems are the items a card can hold, in the order offered.
var CardItems = []string{CardTokens30, CardTokensAll, CardStreak, CardTop, CardFastest, CardHeat30, CardCost30}

// Card draws a GitHub profile card, 495×195, of the chosen items.
func Card(c engine.CardData, items []string, o Options) []byte {
	const W, H = 495, 195
	w := wordsFor(o)
	s := newSVG(W, H, "code-speed", o)
	s.rect(0.5, 0.5, W-1, H-1, 6, "card", "")
	s.raw(`<rect x="0.5" y="0.5" width="%d" height="%d" rx="6" fill="none" class="ln"/>`, W-1, H-1)
	s.text(25, 36, 16, "ac b", "start", "code-speed")
	var stats [][2]string
	heat := false
	for _, it := range items {
		switch it {
		case CardTokens30:
			stats = append(stats, [2]string{o.count(c.Tokens30), w.last30})
		case CardTokensAll:
			stats = append(stats, [2]string{o.count(c.TokensAll), w.all})
		case CardStreak:
			stats = append(stats, [2]string{fmt.Sprintf(w.streak, c.Current), w.current})
		case CardTop:
			v := w.none
			if c.Top != nil {
				v = cut(c.Top.Label, 14)
			}
			stats = append(stats, [2]string{v, w.top})
		case CardFastest:
			v := w.none
			if c.Fastest != nil {
				v = speed(c.Fastest.P50) + " tok/s"
			}
			label := w.fastModel
			if c.Fastest != nil {
				label += " · " + cut(c.Fastest.Model, 16)
			}
			stats = append(stats, [2]string{v, label})
		case CardHeat30:
			heat = true
		case CardCost30:
			if o.Money != nil {
				stats = append(stats, [2]string{o.Money(c.Cost30), w.cost30})
			}
		}
	}
	// two columns of stats
	for i, st := range stats {
		x := 25 + float64(i%2)*235
		y := 82 + float64(i/2)*52
		s.text(x, y, 22, "fg b n", "start", st[0])
		s.text(x, y+20, 12, "mu", "start", st[1])
	}
	if heat {
		y := 82 + float64((len(stats)+1)/2)*52 - 6
		if len(stats) == 0 {
			y = 70
		}
		vals := make([]int64, len(c.Last30))
		for i, d := range c.Last30 {
			vals[i] = d.Tokens
		}
		level := levels(vals)
		for i, v := range vals {
			s.raw(`<rect x="%.1f" y="%.1f" width="12" height="12" rx="2.5" class="l%d"/>`, 25+float64(i)*14.6, y, level(v))
		}
	}
	s.text(W-25, 35, 11, "mu", "end", fmt.Sprintf(w.made, c.Date))
	return s.bytes()
}

// Activity draws the activity calendar: tokens or requests a day, with
// the streaks over it and a legend under it.
func Activity(a engine.Activity, metric string, o Options) []byte {
	w := wordsFor(o)
	zh := o.zh()
	const cell, gap, left, top = 12.0, 3.0, 40.0, 58.0
	cols := (len(a.Days) + 13) / 7
	W := int(left + float64(cols)*(cell+gap) + 20)
	H := int(top + 7*(cell+gap) + 40)
	s := newSVG(W, H, "code-speed activity", o)
	s.rect(0, 0, float64(W), float64(H), 8, "card", "")
	head := fmt.Sprintf("%s %s · %s %s · %s %d", w.current, fmt.Sprintf(w.streak, a.Current), w.longest,
		fmt.Sprintf(w.streak, a.Longest), w.activeDays, a.ActiveDays)
	s.text(20, 26, 13, "fg b", "start", head)
	s.months(a.Days, left, top-8, cell+gap, zh)
	names := []string{"Mon", "Wed", "Fri"}
	if zh {
		names = []string{"一", "三", "五"}
	}
	for i, n := range names {
		s.text(left-8, top+float64(1+2*i)*(cell+gap)+cell-2, 10, "mu", "end", n)
	}
	value := func(d engine.ActDay) int64 { return d.Tokens }
	if metric == "requests" {
		value = func(d engine.ActDay) int64 { return d.Requests }
	}
	s.grid(a.Days, value, left, top, cell, gap)
	// the legend
	ly := top + 7*(cell+gap) + 14
	lx := float64(W) - 20 - 5*(cell+gap) - 30
	s.text(lx-6, ly+cell-2, 10, "mu", "end", w.less)
	for i := range 5 {
		s.raw(`<rect x="%.1f" y="%.1f" width="%.0f" height="%.0f" rx="2.4" class="l%d"/>`, lx+float64(i)*(cell+gap), ly, cell, cell, i)
	}
	s.text(lx+5*(cell+gap)+2, ly+cell-2, 10, "mu", "start", w.more)
	return s.bytes()
}

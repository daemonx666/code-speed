// Package alerts decides which desktop notifications to send: a quota
// window crossing a threshold or running out before it resets, spend
// reaching a budget, a new speed record. Each fires once per window, day
// or month; what fired is kept on disk so a restart doesn't repeat it.
package alerts

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/daemonx666/code-speed/internal/engine"
	"github.com/daemonx666/code-speed/internal/settings"
	"github.com/daemonx666/code-speed/internal/usage"
)

// Alert is one notification.
type Alert struct {
	Key    string       `json:"key"`
	AtMs   int64        `json:"atMs"`
	Kind   string       `json:"kind"` // quota, pace, expiring, budget, cost-jump, peak, slow, tray
	Source usage.Source `json:"source,omitempty"`
	Title  string       `json:"title"`
	Body   string       `json:"body"`
}

// Checker remembers what fired.
type Checker struct {
	mu     sync.Mutex
	path   string
	fired  map[string]int64
	recent []Alert

	lastSlow map[string]int64 // per model and mode, the last slow alert

	peakDay   string
	peak      float64
	lastPeak  int64
	peakReady bool
}

const keepFor = 40 * 24 * time.Hour

// slowEvery is how long a model's slow alert stays quiet once sent.
const slowEvery = 3 * 60 * 60_000

type state struct {
	Fired  map[string]int64 `json:"fired"`
	Recent []Alert          `json:"recent"`
}

// New reads the state kept at path ("" keeps none).
func New(path string) *Checker {
	c := &Checker{path: path, fired: map[string]int64{}, lastSlow: map[string]int64{}}
	if path == "" {
		return c
	}
	if b, err := os.ReadFile(path); err == nil {
		var st state
		if json.Unmarshal(b, &st) == nil {
			if st.Fired != nil {
				c.fired = st.Fired
			}
			c.recent = st.Recent
		}
	}
	return c
}

func (c *Checker) save(nowMs int64) {
	for k, at := range c.fired {
		if nowMs-at > keepFor.Milliseconds() {
			delete(c.fired, k)
		}
	}
	if c.path == "" {
		return
	}
	b, err := json.Marshal(state{Fired: c.fired, Recent: c.recent})
	if err != nil {
		return
	}
	os.MkdirAll(filepath.Dir(c.path), 0o700)
	tmp := c.path + ".tmp"
	if os.WriteFile(tmp, b, 0o600) == nil {
		os.Rename(tmp, c.path)
	}
}

// Recent lists the latest alerts, newest first.
func (c *Checker) Recent() []Alert {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]Alert, len(c.recent))
	copy(out, c.recent)
	return out
}

// Check returns the alerts the snapshot calls for that haven't fired yet.
// lang is "zh-CN" or "en".
func (c *Checker) Check(s engine.Snapshot, st settings.Settings, lang string) []Alert {
	c.mu.Lock()
	defer c.mu.Unlock()
	w := words(lang)
	now := s.NowMs
	var out []Alert
	fire := func(a Alert) {
		if _, done := c.fired[a.Key]; done {
			return
		}
		c.fired[a.Key] = now
		a.AtMs = now
		out = append(out, a)
	}
	// mark keeps a key as fired without notifying (a lower threshold
	// passed together with a higher one)
	mark := func(key string) {
		if _, done := c.fired[key]; !done {
			c.fired[key] = now
		}
	}

	for _, q := range s.Quotas {
		for _, win := range q.Windows {
			scope := fmt.Sprintf("%s:%s:%d", q.Source, win.Kind, win.ResetsAtMs)
			if win.ResetsAtMs == 0 {
				scope = fmt.Sprintf("%s:%s:%s", q.Source, win.Kind, s.Today.Date)
			}
			name := q.Source.Label() + " " + w.window(win)
			thresholds := append([]float64(nil), st.Alerts.Quota...)
			sort.Sort(sort.Reverse(sort.Float64Slice(thresholds)))
			for i, t := range thresholds {
				if win.UsedPercent >= t {
					fire(Alert{Key: fmt.Sprintf("quota:%s:%g", scope, t), Kind: "quota", Source: q.Source,
						Title: fmt.Sprintf(w.quotaTitle, name, win.UsedPercent), Body: resetText(w, now, win.ResetsAtMs)})
					for _, lower := range thresholds[i+1:] {
						mark(fmt.Sprintf("quota:%s:%g", scope, lower))
					}
					break
				}
			}
			if p := win.Pace; st.Alerts.Pace && p != nil && !p.LastsToReset && p.RunsOutInMs > 0 && win.UsedPercent < 100 {
				fire(Alert{Key: "pace:" + scope, Kind: "pace", Source: q.Source,
					Title: fmt.Sprintf(w.paceTitle, name),
					Body:  fmt.Sprintf(w.paceBody, win.UsedPercent, w.duration(p.RunsOutInMs), w.duration(win.ResetsAtMs-now))})
			}
			if expiring(st.Alerts, q, win, now) {
				fire(Alert{Key: "expiring:" + scope, Kind: "expiring", Source: q.Source,
					Title: fmt.Sprintf(w.expiringTitle, name, 100-win.UsedPercent),
					Body:  fmt.Sprintf(w.expiringBody, w.duration(win.ResetsAtMs-now))})
			}
		}
	}

	if st.Alerts.Budget {
		check := func(kind, scope string, spent int64, budget float64) {
			if budget <= 0 {
				return
			}
			b := int64(budget * 1e6)
			for _, t := range []int64{100, 80} {
				if spent*100 >= b*t {
					title := w.budgetDay
					if kind == "month" {
						title = w.budgetMonth
					}
					body := fmt.Sprintf(w.budgetBody, money(spent, st.Currency), money(b, st.Currency))
					if st.Privacy {
						body = "" // a notification can show on a shared screen
					}
					fire(Alert{Key: fmt.Sprintf("budget:%s:%s:%d", kind, scope, t), Kind: "budget",
						Title: fmt.Sprintf(title, t), Body: body})
					if t == 100 {
						mark(fmt.Sprintf("budget:%s:%s:80", kind, scope))
					}
					break
				}
			}
		}
		check("day", s.Today.Date, s.Today.CostMicro, st.Budget.Daily)
		if len(s.Today.Date) >= 7 {
			check("month", s.Today.Date[:7], s.MonthCostMicro, st.Budget.Monthly)
		}
	}

	if st.Alerts.CostJump && s.YesterdayCostMicro > 0 {
		delta := s.Today.CostMicro - s.YesterdayCostMicro
		percent := float64(delta) * 100 / float64(s.YesterdayCostMicro)
		if delta > 0 && float64(delta) >= st.Alerts.CostJumpUSD*1e6 && percent >= st.Alerts.CostJumpPercent {
			body := fmt.Sprintf(w.costJumpBody, money(s.Today.CostMicro, st.Currency), money(delta, st.Currency))
			if st.Privacy {
				body = ""
			}
			fire(Alert{Key: "cost-jump:" + s.Today.Date, Kind: "cost-jump",
				Title: fmt.Sprintf(w.costJumpTitle, percent), Body: body})
		}
	}

	// a model slow over its last hour: at most every slowEvery per model
	if st.Alerts.Slow {
		if c.lastSlow == nil {
			c.lastSlow = map[string]int64{}
		}
		for _, m := range s.Slow {
			id := fmt.Sprintf("%s:%s:%v", m.Source, m.Model, m.Fast)
			if now-c.lastSlow[id] < slowEvery {
				continue
			}
			c.lastSlow[id] = now
			name := m.Source.Label() + " · " + m.Model
			if m.Fast {
				name += " (fast)"
			}
			title := fmt.Sprintf(w.slowFirstTitle, name)
			body := fmt.Sprintf(w.slowFirstBody, m.First/1000, m.Base.First50/1000)
			if m.SlowerP > 0 {
				title = fmt.Sprintf(w.slowTitle, name, m.SlowerP*100)
				body = fmt.Sprintf(w.slowBody, m.Speed, m.Base.P50, m.N)
			}
			fire(Alert{Key: fmt.Sprintf("slow:%s:%d", id, now/60_000), Kind: "slow", Source: m.Source, Title: title, Body: body})
		}
	}

	// a speed record: 10 % over the day's best so far, at least 20 tok/s,
	// at most every 30 minutes, never the day's first reading
	if s.Today.Date != c.peakDay {
		c.peakDay, c.peak, c.peakReady = s.Today.Date, 0, false
	}
	if s.Live > c.peak {
		if st.Alerts.Peak && c.peakReady && s.Live >= 20 && s.Live >= c.peak*1.1 && now-c.lastPeak >= 30*60_000 {
			c.lastPeak = now
			key := fmt.Sprintf("peak:%s:%d", s.Today.Date, now/60_000)
			title := fmt.Sprintf(w.peakTitle, s.Live)
			if st.SpeedTitles && engine.Tier(s.Live) > engine.Tier(c.peak) { // a higher tier reached today
				title += " · " + engine.Title(s.Live, map[bool]string{true: "zh-CN", false: "en"}[w.zh])
			}
			fire(Alert{Key: key, Kind: "peak", Title: title, Body: fmt.Sprintf(w.peakBody, c.peak)})
		}
		c.peak = s.Live
	}
	if s.Live > 0 {
		c.peakReady = true
	}

	if len(out) > 0 {
		c.recent = append(append([]Alert(nil), out...), c.recent...)
		if len(c.recent) > 20 {
			c.recent = c.recent[:20]
		}
		c.save(now)
	}
	return out
}

// TrayHiddenKey is the menu bar icon's alert.
const TrayHiddenKey = "tray-hidden"

// TrayHidden says the menu bar has no room for the icon, once in keepFor.
func (c *Checker) TrayHidden(nowMs int64, lang string) []Alert {
	c.mu.Lock()
	defer c.mu.Unlock()
	if at, done := c.fired[TrayHiddenKey]; done && nowMs-at <= keepFor.Milliseconds() {
		return nil
	}
	w := words(lang)
	a := Alert{Key: TrayHiddenKey, AtMs: nowMs, Kind: "tray", Title: w.trayTitle, Body: w.trayBody}
	c.fired[a.Key] = nowMs
	c.recent = append([]Alert{a}, c.recent[:min(len(c.recent), 19)]...)
	c.save(nowMs)
	return []Alert{a}
}

// expiringWithin is how close to its reset a long window's unused share
// is worth a reminder.
const expiringWithin = 24 * 60 * 60_000

// expiring: a window of a day or more, with fresh data, resets within 24
// hours and has at least the set share left.
func expiring(a settings.Alerts, q usage.Quota, win usage.QuotaWindow, now int64) bool {
	left := win.ResetsAtMs - now
	return a.Expiring && win.WindowMinutes >= 24*60 && left > 0 && left <= expiringWithin &&
		100-win.UsedPercent >= a.ExpiringPercent && !engine.QuotaStale(q.ObservedMs, win.ResetsAtMs, now)
}

func resetText(w lang, now, resetsAt int64) string {
	if resetsAt <= 0 {
		return ""
	}
	return fmt.Sprintf(w.resets, w.duration(resetsAt-now))
}

// money formats micro-USD in the user's currency.
func money(micro int64, c settings.Currency) string { return c.Format(micro) }

type lang struct {
	quotaTitle, paceTitle, paceBody, resets string
	expiringTitle, expiringBody             string
	budgetDay, budgetMonth, budgetBody      string
	peakTitle, peakBody                     string
	slowTitle, slowBody                     string
	slowFirstTitle, slowFirstBody           string
	costJumpTitle, costJumpBody             string
	trayTitle, trayBody                     string
	fiveHour, sevenDay, month               string
	minutes, hours, days                    string
	zh                                      bool
}

func words(l string) lang {
	if strings.HasPrefix(l, "zh") {
		return lang{
			quotaTitle: "%s 额度已用 %.0f%%", paceTitle: "%s 额度按当前速度会提前用完",
			paceBody: "已用 %.0f%%，预计 %s后用完，%s后才重置", resets: "%s后重置",
			expiringTitle: "%s 额度还剩 %.0f%% 没用", expiringBody: "%s后重置，未用的部分不会保留",
			budgetDay: "今日费用已达预算的 %d%%", budgetMonth: "本月费用已达预算的 %d%%", budgetBody: "已花 %s（预算 %s，按 API 价格）",
			costJumpTitle: "今日估算费用较昨日同期上升 %.0f%%", costJumpBody: "今日 %s，增加 %s",
			peakTitle: "新的速度纪录：%.0f tok/s", peakBody: "今日之前最高 %.0f tok/s",
			slowTitle: "%s 最近 1 小时比平时慢 %.0f%%", slowBody: "中位 %.0f tok/s，平时 %.0f tok/s（%d 次回复）",
			slowFirstTitle: "%s 最近 1 小时首 token 明显变慢", slowFirstBody: "中位 %.1f 秒，平时 %.1f 秒",
			trayTitle: "Code Speed 的菜单栏图标被挡住了", trayBody: "菜单栏放不下了。点这里可以把图标移到看得见的位置；再次打开 App 也能显示面板。",
			fiveHour: "5 小时", sevenDay: "每周", month: "每月", minutes: "%d 分钟", hours: "%d 小时 %d 分", days: "%d 天 %d 小时", zh: true,
		}
	}
	return lang{
		quotaTitle: "%s quota at %.0f%%", paceTitle: "%s quota will run out before it resets",
		paceBody: "%.0f%% used; at this pace it runs out in %s, and resets in %s", resets: "Resets in %s",
		expiringTitle: "%s quota: %.0f%% still unused", expiringBody: "Resets in %s; what's left doesn't carry over",
		budgetDay: "Today's spend reached %d%% of the budget", budgetMonth: "This month's spend reached %d%% of the budget", budgetBody: "%s spent of %s (API price)",
		costJumpTitle: "Estimated cost up %.0f%% vs yesterday at this hour", costJumpBody: "Today %s, up %s",
		peakTitle: "New speed record: %.0f tok/s", peakBody: "Today's best before was %.0f tok/s",
		slowTitle: "%s: %.0f%% slower than usual this past hour", slowBody: "Median %.0f tok/s, usually %.0f tok/s (%d replies)",
		slowFirstTitle: "%s: first content much slower this past hour", slowFirstBody: "Median %.1fs, usually %.1fs",
		trayTitle: "Code Speed's menu bar icon is hidden", trayBody: "The menu bar is full. Click here to move the icon into sight; opening the app again shows the panel too.",
		fiveHour: "5-hour", sevenDay: "weekly", month: "monthly", minutes: "%d min", hours: "%dh %dm", days: "%dd %dh",
	}
}

func (w lang) window(q usage.QuotaWindow) string {
	switch q.Kind {
	case "fiveHour":
		return w.fiveHour
	case "sevenDay":
		return w.sevenDay
	case "month", "monthly":
		return w.month
	}
	return ""
}

func (w lang) duration(ms int64) string {
	m := max(ms/60_000, 0)
	switch {
	case m < 60:
		return fmt.Sprintf(w.minutes, m)
	case m < 24*60:
		return fmt.Sprintf(w.hours, m/60, m%60)
	}
	return fmt.Sprintf(w.days, m/(24*60), (m%(24*60))/60)
}

package gui

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/daemonx666/code-speed/internal/cli"
	"github.com/daemonx666/code-speed/internal/engine"
	"github.com/daemonx666/code-speed/internal/settings"
	"github.com/daemonx666/code-speed/internal/usage"
)

type trayQuota struct {
	Source        usage.Source `json:"source"`
	Kind          string       `json:"kind"`
	WindowMinutes int64        `json:"windowMinutes"`
	Remaining     string       `json:"remaining"`
	ObservedMs    int64        `json:"observedMs"`
	ResetsAtMs    int64        `json:"resetsAtMs"`
	Stale         bool         `json:"stale"`
	remaining     float64
}

type trayStatus struct {
	Labels map[string]string `json:"labels"`
	// Items are the custom menu bar's readings, by item id (itemID), for
	// the settings' preview; an empty reading is left out of the bar
	Items         map[string]string       `json:"items"`
	QuotaBySource map[usage.Source]string `json:"quotaBySource"`
	QuotaFallback string                  `json:"quotaFallback"`
	Tightest      *trayQuota              `json:"tightest,omitempty"`
	// Room: the icon is shown without its text ("short") or not at all
	// ("hidden"), for want of room in the menu bar (trayRoom)
	Room string `json:"room,omitempty"`
	// Moved: hidden, it was moved into sight by itself since the app started
	Moved bool `json:"moved,omitempty"`
}

func tighterQuota(a, b *trayQuota) bool {
	if b == nil || a.Stale != b.Stale {
		return b == nil || !a.Stale
	}
	if a.Stale && a.ObservedMs != b.ObservedMs {
		return a.ObservedMs > b.ObservedMs
	}
	aReset, bReset := a.ResetsAtMs, b.ResetsAtMs
	if aReset == 0 {
		aReset = math.MaxInt64
	}
	if bReset == 0 {
		bReset = math.MaxInt64
	}
	return cmp.Or(cmp.Compare(a.remaining, b.remaining), cmp.Compare(aReset, bReset),
		cmp.Compare(a.Source, b.Source), cmp.Compare(a.Kind, b.Kind)) < 0
}

func trayQuotas(s engine.Snapshot, st settings.Settings) (map[usage.Source]*trayQuota, *trayQuota) {
	bySource := map[usage.Source]*trayQuota{}
	var tightest *trayQuota
	for _, quota := range s.Quotas {
		if !st.Enabled(quota.Source) {
			continue
		}
		for _, w := range quota.Windows {
			if math.IsNaN(w.UsedPercent) || math.IsInf(w.UsedPercent, 0) || w.UsedPercent < 0 {
				continue
			}
			remaining := 100 - min(100, w.UsedPercent)
			value := fmt.Sprintf("%.0f%%", math.Floor(remaining))
			if remaining > 0 && remaining < 1 {
				value = "<1%"
			}
			q := &trayQuota{Source: quota.Source, Kind: w.Kind, WindowMinutes: w.WindowMinutes,
				Remaining: value, ObservedMs: quota.ObservedMs, ResetsAtMs: w.ResetsAtMs, remaining: remaining,
				Stale: engine.QuotaStale(quota.ObservedMs, w.ResetsAtMs, s.NowMs)}
			if tighterQuota(q, bySource[q.Source]) {
				bySource[q.Source] = q
			}
			if !slices.Contains(st.Hidden, q.Source) && tighterQuota(q, tightest) {
				tightest = q
			}
		}
	}
	return bySource, tightest
}

func trayWindow(q *trayQuota, zh bool) string {
	switch q.Kind {
	case "credits":
		if zh {
			return "积分"
		}
		return "credits"
	case "fiveHour":
		return "5h"
	case "sevenDay":
		return "7d"
	case "month", "monthly":
		return "1mo"
	}
	if m := q.WindowMinutes; m > 0 {
		if m%1440 == 0 {
			return fmt.Sprintf("%dd", m/1440)
		}
		if m%60 == 0 {
			return fmt.Sprintf("%dh", m/60)
		}
		return fmt.Sprintf("%dm", m)
	}
	return ""
}

func quotaReadout(q *trayQuota, now int64, fallback string, zh bool) string {
	if q == nil {
		return fallback
	}
	name := []rune(q.Source.Label())
	if len(name) > 12 {
		name = append(name[:11], '…')
	}
	label := strings.TrimSpace(string(name) + " " + trayWindow(q, zh))
	if q.Stale {
		if zh {
			return label + " 待刷新"
		}
		return label + " · stale"
	}
	reading := label + " " + q.Remaining + " left"
	if zh {
		reading = label + " 剩 " + q.Remaining
	}
	if q.ResetsAtMs > now {
		duration := cli.Until(now, q.ResetsAtMs)
		if zh {
			reading += " · " + duration + " 后重置"
		} else {
			reading += " · resets in " + duration
		}
	}
	return reading
}

func trayStatusOf(s engine.Snapshot, st settings.Settings, lang string) trayStatus {
	zh := lang == settings.LangZH
	cost := st.Currency.Format(s.Today.CostMicro)
	if st.Privacy {
		cost = st.Currency.Masked()
	}
	today := "Today " + cost
	if zh {
		today = "今日 " + cost
	}
	bySource, tightest := trayQuotas(s, st)
	out := trayStatus{Labels: map[string]string{}, QuotaBySource: map[usage.Source]string{}, QuotaFallback: today, Tightest: tightest}
	for _, mode := range []string{settings.MenuSpeed, settings.MenuSpeedCost, settings.MenuCost, settings.MenuIcon} {
		out.Labels[mode] = TrayText(mode, s, cli.Speed, func(int64) string { return cost })
	}
	out.Labels[settings.MenuSmart] = today
	out.Labels[settings.MenuQuota] = quotaReadout(tightest, s.NowMs, today, zh)
	out.Labels[settings.MenuCompact] = cost
	for src, q := range bySource {
		out.QuotaBySource[src] = quotaReadout(q, s.NowMs, today, zh)
	}
	out.Items = itemReadings(s, st, cost, tightest, zh)
	out.Labels[settings.MenuCustom] = joinItems(st.MenuItems, out.Items, cost)
	if s.Live >= 0.5 {
		live := cli.Speed(s.Live)
		out.Labels[settings.MenuSmart] = live + " · " + cost
		out.Labels[settings.MenuCompact] = live
	} else if tightest != nil && !tightest.Stale {
		out.Labels[settings.MenuCompact] = tightest.Remaining + " left"
		if zh {
			out.Labels[settings.MenuCompact] = "剩 " + tightest.Remaining
		}
	}
	return out
}

func (s trayStatus) text(st settings.Settings) string {
	if st.Privacy {
		return "" // the icon alone
	}
	if st.MenuBar == settings.MenuQuota && st.MenuQuotaSource != "" {
		return cmp.Or(s.QuotaBySource[st.MenuQuotaSource], s.QuotaFallback)
	}
	return s.Labels[st.MenuBar]
}

// maxTrayRunes is the longest a custom menu bar gets.
const maxTrayRunes = 40

// itemID names a custom reading: its kind, or "quota:codex:fiveHour".
func itemID(it settings.MenuItem) string {
	if it.Kind == settings.ItemQuota {
		return it.Kind + ":" + string(it.Source) + ":" + it.Window
	}
	return it.Kind
}

// itemReadings reads every custom item there is now: the fixed kinds and
// each agent's every quota window.
func itemReadings(s engine.Snapshot, st settings.Settings, cost string, tightest *trayQuota, zh bool) map[string]string {
	out := map[string]string{settings.ItemCost: cost}
	if s.Live >= 0.5 {
		out[settings.ItemLive] = cli.Speed(s.Live)
	}
	if t := s.Today.Total(); t > 0 {
		out[settings.ItemTokens] = cli.Tokens(t) + " tok"
		if zh {
			out[settings.ItemTokens] = "今日 " + cli.Tokens(t)
		}
	}
	if s.Today.AvgSpeed > 0 {
		out[settings.ItemAvg] = "avg " + cli.Speed(s.Today.AvgSpeed)
		if zh {
			out[settings.ItemAvg] = "均速 " + cli.Speed(s.Today.AvgSpeed)
		}
	}
	out[settings.ItemTightest] = shortQuota(tightest, zh)
	for _, quota := range s.Quotas {
		for _, w := range quota.Windows {
			q := windowQuota(quota, w, s.NowMs)
			if q == nil {
				continue
			}
			out[itemID(settings.MenuItem{Kind: settings.ItemQuota, Source: quota.Source, Window: w.Kind})] = shortQuota(q, zh)
		}
	}
	out[settings.ItemCache] = cacheReading(s, zh)
	if u := s.Usual; u != nil {
		out[settings.ItemUsual] = usualReading(u.P50, u.Base, zh)
	}
	return out
}

func windowQuota(quota usage.Quota, w usage.QuotaWindow, now int64) *trayQuota {
	if math.IsNaN(w.UsedPercent) || math.IsInf(w.UsedPercent, 0) || w.UsedPercent < 0 {
		return nil
	}
	remaining := 100 - min(100, w.UsedPercent)
	value := fmt.Sprintf("%.0f%%", math.Floor(remaining))
	if remaining > 0 && remaining < 1 {
		value = "<1%"
	}
	return &trayQuota{Source: quota.Source, Kind: w.Kind, WindowMinutes: w.WindowMinutes, Remaining: value,
		ObservedMs: quota.ObservedMs, ResetsAtMs: w.ResetsAtMs, remaining: remaining,
		Stale: engine.QuotaStale(quota.ObservedMs, w.ResetsAtMs, now)}
}

// shortQuota is a quota without its reset: "Codex 5h 剩 77%".
func shortQuota(q *trayQuota, zh bool) string {
	if q == nil {
		return ""
	}
	label := strings.TrimSpace(q.Source.Label() + " " + trayWindow(q, zh))
	switch {
	case q.Stale && zh:
		return label + " 待刷新"
	case q.Stale:
		return label + " stale"
	case zh:
		return label + " 剩 " + q.Remaining
	}
	return label + " " + q.Remaining + " left"
}

// cacheReading is the soonest prompt cache to lapse among the sessions
// not writing: "cache 3:12", "缓存 12 分".
func cacheReading(s engine.Snapshot, zh bool) string {
	var soonest int64
	for _, a := range s.Agents {
		if a.CacheExpiresMs > s.NowMs && a.Phase != usage.Generating && (soonest == 0 || a.CacheExpiresMs < soonest) {
			soonest = a.CacheExpiresMs
		}
	}
	if soonest == 0 {
		return ""
	}
	left := (soonest - s.NowMs) / 1000
	var t string
	switch {
	case left > 300 && zh:
		t = fmt.Sprintf("%d 分", (left+59)/60)
	case left > 300:
		t = fmt.Sprintf("%dm", (left+59)/60)
	default:
		t = fmt.Sprintf("%d:%02d", left/60, left%60)
	}
	if zh {
		return "缓存 " + t
	}
	return "cache " + t
}

// usualReading says how today's speed compares: "比平时快 12%".
func usualReading(now, base float64, zh bool) string {
	v := cli.Versus(now, base, false)
	if !zh || v == "" {
		return v
	}
	d := now/base - 1
	switch {
	case d > 0.05:
		return fmt.Sprintf("比平时快 %.0f%%", d*100)
	case d < -0.05:
		return fmt.Sprintf("比平时慢 %.0f%%", -d*100)
	}
	return "与平时持平"
}

// joinItems joins the chosen readings with " · ", leaving out the empty
// ones, and cuts the last one short past maxTrayRunes. With none to show
// it is today's cost.
func joinItems(items []settings.MenuItem, readings map[string]string, cost string) string {
	var parts []string
	for _, it := range items {
		if r := readings[itemID(it)]; r != "" {
			parts = append(parts, r)
		}
	}
	if len(parts) == 0 {
		return cost
	}
	out := []rune(strings.Join(parts, " · "))
	if len(out) > maxTrayRunes {
		out = append(out[:maxTrayRunes-1], '…')
	}
	return string(out)
}

package gui

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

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
	Labels        map[string]string       `json:"labels"`
	QuotaBySource map[usage.Source]string `json:"quotaBySource"`
	QuotaFallback string                  `json:"quotaFallback"`
	Tightest      *trayQuota              `json:"tightest,omitempty"`
}

// trayQuotaMaxAge covers otherwise unexpired windows whose reading hasn't
// been refreshed for an extended period of inactivity.
const trayQuotaMaxAge = 6 * time.Hour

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
				Stale: quota.ObservedMs <= 0 || s.NowMs-quota.ObservedMs > trayQuotaMaxAge.Milliseconds() ||
					(w.ResetsAtMs != 0 && w.ResetsAtMs <= s.NowMs)}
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
	today := "Today " + cost
	if zh {
		today = "今日 " + cost
	}
	bySource, tightest := trayQuotas(s, st)
	out := trayStatus{Labels: map[string]string{}, QuotaBySource: map[usage.Source]string{}, QuotaFallback: today, Tightest: tightest}
	for _, mode := range []string{settings.MenuSpeed, settings.MenuSpeedCost, settings.MenuCost, settings.MenuIcon} {
		out.Labels[mode] = TrayText(mode, s, cli.Speed, st.Currency.Format)
	}
	out.Labels[settings.MenuSmart] = today
	out.Labels[settings.MenuQuota] = quotaReadout(tightest, s.NowMs, today, zh)
	out.Labels[settings.MenuCompact] = cost
	for src, q := range bySource {
		out.QuotaBySource[src] = quotaReadout(q, s.NowMs, today, zh)
	}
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
	if st.MenuBar == settings.MenuQuota && st.MenuQuotaSource != "" {
		return cmp.Or(s.QuotaBySource[st.MenuQuotaSource], s.QuotaFallback)
	}
	return s.Labels[st.MenuBar]
}

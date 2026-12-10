package gui

import (
	"strings"
	"testing"
	"time"

	"github.com/daemonx666/code-speed/internal/engine"
	"github.com/daemonx666/code-speed/internal/settings"
	"github.com/daemonx666/code-speed/internal/usage"
)

func TestMenuBarPresetsUseTheSameLiveAndPreviewText(t *testing.T) {
	st := settings.Default()
	var s engine.Snapshot
	s.Today.CostMicro = 4_200_000
	s.Live = 86
	bar := trayStatusOf(s, st, settings.LangZH)
	if got := bar.Labels[settings.MenuSmart]; got != "86.0 tok/s · $4.20" {
		t.Fatalf("active smart display = %q", got)
	}
	if got := bar.Labels[settings.MenuCompact]; got != "86.0 tok/s" {
		t.Fatalf("active compact display = %q", got)
	}
	s.Live = 0
	bar = trayStatusOf(s, st, settings.LangZH)
	if got := bar.Labels[settings.MenuSmart]; got != "今日 $4.20" {
		t.Fatalf("idle smart display = %q", got)
	}
	if bar.Tightest != nil || bar.Labels[settings.MenuQuota] != "今日 $4.20" || bar.Labels[settings.MenuCompact] != "$4.20" {
		t.Fatalf("no quota data: %+v", bar)
	}
	for _, mode := range []string{settings.MenuSmart, settings.MenuCompact, settings.MenuQuota} {
		st.MenuBar = mode
		if got := st.Normalize().MenuBar; got != mode {
			t.Fatalf("normalizing %q produced %q", mode, got)
		}
		if got := bar.text(st); got != bar.Labels[mode] {
			t.Fatalf("native %q and preview %q disagree", got, bar.Labels[mode])
		}
	}
}

func TestTightestQuotaPrefersFreshWindowsAndHonorsPinnedSource(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	s := engine.Snapshot{NowMs: now.UnixMilli(), Quotas: []usage.Quota{
		{Source: usage.Codex, ObservedMs: now.Add(-5 * time.Minute).UnixMilli(), Windows: []usage.QuotaWindow{
			{Kind: "fiveHour", UsedPercent: 98, ResetsAtMs: now.Add(-time.Minute).UnixMilli()},
			{Kind: "sevenDay", UsedPercent: 70, ResetsAtMs: now.Add(5 * time.Hour).UnixMilli()},
		}},
		{Source: usage.ClaudeCode, ObservedMs: now.Add(-5 * time.Minute).UnixMilli(), Windows: []usage.QuotaWindow{
			{Kind: "fiveHour", UsedPercent: 77, ResetsAtMs: now.Add(2 * time.Hour).UnixMilli()},
		}},
	}}
	st := settings.Default()
	st.MenuBar = settings.MenuQuota
	bar := trayStatusOf(s, st, settings.LangEN)
	if bar.Tightest == nil || bar.Tightest.Source != usage.ClaudeCode || bar.Tightest.Remaining != "23%" ||
		!strings.Contains(bar.text(st), "23% left") || bar.Labels[settings.MenuCompact] != "23% left" {
		t.Fatalf("wrong tightest live quota: %+v", bar)
	}
	st.MenuQuotaSource = usage.Codex
	if got := bar.text(st); !strings.Contains(got, "7d 30% left") {
		t.Fatalf("fixed tool did not pick its fresh window: %q", got)
	}
	s.NowMs = now.Add(7 * time.Hour).UnixMilli()
	bar = trayStatusOf(s, st, settings.LangEN)
	if bar.Tightest == nil || !bar.Tightest.Stale || bar.Tightest.ObservedMs <= 0 ||
		!strings.Contains(bar.text(st), "stale") || strings.Contains(bar.Labels[settings.MenuCompact], "%") {
		t.Fatalf("stale quota handling: %+v", bar)
	}
	st.Hidden = []usage.Source{usage.Codex}
	if bar := trayStatusOf(s, st, settings.LangEN); bar.Tightest.Source != usage.ClaudeCode ||
		!strings.Contains(bar.text(st), usage.Codex.Label()) {
		t.Fatalf("visibility changed a pinned source: %+v", bar)
	}
}

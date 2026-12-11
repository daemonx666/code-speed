package settings

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/daemonx666/code-speed/internal/usage"
)

func TestNormalizeAndFormat(t *testing.T) {
	s := Settings{Language: "fr", MenuBar: "?", Theme: "x", Numbers: "roman",
		Alerts:   Alerts{Quota: []float64{80, 0, 150, 95}},
		Budget:   Budget{Daily: -1, Monthly: 50},
		Currency: Currency{Code: "XYZ", Rate: 3}}.Normalize()
	if s.Language != LangAuto || s.MenuBar != MenuSpeed || s.Theme != ThemeAuto || s.Numbers != NumbersMetric {
		t.Fatalf("choices %+v", s)
	}
	if len(s.Alerts.Quota) != 2 || s.Budget.Daily != 0 || s.Budget.Monthly != 50 || s.Currency.Code != "USD" {
		t.Fatalf("normalized %+v", s)
	}
	for _, c := range []struct {
		cur  Currency
		in   int64
		want string
	}{
		{Currency{"USD", 1}, 12_300_000, "$12.30"}, {Currency{"CNY", 7.2}, 10_000_000, "¥72.00"},
		{Currency{"JPY", 150}, 1_000_000, "¥150"}, {Currency{"USD", 1}, 5_000, "<$0.01"}, {Currency{"EUR", 0.9}, 0, "€0"},
		{Currency{"USD", 1}, 1_234_000_000, "$1234"},
	} {
		if got := c.cur.Format(c.in); got != c.want {
			t.Errorf("%v %d: %q, want %q", c.cur, c.in, got, c.want)
		}
	}
}

func TestNormalizePaths(t *testing.T) {
	home, _ := os.UserHomeDir()
	s := Default()
	root := string(filepath.Separator) // an absolute path's start here
	if runtime.GOOS == "windows" {
		root = `C:\`
	}
	srv := filepath.Join(root, "srv", "u")
	s.Homes = []string{"~/mnt/box", "relative/x", " " + srv + string(filepath.Separator) + " ", srv}
	s.Paths = map[usage.Source][]string{"claude-code": {"", "nope"}, "codex": {filepath.Join(root, "a", "b") + string(filepath.Separator) + ".." + string(filepath.Separator) + "c"}}
	s.Order = []usage.Source{"codex", "codex", "claude-code"}
	s = s.Normalize()
	if len(s.Homes) != 2 || s.Homes[0] != filepath.Join(home, "mnt/box") || s.Homes[1] != srv {
		t.Fatalf("homes %q", s.Homes)
	}
	if len(s.Paths) != 1 || s.Paths["codex"][0] != filepath.Join(root, "a", "c") {
		t.Fatalf("paths %q", s.Paths)
	}
	if len(s.Order) != 2 {
		t.Fatalf("order %q", s.Order)
	}
}

func TestProjectAliasesAreTrimmedAndBounded(t *testing.T) {
	s := Default()
	s.ProjectAliases = map[string]string{"code-speed-wt-3": "  code-speed  ", "same": "same", "empty": " ", "": "x",
		strings.Repeat("a", 200): "long"}
	n := s.Normalize()
	if len(n.ProjectAliases) != 1 || n.ProjectAliases["code-speed-wt-3"] != "code-speed" {
		t.Fatalf("aliases = %v", n.ProjectAliases)
	}
	if n.ProjectLabel("code-speed-wt-3") != "code-speed" || n.ProjectLabel("other") != "other" {
		t.Fatal("ProjectLabel")
	}
}

func TestCountFollowsTheNumbersSetting(t *testing.T) {
	s := Default()
	if s.Count(1_234_000) != "1.23M" || s.Count(950) != "950" {
		t.Errorf("metric %s %s", s.Count(1_234_000), s.Count(950))
	}
	s.Numbers = NumbersCJK
	if s.Count(1_234_000) != "123万" || s.Count(456_000_000) != "4.56亿" {
		t.Errorf("cjk %s %s", s.Count(1_234_000), s.Count(456_000_000))
	}
}

func TestPrivacyShortcutMayNotBeThePanels(t *testing.T) {
	s := Default()
	s.Shortcut, s.PrivacyShortcut = "CmdOrCtrl+Shift+K", "cmdorctrl+shift+k"
	if s.Check() != ErrShortcutTaken {
		t.Fatal("the same shortcut twice was allowed")
	}
	s.PrivacyShortcut = "CmdOrCtrl+Shift+H"
	if s.Check() != nil {
		t.Fatal("a different shortcut was refused")
	}
}

func TestCustomMenuItemsAreCleaned(t *testing.T) {
	s := Default()
	s.MenuBar = MenuCustom
	s.MenuItems = []MenuItem{{Kind: ItemLive}, {Kind: ItemLive}, {Kind: "nope"}, {Kind: ItemQuota},
		{Kind: ItemQuota, Source: "codex", Window: "fiveHour"}, {Kind: ItemCost}, {Kind: ItemAvg}}
	s = s.Normalize()
	if len(s.MenuItems) != 3 || s.MenuItems[1].Source != "codex" || s.MenuItems[2].Kind != ItemCost {
		t.Fatalf("items %+v", s.MenuItems)
	}
	s.MenuItems = nil
	if s.Normalize().MenuBar != MenuSpeed {
		t.Fatal("a custom bar with nothing in it stayed custom")
	}
}

package share

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/daemonx666/code-speed/internal/engine"
	"github.com/daemonx666/code-speed/internal/usage"
)

// wellFormed parses b as XML to its end.
func wellFormed(t *testing.T, name string, b []byte) {
	t.Helper()
	d := xml.NewDecoder(bytes.NewReader(b))
	for {
		_, err := d.Token()
		if err == io.EOF {
			return
		}
		if err != nil {
			t.Fatalf("%s is not well-formed: %v\n%s", name, err, b)
		}
	}
}

func days(from string, n int) []engine.ActDay {
	var out []engine.ActDay
	for i := range n {
		d := engine.ActDay{Date: fmt.Sprintf("2026-%02d-%02d", 1+i/28, 1+i%28)}
		if i%3 == 0 {
			d.Tokens, d.Requests = int64(i*1000), int64(i)
		}
		out = append(out, d)
	}
	return out
}

func year() engine.YearSummary {
	return engine.YearSummary{Year: 2026, Through: "2026-12-11", Partial: true, Tokens: 1_234_000_000, Requests: 52_000,
		CostMicro: 987_650_000, ActiveDays: 200, Longest: 41,
		Agents:  []engine.Ranked{{Source: usage.Codex, Label: "Codex", Color: "#10a37f", Tokens: 800_000_000}},
		Models:  []engine.Ranked{{Source: usage.Codex, Label: "gpt<6.2>&co", Tokens: 700_000_000}},
		Fastest: &engine.FastModel{Model: "claude-opus-5-5", P50: 142.3, N: 400},
		PeakDay: "2026-07-04", Peak: 812, BusyDay: "2026-03-02", BusyTotal: 41_000_000, Days: days("2026-01-01", 336)}
}

func count(n int64) string { return fmt.Sprintf("%.2fM", float64(n)/1e6) }

func TestYearCard(t *testing.T) {
	b := Year(year(), Options{Theme: "light", Lang: "zh-CN", Count: count})
	wellFormed(t, "year", b)
	s := string(b)
	for _, want := range []string{`width="1080" height="1350"`, "2026", "截至 12 月 11 日", "1234.00M", "最长连续", "41 天",
		"Codex", "gpt&lt;6.2&gt;&amp;co", "142 tok/s", "812 tok/s", "7 月 4 日"} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %q", want)
		}
	}
	// no amount unless asked for
	if strings.Contains(s, "987") || strings.Contains(s, "$") || strings.Contains(s, "API") {
		t.Error("the cost shows without being asked for")
	}
	withCost := string(Year(year(), Options{Lang: "en", Count: count, Money: func(m int64) string { return fmt.Sprintf("$%.2f", float64(m)/1e6) }}))
	if !strings.Contains(withCost, "$987.65 at API prices") {
		t.Error("the cost is missing when asked for")
	}
}

func TestProfileCard(t *testing.T) {
	c := engine.CardData{Date: "2026-12-11", Tokens30: 52_000_000, TokensAll: 1_234_000_000, Current: 12, Cost30: 50_000_000,
		Top: &engine.Ranked{Label: "Claude Code"}, Fastest: &engine.FastModel{Model: "gpt-6.2", P50: 96.4}, Last30: days("2026-11-12", 30)}
	b := Card(c, []string{CardTokensAll, CardStreak, CardFastest}, Options{Theme: "auto", Count: count})
	wellFormed(t, "card", b)
	s := string(b)
	for _, want := range []string{`width="495" height="195"`, "1234.00M", "12 days", "96.4 tok/s", "Made 2026-12-11", "prefers-color-scheme:dark"} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Contains(s, "52.00M") || strings.Contains(s, "Claude Code") {
		t.Error("an item not chosen shows")
	}
	// the cost needs both the item and an amount format
	if strings.Contains(string(Card(c, []string{CardCost30}, Options{})), "API") {
		t.Error("cost without a money format")
	}
	wellFormed(t, "heat", Card(c, []string{CardHeat30}, Options{Theme: "dark"}))
}

func TestActivityCalendar(t *testing.T) {
	a := engine.Activity{Days: days("2026-01-01", 371), ActiveDays: 124, Current: 3, Longest: 9}
	for _, theme := range []string{"light", "dark"} {
		b := Activity(a, "tokens", Options{Theme: theme})
		wellFormed(t, theme, b)
		if strings.Count(string(b), `class="l`) != 371+5 {
			t.Errorf("%s: %d squares", theme, strings.Count(string(b), `class="l`))
		}
	}
	if !strings.Contains(string(Activity(a, "requests", Options{Theme: "dark"})), "#232327") {
		t.Error("dark calendar is not dark")
	}
}

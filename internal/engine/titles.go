package engine

// A speed title names a tier of live output speed.
type speedTitle struct {
	From   float64 // tok/s, inclusive
	EN, ZH string
}

var speedTitles = []speedTitle{
	{0, "Idle", "起步"}, {10, "Walk", "散步"}, {25, "Jog", "慢跑"}, {50, "Stride", "疾走"}, {80, "Sprint", "冲刺"},
	{120, "Glide", "飞驰"}, {200, "Sonic", "音速"}, {400, "Light", "光速"}, {800, "Warp", "超光速"},
}

// Tier is the tier of a speed in tok/s, 0 (Idle) to 8 (Warp).
func Tier(tps float64) int {
	t := 0
	for i, s := range speedTitles {
		if tps >= s.From {
			t = i
		}
	}
	return t
}

// Title names a speed's tier in the language ("zh-CN" or English).
func Title(tps float64, lang string) string {
	s := speedTitles[Tier(tps)]
	if lang == "zh-CN" {
		return s.ZH
	}
	return s.EN
}

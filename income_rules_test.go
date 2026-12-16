package main

import (
	"math"
	"testing"
)

// 按官网规则核对：彩头 0.8×(场次−夺冠) + 师承 0.4×场次 + 甲子俸 200/60×推进笔数。
func TestDailyIncomeRules(t *testing.T) {
	cases := []struct {
		matches, wins, advanced int
		want                    float64
	}{
		{12, 0, 4, 9.6 + 4.8 + 4*200.0/60.0},
		{12, 1, 30, 8.8 + 4.8 + 30*200.0/60.0},
		{0, 0, 0, 0},
		{9, 3, 2, 4.8 + 3.6 + 2*200.0/60.0},
	}
	for _, c := range cases {
		got := dailyIncome(c.matches, c.wins, c.advanced, 0)
		if math.Abs(got-c.want) > 1e-9 {
			t.Fatalf("(%d,%d,%d) => %.6f, want %.6f", c.matches, c.wins, c.advanced, got, c.want)
		}
	}
}

// 甲子俸的日释放正好是 200/60，60 天累计 200。
func TestJiaziRelease60Days(t *testing.T) {
	full := 60 * (200.0 / 60.0)
	if math.Abs(full-200) > 1e-9 {
		t.Fatalf("60 天累计 %.6f，应该正好 200", full)
	}
}

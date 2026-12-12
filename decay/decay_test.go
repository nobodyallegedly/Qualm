package decay

import (
	"math"
	"testing"

	"github.com/nobodyallegedly/qualm/qlm"
)

func TestOneWeekIsExactlyPointOnePercent(t *testing.T) {
	v := qlm.Amount(1_000_000_000_000)
	got := Value(v, 0, BlocksPerWeek)
	// 0.999 · 10^12 = 999,000,000,000; truncation may cost at most one pang.
	if got != 999_000_000_000 && got != 998_999_999_999 {
		t.Fatalf("one week: got %d", got)
	}
}

func TestAnnualRateAndHalfLife(t *testing.T) {
	v := qlm.Amount(1_000_000_000_000_00)
	year := int64(525_600) // 365 days of minutes
	got := float64(Value(v, 0, year)) / float64(v)
	want := math.Pow(0.999, float64(year)/BlocksPerWeek)
	if math.Abs(got-want) > 1e-12 {
		t.Fatalf("one year: got %.15f want %.15f", got, want)
	}
	if loss := 1 - got; loss < 0.050 || loss > 0.052 {
		t.Fatalf("annual decay %.4f, expected about 5.1%%", loss)
	}
	// Half-life of about 13.3 years.
	h := int64(13.3 * 525_600)
	if r := float64(Value(v, 0, h)) / float64(v); math.Abs(r-0.5) > 0.002 {
		t.Fatalf("13.3 years: ratio %.4f", r)
	}
}

func TestMonotoneAndNoResetAcrossTime(t *testing.T) {
	v := qlm.Amount(123_456_789_012)
	prev := v
	for h := int64(1); h < 30_000; h += 7 {
		cur := Value(v, 0, h)
		if cur > prev {
			t.Fatalf("value rose at height %d", h)
		}
		prev = cur
	}
}

func TestMatchesFloatOverDecades(t *testing.T) {
	v := qlm.Amount(1) << 50
	for _, age := range []int64{1, 59, 10_079, 10_080, 10_081, 1_000_000, 26_280_000} {
		got := float64(Value(v, 0, age)) / float64(v)
		want := math.Pow(0.999, float64(age)/BlocksPerWeek)
		if math.Abs(got-want) > 1e-12 {
			t.Fatalf("age %d: got %.15f want %.15f", age, got, want)
		}
	}
}

func TestDustDecaysToZero(t *testing.T) {
	// One pang is worth zero after a single block: below one pang, it is gone.
	if Value(1, 0, 1) != 0 {
		t.Fatal("one pang should round to zero after one block")
	}
}

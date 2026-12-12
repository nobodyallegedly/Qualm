package decay

import (
	"encoding/json"
	"flag"
	"math"
	"math/big"
	"os"
	"testing"

	"github.com/nobodyallegedly/qualm/qlm"
)

var update = flag.Bool("update", false, "rewrite testdata/vectors.json from this implementation")

// vectors pins the consensus arithmetic. testdata/check_vectors.py checks the
// same file against 80-digit decimal arithmetic, independently of this code.
type vectors struct {
	Lambda []struct {
		PPM    uint32 `json:"ppm"`
		Lambda string `json:"lambda_q64"`
	} `json:"lambda"`
	Exp []struct {
		X string `json:"x_q64"`  // the argument times 2^64
		E string `json:"e_q128"` // e^-x times 2^128
	} `json:"exp_neg"`
	Value []struct {
		V0    qlm.Amount `json:"v0"`
		PPM   uint32     `json:"ppm"`
		Block uint64     `json:"blocks"`
		V     qlm.Amount `json:"value"`
	} `json:"value_after_blocks"`
}

var (
	vecPPM    = []uint32{1, 100, 500, 999, 1000, 1001, 1500, 2300, 10_000, 100_000, 500_000}
	vecExp    = []string{"0", "1", "4294967296", "9223372036854775808", "18446744073709551615", "18446744073709551616", "27670116110564327424", "184467440737095516160", "738871978449419517050", "1180591620717411303423", "1180591620717411303424"}
	vecValues = []struct {
		v0    qlm.Amount
		ppm   uint32
		block uint64
	}{
		{1, 2300, 1}, {100_000_000, 1000, 10_080}, {100_000_000, 2300, 10_080}, {100_000_000, 500, 10_080},
		{2_100_000_000_000_000, 2300, 525_960}, {2_100_000_000_000_000, 1000, 525_960 * 13},
		{123_456_789, 1500, 1}, {9_000_000_000_000_000_000, 2300, 1}, {9_000_000_000_000_000_000, 2300, 525_960 * 100},
	}
)

func valueAfter(v0 qlm.Amount, ppm uint32, n uint64) qlm.Amount {
	return Value(v0, Index{}, Index{}.AddN(Lambda(ppm), n))
}

func TestVectors(t *testing.T) {
	if *update {
		var v vectors
		for _, p := range vecPPM {
			v.Lambda = append(v.Lambda, struct {
				PPM    uint32 `json:"ppm"`
				Lambda string `json:"lambda_q64"`
			}{p, new(big.Int).SetUint64(Lambda(p)).String()})
		}
		for _, x := range vecExp {
			var d Index
			if err := d.UnmarshalText([]byte(x)); err != nil {
				t.Fatal(err)
			}
			v.Exp = append(v.Exp, struct {
				X string `json:"x_q64"`
				E string `json:"e_q128"`
			}{x, ExpNeg(d).String()})
		}
		for _, c := range vecValues {
			v.Value = append(v.Value, struct {
				V0    qlm.Amount `json:"v0"`
				PPM   uint32     `json:"ppm"`
				Block uint64     `json:"blocks"`
				V     qlm.Amount `json:"value"`
			}{c.v0, c.ppm, c.block, valueAfter(c.v0, c.ppm, c.block)})
		}
		data, _ := json.MarshalIndent(v, "", "  ")
		if err := os.WriteFile("testdata/vectors.json", append(data, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile("testdata/vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var v vectors
	if err := json.Unmarshal(data, &v); err != nil {
		t.Fatal(err)
	}
	if len(v.Lambda) == 0 || len(v.Exp) == 0 || len(v.Value) == 0 {
		t.Fatal("empty vectors")
	}
	for _, c := range v.Lambda {
		if got := new(big.Int).SetUint64(Lambda(c.PPM)).String(); got != c.Lambda {
			t.Errorf("Lambda(%d) = %s, want %s", c.PPM, got, c.Lambda)
		}
	}
	for _, c := range v.Exp {
		var d Index
		if err := d.UnmarshalText([]byte(c.X)); err != nil {
			t.Fatal(err)
		}
		if got := ExpNeg(d).String(); got != c.E {
			t.Errorf("ExpNeg(%s) = %s, want %s", c.X, got, c.E)
		}
	}
	for _, c := range v.Value {
		if got := valueAfter(c.V0, c.PPM, c.Block); got != c.V {
			t.Errorf("value(%d, %d ppm, %d blocks) = %d, want %d", c.V0, c.PPM, c.Block, got, c.V)
		}
	}
}

// The fixed-rate rule is the special case in which d never moves. These are
// the original fixed 0.1%-a-week tests, run on the index.

func TestFixedRateOneWeekIsPointOnePercent(t *testing.T) {
	got := valueAfter(1_000_000_000_000, 1000, BlocksPerWeek)
	if got != 999_000_000_000 && got != 998_999_999_999 {
		t.Fatalf("one week: got %d", got)
	}
}

func TestFixedRateMatchesFloatOverDecades(t *testing.T) {
	v := qlm.Amount(1) << 50
	for _, age := range []uint64{1, 59, 10_079, 10_080, 10_081, 1_000_000, 26_280_000} {
		got := float64(valueAfter(v, 1000, age)) / float64(v)
		want := math.Pow(0.999, float64(age)/BlocksPerWeek)
		if math.Abs(got-want) > 1e-12 {
			t.Fatalf("age %d: got %.15f want %.15f", age, got, want)
		}
	}
}

func TestFixedRateAnnualAndHalfLife(t *testing.T) {
	v := qlm.Amount(10_000_000_000_000_000)
	got := float64(valueAfter(v, 1000, 525_600)) / float64(v)
	if loss := 1 - got; loss < 0.050 || loss > 0.052 {
		t.Fatalf("annual decay %.4f, expected about 5.1%%", loss)
	}
	if r := float64(valueAfter(v, 1000, uint64(13.3*525_600))) / float64(v); math.Abs(r-0.5) > 0.002 {
		t.Fatalf("13.3 years: ratio %.4f", r)
	}
}

func TestBoundsAnnualRates(t *testing.T) {
	v := qlm.Amount(10_000_000_000_000_000)
	for _, c := range []struct {
		ppm  uint32
		want float64 // annual loss
	}{{500, 0.0257}, {2300, 0.1128}} {
		loss := 1 - float64(valueAfter(v, c.ppm, BlocksPerYear))/float64(v)
		if math.Abs(loss-c.want) > 0.0005 {
			t.Fatalf("%d ppm: annual loss %.4f, want about %.4f", c.ppm, loss, c.want)
		}
	}
}

func TestMonotoneAndAdditive(t *testing.T) {
	v := qlm.Amount(123_456_789_012)
	l := Lambda(2300)
	prev, d := v, Index{}
	for i := 0; i < 5000; i++ {
		d = d.Add(l)
		cur := Value(v, Index{}, d)
		if cur > prev {
			t.Fatalf("value rose at block %d", i)
		}
		prev = cur
	}
	if d != (Index{}).AddN(l, 5000) {
		t.Fatal("Add and AddN disagree")
	}
	// Value depends only on D − D₀.
	d0 := Index{3, 12345}
	if Value(v, d0, d0.AddN(l, 777)) != Value(v, Index{}, Index{}.AddN(l, 777)) {
		t.Fatal("value depends on more than the index difference")
	}
}

func TestDustDecaysToZero(t *testing.T) {
	if valueAfter(1, 500, 1) != 0 {
		t.Fatal("one pang should round to zero after one block")
	}
}

func TestIndexText(t *testing.T) {
	d := Index{7, 1 << 63}
	b, _ := d.MarshalText()
	var e Index
	if err := e.UnmarshalText(b); err != nil || e != d {
		t.Fatalf("round trip: %s %v", b, e)
	}
}

func TestRule(t *testing.T) {
	r := DefaultRule()
	if r.Target(0) != 2300 || r.Target(100_000) != 500 || r.Target(10_000_000) != 500 {
		t.Fatal("target at the ends")
	}
	// Gesell's 0.1% at u ≈ 72% of target.
	if got := r.Target(72_223); got != 1000 {
		t.Fatalf("target(72.2%%) = %d", got)
	}
	if r.Next(2300, 100_000) != 2200 || r.Next(500, 0) != 600 || r.Next(1000, 72_223) != 1000 {
		t.Fatal("step limit")
	}
	if r.Next(550, 100_000) != 500 || r.Next(2250, 0) != 2300 {
		t.Fatal("clamp to bounds")
	}
	f := Fixed(1000)
	for _, u := range []uint64{0, 50_000, 1 << 40} {
		if f.Next(1000, u) != 1000 {
			t.Fatal("a fixed rule moved")
		}
	}
	if Use(0, 100, 10) != 0 || Use(5, 0, 10) != 0 {
		t.Fatal("use with nothing")
	}
	// 1% of supply destroyed in four weeks is about 13% a year.
	if u := Use(1_000_000, 100_000_000, Window); u != 130_446 {
		t.Fatalf("use = %d", u)
	}
}

func TestRuleValidate(t *testing.T) {
	if DefaultRule().Validate() != nil || Fixed(1000).Validate() != nil {
		t.Fatal("valid rules rejected")
	}
	// A genesis file from before adaptive decay has no rule at all.
	if (Rule{}).Validate() == nil {
		t.Fatal("an empty rule must be rejected, not run as zero decay")
	}
	if (Rule{FloorPPM: 2000, CeilingPPM: 1000, TargetUsePPM: 1}).Validate() == nil {
		t.Fatal("floor above ceiling accepted")
	}
}

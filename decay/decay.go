// Package decay implements Qualm's adaptive demurrage.
//
// Every output loses value with age at a weekly rate d, in parts per million,
// which the chain re-measures once a week from the fees its users destroy.
// Nodes keep a running decay index D, in nats: each block adds
// λ = −ln(1 − d/10⁶) / 10,080. An output created when the index was D₀ with
// value v₀ is worth floor(v₀ · e^−(D − D₀)).
//
// Everything here is consensus code. Every node must reproduce λ, D and every
// value bit for bit, so the logarithm and exponential are computed by the
// exact integer procedures below, and testdata/vectors.json pins their output.
package decay

import (
	"errors"
	"fmt"
	"math/big"
	"math/bits"
	"strconv"

	"github.com/nobodyallegedly/qualm/qlm"
)

const (
	// BlocksPerWeek is W: one week of 60-second blocks.
	BlocksPerWeek = 10_080
	// Window is N: the four weeks of fees the rate is measured over.
	Window = 40_320
	// BlocksPerYear is Y: 365.25 days of blocks, for annualising.
	BlocksPerYear = 525_960
	// PPM is one million.
	PPM = 1_000_000
)

var (
	one128 = new(big.Int).Lsh(big.NewInt(1), 128)
	// eInv is floor(e⁻¹ · 2¹²⁸).
	eInv, _ = new(big.Int).SetString("125182886983370532117250726298150828301", 10)
)

// Lambda returns the per-block decay λ = −ln(1 − ppm/10⁶) / 10,080 for a
// weekly rate in ppm, in Q64 (units of 2⁻⁶⁴ nats), rounded down.
//
// Procedure: x = floor(ppm · 2¹²⁸ / 10⁶). Sum the series −ln(1 − x) =
// Σ xᵏ/k in Q128, where p₁ = x, pₖ = floor(pₖ₋₁ · x / 2¹²⁸), and each term is
// floor(pₖ / k), stopping at the first zero term. Then λ = floor(S / (W · 2⁶⁴)).
func Lambda(ppm uint32) uint64 {
	if ppm == 0 {
		return 0
	}
	if ppm > 500_000 {
		panic("decay rate above 50% a week") // the series would converge too slowly
	}
	x := new(big.Int).Mul(big.NewInt(int64(ppm)), one128)
	x.Quo(x, big.NewInt(PPM))
	sum := new(big.Int)
	p := new(big.Int).Set(x)
	t := new(big.Int)
	for k := int64(1); ; k++ {
		t.Quo(p, big.NewInt(k))
		if t.Sign() == 0 {
			break
		}
		sum.Add(sum, t)
		p.Mul(p, x).Rsh(p, 128)
	}
	sum.Quo(sum, big.NewInt(BlocksPerWeek))
	sum.Rsh(sum, 64)
	return sum.Uint64()
}

// Index is the decay index D in nats, as unsigned Q64.64: Int is the whole
// part and Frac the fraction in units of 2⁻⁶⁴.
type Index struct {
	Int  uint64
	Frac uint64
}

// Add returns D + λ.
func (d Index) Add(lambda uint64) Index {
	lo, carry := bits.Add64(d.Frac, lambda, 0)
	return Index{d.Int + carry, lo}
}

// AddN returns D + n·λ.
func (d Index) AddN(lambda uint64, n uint64) Index {
	hi, lo := bits.Mul64(lambda, n)
	lo, carry := bits.Add64(d.Frac, lo, 0)
	return Index{d.Int + hi + carry, lo}
}

// Sub returns D − e. It panics if e > D: the index never falls.
func (d Index) Sub(e Index) Index {
	lo, borrow := bits.Sub64(d.Frac, e.Frac, 0)
	hi, b2 := bits.Sub64(d.Int, e.Int, borrow)
	if b2 != 0 {
		panic("decay index went backwards")
	}
	return Index{hi, lo}
}

// Less reports whether D < e.
func (d Index) Less(e Index) bool { return d.Int < e.Int || (d.Int == e.Int && d.Frac < e.Frac) }

// Big returns D as the integer D · 2⁶⁴.
func (d Index) Big() *big.Int {
	b := new(big.Int).SetUint64(d.Int)
	b.Lsh(b, 64)
	return b.Or(b, new(big.Int).SetUint64(d.Frac))
}

// Float is D in nats, for display only.
func (d Index) Float() float64 { return float64(d.Int) + float64(d.Frac)/18446744073709551616.0 }

// MarshalText encodes D as the decimal integer D · 2⁶⁴, which is exact.
func (d Index) MarshalText() ([]byte, error) { return []byte(d.Big().String()), nil }

func (d *Index) UnmarshalText(b []byte) error {
	v, ok := new(big.Int).SetString(string(b), 10)
	if !ok || v.Sign() < 0 || v.BitLen() > 128 {
		return fmt.Errorf("invalid decay index %q", b)
	}
	mask := new(big.Int).SetUint64(^uint64(0))
	d.Frac = new(big.Int).And(v, mask).Uint64()
	d.Int = new(big.Int).Rsh(v, 64).Uint64()
	return nil
}

// ExpNeg returns e^−x in Q128 (a value in [0, 2¹²⁸]).
//
// Procedure: write x = n + f with n whole and f in [0, 1). If n ≥ 64 the
// result is 0. Otherwise F = f · 2⁶⁴ (f in Q128); compute e^−f by its Taylor
// series in Q128: t₀ = 2¹²⁸, tₖ = floor(floor(tₖ₋₁ · F / 2¹²⁸) / k), adding
// even terms and subtracting odd ones, stopping at the first zero term. Then
// multiply by eInv^n, where the power is taken by left-to-right
// square-and-multiply over the 64 bits of n, truncating each product to Q128,
// and the final product is truncated to Q128.
func ExpNeg(x Index) *big.Int {
	if x.Int >= 64 {
		return new(big.Int)
	}
	f := new(big.Int).SetUint64(x.Frac)
	f.Lsh(f, 64)
	sum := new(big.Int).Set(one128)
	t := new(big.Int).Set(one128)
	for k := int64(1); ; k++ {
		t.Mul(t, f).Rsh(t, 128)
		t.Quo(t, big.NewInt(k))
		if t.Sign() == 0 {
			break
		}
		if k%2 == 1 {
			sum.Sub(sum, t)
		} else {
			sum.Add(sum, t)
		}
	}
	if x.Int == 0 {
		return sum
	}
	p := new(big.Int).Set(one128)
	for i := 63; i >= 0; i-- {
		p.Mul(p, p).Rsh(p, 128)
		if x.Int>>uint(i)&1 == 1 {
			p.Mul(p, eInv).Rsh(p, 128)
		}
	}
	return sum.Mul(sum, p).Rsh(sum, 128)
}

// Value returns floor(v₀ · e^−(D − D₀)): what an output created at index d0
// with value v0 is worth at index d.
func Value(v0 qlm.Amount, d0, d Index) qlm.Amount {
	if v0 <= 0 || d == d0 {
		return v0
	}
	r := new(big.Int).Mul(big.NewInt(int64(v0)), ExpNeg(d.Sub(d0)))
	return qlm.Amount(r.Rsh(r, 128).Int64())
}

// Memo caches e^−x for repeated x, as happens when many outputs were created
// in the same block. It is not safe for concurrent use.
type Memo map[Index]*big.Int

// Value is decay.Value with caching.
func (m Memo) Value(v0 qlm.Amount, d0, d Index) qlm.Amount {
	if v0 <= 0 || d == d0 {
		return v0
	}
	x := d.Sub(d0)
	e, ok := m[x]
	if !ok {
		e = ExpNeg(x)
		m[x] = e
	}
	r := new(big.Int).Mul(big.NewInt(int64(v0)), e)
	return qlm.Amount(r.Rsh(r, 128).Int64())
}

// Rule is the adaptive rate's parameters, fixed at genesis.
type Rule struct {
	FloorPPM     uint32 `json:"floor_ppm"`      // d_min, per week
	CeilingPPM   uint32 `json:"ceiling_ppm"`    // d_max, per week; the rate at genesis
	TargetUsePPM uint64 `json:"target_use_ppm"` // u*, fees destroyed per year as ppm of supply
	StepPPM      uint32 `json:"step_ppm"`       // most the rate moves in one update
}

// DefaultRule is the whitepaper's: 0.05% to 0.23% a week, targeting fees of
// 10% of supply a year, moving at most 0.01 percentage points a week.
func DefaultRule() Rule {
	return Rule{FloorPPM: 500, CeilingPPM: 2300, TargetUsePPM: 100_000, StepPPM: 100}
}

// Fixed is a rule whose rate never moves.
func Fixed(ppm uint32) Rule { return Rule{FloorPPM: ppm, CeilingPPM: ppm, TargetUsePPM: 100_000} }

// Validate checks the rule is usable.
func (r Rule) Validate() error {
	if r.FloorPPM > r.CeilingPPM || r.CeilingPPM > 500_000 || r.TargetUsePPM == 0 {
		return errors.New("invalid decay rule")
	}
	return nil
}

// Use is u: fees destroyed (fees less rebates) over blocks blocks, annualised,
// in ppm of the aggregate unspent value a. It is 0 when a is 0.
func Use(destroyed, a qlm.Amount, blocks int64) uint64 {
	if a <= 0 || blocks <= 0 || destroyed <= 0 {
		return 0
	}
	n := new(big.Int).Mul(big.NewInt(int64(destroyed)), big.NewInt(BlocksPerYear*PPM))
	n.Quo(n, new(big.Int).Mul(big.NewInt(int64(a)), big.NewInt(blocks)))
	if !n.IsUint64() {
		return ^uint64(0)
	}
	return n.Uint64()
}

// Target is the rate the use u calls for, before the step limit.
func (r Rule) Target(u uint64) uint32 {
	u = min(u, r.TargetUsePPM)
	span := uint64(r.CeilingPPM - r.FloorPPM)
	return r.CeilingPPM - uint32(span*u/r.TargetUsePPM)
}

// Next is the rate after an update from old, given use u.
func (r Rule) Next(old uint32, u uint64) uint32 {
	t := int64(r.Target(u))
	lo, hi := int64(old)-int64(r.StepPPM), int64(old)+int64(r.StepPPM)
	t = max(lo, min(hi, t))
	t = max(int64(r.FloorPPM), min(int64(r.CeilingPPM), t))
	return uint32(t)
}

// Percent renders a ppm rate as a percentage, e.g. "0.23%".
func Percent(ppm uint32) string {
	return strconv.FormatFloat(float64(ppm)/1e4, 'f', -1, 64) + "%"
}

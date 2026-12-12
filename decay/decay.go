// Package decay implements Qualm's demurrage: every output loses 0.1% of its
// value per week of age (10,080 sixty-second blocks), rounded toward zero.
//
// The consensus rule is exact integer arithmetic, so every node computes the
// same value for every output at every height:
//
//	F(age) = floor( W^q ⊗ D^r / 2^64 ),  q = age / 10080, r = age mod 10080
//	value  = floor( v0 · F(age) / 2^64 ),  with F(0) defined as exactly 1
//
// where W = floor(0.999 · 2^128), D = floor(0.999^(1/10080) · 2^128), and ⊗
// is Q128 fixed-point multiplication truncated after every step of
// left-to-right square-and-multiply exponentiation.
package decay

import (
	"math/big"
	"math/bits"
	"sync"

	"github.com/nobodyallegedly/qualm/qlm"
)

// BlocksPerWeek is the number of 60-second blocks in a week.
const BlocksPerWeek = 10080

var (
	// W is 0.999 in Q128, exact to the last bit (floor(999·2^128/1000)).
	W, _ = new(big.Int).SetString("339942084554017524999911232824336443244", 10)
	// D is 0.999^(1/10080) in Q128.
	D, _ = new(big.Int).SetString("340282333145878471299326592806670537747", 10)
)

// powQ128 computes x^n in Q128 with truncation after each multiplication.
func powQ128(x *big.Int, n uint64) *big.Int {
	one := new(big.Int).Lsh(big.NewInt(1), 128)
	r := new(big.Int).Set(one)
	for i := 63; i >= 0; i-- {
		r.Mul(r, r).Rsh(r, 128)
		if n>>uint(i)&1 == 1 {
			r.Mul(r, x).Rsh(r, 128)
		}
	}
	return r
}

// factor computes F(age) in Q64. Callers handle age 0 separately.
func factor(age uint64) uint64 {
	f := powQ128(W, age/BlocksPerWeek)
	f.Mul(f, powQ128(D, age%BlocksPerWeek)).Rsh(f, 128)
	f.Rsh(f, 64)
	return f.Uint64()
}

// cache memoises F by age. Each block adds at most one new age in steady
// state, because every output's age advances by one.
var cache struct {
	sync.RWMutex
	f map[uint64]uint64
}

// Factor returns F(age) in Q64 (age > 0).
func Factor(age uint64) uint64 {
	cache.RLock()
	v, ok := cache.f[age]
	cache.RUnlock()
	if ok {
		return v
	}
	v = factor(age)
	cache.Lock()
	if cache.f == nil {
		cache.f = make(map[uint64]uint64)
	}
	cache.f[age] = v
	cache.Unlock()
	return v
}

// Value returns what an output created at height h0 with value v0 is worth at
// height h. It never increases with h, and it is v0 when h <= h0.
func Value(v0 qlm.Amount, h0, h int64) qlm.Amount {
	if h <= h0 || v0 <= 0 {
		return v0
	}
	hi, _ := bits.Mul64(uint64(v0), Factor(uint64(h-h0)))
	return qlm.Amount(hi)
}

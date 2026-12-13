package sim

import (
	"testing"

	"github.com/nobodyallegedly/qualm/qlm"
)

const btcDay = 5 * 100_000_000 // 5 BTC of fees a day

func sum(days []Day, f func(Day) qlm.Amount) (t qlm.Amount) {
	for _, d := range days {
		t += f(d)
	}
	return
}

func TestIdleValidatorsProfit(t *testing.T) {
	r, err := Run(Params{Days: 365, BTCFeesPerDay: btcDay, ClaimedPPM: 100_000, StakePPM: 300_000})
	if err != nil {
		t.Fatal(err)
	}
	for i, d := range r.Days {
		if d.ClaimsPaid != d.Minted {
			t.Fatalf("day %d: idle Qualm should pay claims in full: %d of %d", i, d.ClaimsPaid, d.Minted)
		}
	}
	last := r.Days[364]
	if last.DecayPPM != 2300 {
		t.Fatalf("idle rate should stay at the ceiling, got %d", last.DecayPPM)
	}
	paid, lost := sum(r.Days, func(d Day) qlm.Amount { return d.Validators }), sum(r.Days, func(d Day) qlm.Amount { return d.StakeDecay })
	if paid <= 2*lost {
		t.Fatalf("idle validators should take everyone's decay: paid %d, lost %d", paid, lost)
	}
}

func TestBusyClaimsPayLess(t *testing.T) {
	r, err := Run(Params{Days: 365, BTCFeesPerDay: btcDay, ClaimedPPM: 100_000, UsePPM: 300_000, StakePPM: 300_000})
	if err != nil {
		t.Fatal(err)
	}
	last := r.Days[364]
	if last.ClaimsPaid >= last.Minted {
		t.Fatalf("busy Qualm should pay claims less than a pang per sat: %d of %d", last.ClaimsPaid, last.Minted)
	}
	if last.Validators >= last.StakeDecay {
		t.Fatalf("busy validators should lose: paid %d, lost %d", last.Validators, last.StakeDecay)
	}
	if last.DecayPPM >= 2300 {
		t.Fatalf("busy rate should fall, got %d", last.DecayPPM)
	}
	if 10*last.Rebates > 9*last.Fees {
		t.Fatal("a rebate above nine tenths of the fee")
	}
}

func TestNothingStakedDestroys(t *testing.T) {
	r, err := Run(Params{Days: 30, BTCFeesPerDay: btcDay, ClaimedPPM: 1_000_000})
	if err != nil {
		t.Fatal(err)
	}
	if r.Days[29].Destroyed == 0 || r.Days[29].Validators != 0 {
		t.Fatal("with nothing staked the validators' share should be destroyed")
	}
}

func TestPersonHeldRots(t *testing.T) {
	txs := []Tx{
		// Two inputs of three are theirs: 60% of the input value.
		{Day: 10, Txid: "a", Fee: 10_000, VSize: 200, Inputs: []int64{40_000, 20_000}, TotalIn: 100_000},
		// Overpaid: 200 vB at 10 sat/vB is a cap of 2,000 sats.
		{Day: 200, Txid: "b", Fee: 50_000, VSize: 200, RefRate: 10_000, Inputs: []int64{5_000}, TotalIn: 5_000},
	}
	r, err := Run(Params{Days: 365, BTCFeesPerDay: btcDay, ClaimedPPM: 100_000, StakePPM: 300_000, Txs: txs})
	if err != nil {
		t.Fatal(err)
	}
	a, b := r.Claims[0], r.Claims[1]
	if a.Share != 6_000 || a.Capped || a.Paid != 6_000 {
		t.Fatalf("pro rata claim: %+v", a)
	}
	if b.Share != 2_000 || !b.Capped {
		t.Fatalf("capped claim: %+v", b)
	}
	if a.HeldNow >= a.Paid || a.HeldNow < a.Paid*85/100 {
		t.Fatalf("a year of decay at ≤0.23%%/week: %d from %d", a.HeldNow, a.Paid)
	}
	last := r.Days[364]
	if last.Spent != a.Paid+b.Paid || last.Held != a.HeldNow+b.HeldNow || last.Held >= last.Spent {
		t.Fatalf("held %d, spent %d", last.Held, last.Spent)
	}
	if r.Days[9].Held != 0 || r.Days[10].Held != a.Paid {
		t.Fatal("a claim should appear, undecayed, on its day")
	}
}

func TestRejects(t *testing.T) {
	for _, p := range []Params{
		{Days: 0},
		{Days: 10, ClaimedPPM: 2_000_000},
		{Days: 10, BTCFeesByDay: []int64{1}},
		{Days: 10, Txs: []Tx{{Day: 11, VSize: 1, TotalIn: 1}}},
	} {
		if _, err := Run(p); err == nil {
			t.Fatalf("accepted %+v", p)
		}
	}
}

// TestCatchingOnFlips: as Qualm's use grows from nothing, a claimed satoshi
// starts above what a spent pang gets back and ends below it.
func TestCatchingOnFlips(t *testing.T) {
	days := 3 * 365
	use := make([]int64, days)
	for i := range use {
		use[i] = int64(400_000 * i / (days - 1))
	}
	r, err := Run(Params{Days: days, BTCFeesPerDay: btcDay, ClaimedPPM: 100_000, UseByDay: use, StakePPM: 300_000})
	if err != nil {
		t.Fatal(err)
	}
	week := func(w int) (sat, pang float64) {
		var M, F, paid, reb float64
		for _, d := range r.Days[w*7 : w*7+7] {
			M, F, paid, reb = M+float64(d.Minted), F+float64(d.Fees), paid+float64(d.ClaimsPaid), reb+float64(d.Rebates)
		}
		return paid / M, reb / F
	}
	if sat, pang := week(4); sat <= pang {
		t.Fatalf("early on a sat claimed should pay more: %.2f against %.2f", sat, pang)
	}
	if sat, pang := week(days/7 - 1); sat >= pang || pang > 0.9 {
		t.Fatalf("later a pang spent should get back more: %.2f against %.2f", sat, pang)
	}
	if _, err := Run(Params{Days: 10, BTCFeesPerDay: btcDay, UseByDay: use[:5]}); err == nil {
		t.Fatal("too few days of use accepted")
	}
}

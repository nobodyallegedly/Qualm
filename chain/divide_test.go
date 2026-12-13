package chain

import (
	"testing"

	"github.com/nobodyallegedly/qualm/qlm"
)

// TestDivideIdle: when the pot exceeds what was asked, claimants are paid in
// full, a spender gets half its fee and the other half is destroyed, and
// validators take the rest, more than their stake lost.
func TestDivideIdle(t *testing.T) {
	// P = 1,000 of decay + 500 claimed; W = 500 + 100 + 200.
	d := Divide(1_500, []qlm.Amount{500}, []qlm.Amount{100}, 200)
	if d.Paid[0] != 500 || d.Rebates[0] != 50 || d.Destroyed != 50 || d.Validators != 1_500-500-100 {
		t.Fatalf("%+v", d)
	}
	if d.Validators <= 200 {
		t.Fatal("idle validators should gain")
	}
}

// TestDivideBusy: when the queues ask more than the pot holds, everyone
// gets the same fraction P/W; validators get less than their stake lost.
func TestDivideBusy(t *testing.T) {
	// P = 100 + 500; W = 500 + 900 + 200 = 1,600.
	d := Divide(600, []qlm.Amount{500}, []qlm.Amount{900}, 200)
	if d.Paid[0] != 500*600/1600 || d.Rebates[0] != 900*600/1600 || d.Destroyed != 0 {
		t.Fatalf("%+v", d)
	}
	if d.Validators != 600-187-337 || d.Validators >= 200 {
		t.Fatalf("busy validators should get V·P/W = 75 < 200: %+v", d)
	}
}

// TestDivideHalfCapDestroyed: between the two, the spenders' ceiling bites
// and what it cuts off is destroyed, not handed to validators.
func TestDivideHalfCapDestroyed(t *testing.T) {
	// P = 900; W = 400 + 400 + 200 = 1,000: shares are 90%.
	d := Divide(900, []qlm.Amount{400}, []qlm.Amount{400}, 200)
	if d.Paid[0] != 360 || d.Rebates[0] != 200 || d.Destroyed != 160 || d.Validators != 180 {
		t.Fatalf("%+v", d)
	}
}

// TestValidatorsLessAsSpendingGrows: at any age, more Qualm spending never
// pays validators more, beyond a pang of rounding per share.
func TestValidatorsLessAsSpendingGrows(t *testing.T) {
	for _, P := range []qlm.Amount{1_000, 10_000, 1_000_000} {
		last := qlm.Amount(-1)
		for f := qlm.Amount(1_000_000); f >= 0; f -= 10_000 {
			g := Divide(P+5_000, []qlm.Amount{5_000}, []qlm.Amount{f}, 300).Validators
			if last >= 0 && g+2 < last { // two floors of rounding
				t.Fatalf("P %d: fee %d pays validators %d, more fee paid %d", P, f, g, last)
			}
			last = g
		}
	}
}

func TestDivideEmpty(t *testing.T) {
	if d := Divide(77, nil, nil, 0); d.Destroyed != 77 {
		t.Fatalf("%+v", d)
	}
	if d := Divide(77, []qlm.Amount{7}, nil, 0); d.Paid[0] != 7 || d.Destroyed != 70 {
		t.Fatalf("nothing staked: %+v", d)
	}
}

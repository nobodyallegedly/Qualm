package chain

import (
	"testing"

	"github.com/nobodyallegedly/qualm/qlm"
)

// TestDivideIdle: when the pot exceeds what was asked, claimants are paid in
// full, a spender gets nine tenths of its fee and the rest of its due is
// destroyed, and validators take the rest, more than their stake lost.
func TestDivideIdle(t *testing.T) {
	// P = 1,000 of decay + 500 claimed; W = 500 + 3 × 100 + 200.
	d := Divide(1_500, []qlm.Amount{500}, []qlm.Amount{100}, 200)
	if d.Paid[0] != 500 || d.Rebates[0] != 90 || d.Destroyed != 210 || d.Validators != 1_500-500-300 {
		t.Fatalf("%+v", d)
	}
	if d.Validators <= 200 {
		t.Fatal("idle validators should gain")
	}
}

// TestDivideBusy: when the queues ask more than the pot holds, everyone
// gets the same fraction P/W of what they asked; a Qualm fee asks three
// times its size, so a pang spent gets back more than a satoshi claimed.
// Validators get less than their stake lost.
func TestDivideBusy(t *testing.T) {
	// P = 100 + 500; W = 500 + 3 × 900 + 200 = 3,400.
	d := Divide(600, []qlm.Amount{500}, []qlm.Amount{900}, 200)
	if d.Paid[0] != 500*600/3400 || d.Rebates[0] != 2700*600/3400 || d.Destroyed != 0 {
		t.Fatalf("%+v", d)
	}
	if d.Rebates[0]*500 <= d.Paid[0]*900 {
		t.Fatalf("a pang spent should beat a satoshi claimed: %+v", d)
	}
	if d.Validators != 600-88-476 || d.Validators >= 200 {
		t.Fatalf("busy validators should get V·P/W = 35 < 200: %+v", d)
	}
}

// TestDivideCeilingDestroyed: between the two, the spenders' ceiling bites
// and what it cuts off is destroyed, not handed to validators.
func TestDivideCeilingDestroyed(t *testing.T) {
	// P = 900; W = 400 + 3 × 400 + 200 = 1,800: shares are half of what
	// was asked. The spender is due 600 and keeps 360, nine tenths of 400.
	d := Divide(900, []qlm.Amount{400}, []qlm.Amount{400}, 200)
	if d.Paid[0] != 200 || d.Rebates[0] != 360 || d.Destroyed != 240 || d.Validators != 100 {
		t.Fatalf("%+v", d)
	}
}

// TestSpenderAlwaysLoses: whatever the pot, no fee earns back more than
// nine tenths of itself, rounded down; one pang earns nothing.
func TestSpenderAlwaysLoses(t *testing.T) {
	for _, f := range []qlm.Amount{1, 7, 10, 999, 1_000_000} {
		d := Divide(1_000_000_000, nil, []qlm.Amount{f}, 1)
		if d.Rebates[0] >= f || d.Rebates[0] != f*9/10 {
			t.Fatalf("fee %d rebated %d", f, d.Rebates[0])
		}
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

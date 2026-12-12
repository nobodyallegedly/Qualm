package chain

import (
	"testing"

	"github.com/nobodyallegedly/qualm/decay"
	"github.com/nobodyallegedly/qualm/qlm"
)

// runWeek produces blocks until the next weekly update has happened.
func (h *harness) runWeek(producer qlm.PrivKey) *Block {
	var b *Block
	for {
		b = h.next(producer)
		if b.Header.Height%decay.BlocksPerWeek == 0 {
			return b
		}
	}
}

func TestFixedRuleNeverMoves(t *testing.T) {
	h := newHarness(t, 0, qlm.PubKey{})
	h.claim(100_000, qlm.NewPrivKey().PubKey())
	b := h.runWeek(h.boot)
	if b.Header.DecayPPM != 1000 || b.Header.NextDecayPPM != 1000 {
		t.Fatalf("rate moved: %+v", b.Header)
	}
	if want := (decay.Index{}).AddN(decay.Lambda(1000), decay.BlocksPerWeek); b.Header.D != want {
		t.Fatalf("D after a week = %v, want %v", b.Header.D, want)
	}
}

func TestIdleEconomyStaysAtCeiling(t *testing.T) {
	h := newHarnessRule(t, 0, qlm.PubKey{}, decay.DefaultRule())
	h.claim(100_000, qlm.NewPrivKey().PubKey())
	b := h.runWeek(h.boot)
	if b.Header.DecayPPM != 2300 || b.Header.Use != 0 || b.Header.NextDecayPPM != 2300 {
		t.Fatalf("idle week: %+v", b.Header)
	}
}

func TestBusyEconomyStepsDown(t *testing.T) {
	h := newHarnessRule(t, 0, qlm.PubKey{}, decay.DefaultRule())
	alice := qlm.NewPrivKey()
	h.claim(150_000, alice.PubKey())
	mature(h)
	// Destroy a lot in fees early in the week: far above 10% of supply a year.
	ops, bal := h.outputsOf(alice.PubKey())
	tx := Tx{RebateTo: alice.PubKey(), Inputs: []Input{{Prev: ops[0]}},
		Outputs: []Output{{Value: bal / 2, Key: alice.PubKey()}}}
	tx.Sign(alice, h.owner)
	h.next(h.boot, tx)
	b := h.runWeek(h.boot)
	if b.Header.Use <= 100_000 {
		t.Fatalf("use %d should exceed the target", b.Header.Use)
	}
	if b.Header.DecayPPM != 2300 || b.Header.NextDecayPPM != 2200 {
		t.Fatalf("expected one 100 ppm step down, got %d -> %d", b.Header.DecayPPM, b.Header.NextDecayPPM)
	}
	n := h.next(h.boot)
	if n.Header.DecayPPM != 2200 {
		t.Fatal("new rate not applied from the next block")
	}
	if n.Header.D != b.Header.D.Add(decay.Lambda(2200)) {
		t.Fatal("index did not advance by the new λ")
	}
}

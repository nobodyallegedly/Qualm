package chain

import (
	"testing"

	"github.com/nobodyallegedly/qualm/decay"
	"github.com/nobodyallegedly/qualm/qlm"
)

func (h *harness) spendAll(from qlm.PrivKey, fee qlm.Amount) Tx {
	h.t.Helper()
	ops, bal := h.outputsOf(from.PubKey())
	tx := Tx{RebateTo: from.PubKey(), Outputs: []Output{{Value: bal - fee, Key: qlm.NewPrivKey().PubKey()}}}
	for _, op := range ops {
		tx.Inputs = append(tx.Inputs, Input{Prev: op})
	}
	tx.Sign(from, h.owner)
	return tx
}

// TestBusyQualmPaysClaimsUnderOnePangPerSat: when Qualm's spenders pay more
// in fees than holders lose to decay, the pot cannot pay every queue in
// full, and a Bitcoin claim returns less than a pang per satoshi.
func TestBusyQualmPaysClaimsUnderOnePangPerSat(t *testing.T) {
	h := newHarness(t)
	alice, bob := qlm.NewPrivKey(), qlm.NewPrivKey()
	h.claim(100_000, alice.PubKey())
	mature(h)
	h.claim(5_000, bob.PubKey())
	b := h.next(h.boot, h.spendAll(alice, 50_000))
	if len(b.Mints) != 1 || len(b.Txs) != 1 {
		t.Fatalf("setup: %d mints, %d txs in one block", len(b.Mints), len(b.Txs))
	}
	m, hd := b.Mints[0], b.Header
	P, W := hd.Pot+hd.Minted, hd.Minted+FeeWeight*hd.Fees+hd.StakeDecay
	if m.Amount != 5_000 || P >= W {
		t.Fatalf("setup: claim %d, pot %d, weight %d", m.Amount, P, W)
	}
	if want := mulDiv(m.Amount, P, W); m.Paid != want || m.Paid >= m.Amount {
		t.Fatalf("claim of %d sats paid %d pangs, want %d (< 1 per sat)", m.Amount, m.Paid, want)
	}
	if _, got := h.outputsOf(bob.PubKey()); got != m.Paid {
		t.Fatalf("bob holds %d, was paid %d", got, m.Paid)
	}
	// The spender's fee asks three times its size, at the same ratio, and
	// gets back less than it paid but more per pang than the claim per sat.
	if want := min(mulDiv(FeeWeight*hd.Fees, P, W), hd.Fees*RebateCeiling/10); hd.Rebates != want || hd.Rebates >= hd.Fees {
		t.Fatalf("rebate %d on fee %d, want %d", hd.Rebates, hd.Fees, want)
	}
	if hd.Rebates*m.Amount <= m.Paid*hd.Fees {
		t.Fatalf("a pang spent got back %d/%d, a sat claimed %d/%d", hd.Rebates, hd.Fees, m.Paid, m.Amount)
	}
	// Supply grows by the whole claim: what the claimant did not get is in
	// the pot, and with nothing staked, destroyed.
	if hd.PotDestroyed != P-m.Paid-hd.Rebates-hd.Carry {
		t.Fatalf("destroyed %d", hd.PotDestroyed)
	}
}

// TestIdleQualmPaysClaimsInFullAndValidatorsTheRest: with stake and no
// traffic, claimants get a pang per satoshi and validators everyone's decay.
func TestIdleQualmPaysClaimsInFullAndValidatorsTheRest(t *testing.T) {
	// A steep rate, so a small test stake loses whole pangs every block.
	h := newHarnessRule(t, decay.Fixed(500_000))
	val, carol := qlm.NewPrivKey(), qlm.NewPrivKey()
	h.stakeFor(val, 200_000)
	for i := 0; i < 20; i++ {
		h.next(val)
	}
	h.claim(3_000, carol.PubKey())
	b := h.next(val)
	if len(b.Mints) != 1 {
		t.Fatal("claim not minted")
	}
	hd := b.Header
	if m := b.Mints[0]; m.Paid != m.Amount {
		t.Fatalf("idle claim paid %d of %d", m.Paid, m.Amount)
	}
	if hd.StakeDecay == 0 || hd.PotDestroyed != 0 || hd.Validators == 0 {
		t.Fatalf("stake decay %d, destroyed %d, validators %d", hd.StakeDecay, hd.PotDestroyed, hd.Validators)
	}
	// The validator is the only staker: it takes all but the claim (and
	// rounding dust, which carries).
	if hd.Validators+hd.Carry != hd.Pot {
		t.Fatalf("validators %d + carry %d != decay %d", hd.Validators, hd.Carry, hd.Pot)
	}
	var paid qlm.Amount
	for _, o := range b.Settlement {
		if o.Key == val.PubKey() {
			paid += o.Value
		}
	}
	if paid != hd.Validators {
		t.Fatalf("settlement pays the validator %d, header says %d", paid, hd.Validators)
	}
}

// TestMissedProposerForfeits: a validator whose round passed without its
// proposal gets nothing in the block; its share carries to the next pot.
func TestMissedProposerForfeits(t *testing.T) {
	h := newHarnessRule(t, decay.Fixed(500_000))
	v1, v2 := qlm.NewPrivKey(), qlm.NewPrivKey()
	h.claim(100_000, v1.PubKey())
	h.claim(100_000, v2.PubKey())
	mature(h)
	var stakes []Tx
	for _, k := range []qlm.PrivKey{v1, v2} {
		ops, bal := h.outputsOf(k.PubKey())
		tx := Tx{RebateTo: k.PubKey(), Outputs: []Output{{Value: bal - 200, Key: k.PubKey(), Kind: Stake}}}
		for _, op := range ops {
			tx.Inputs = append(tx.Inputs, Input{Prev: op})
		}
		tx.Sign(k, h.owner)
		stakes = append(stakes, tx)
	}
	if b := h.next(h.boot, stakes...); len(b.Txs) != 2 {
		t.Fatal("stakes not included")
	}
	h.join(v1, v2)
	h.next(h.boot)
	if len(h.s.Validators()) != 2 {
		t.Fatal("validators did not join")
	}
	first := h.s.ProposerAt(0)
	r := int32(1)
	for h.s.ProposerAt(r) == first {
		r++
	}
	b, _, err := h.s.Build(Proposal{Time: h.s.Time + 60, Producer: h.s.ProposerAt(r), BTCHeight: h.s.BTCHeight, Round: r}, h.ix, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range b.Settlement {
		if o.Key == first {
			t.Fatal("the validator that missed round 0 was paid")
		}
	}
	if b.Header.Validators == 0 || b.Header.Carry < b.Header.Validators/2 {
		t.Fatalf("validators %d, carry %d", b.Header.Validators, b.Header.Carry)
	}
}

// TestWashTradingByAValidator: a staked producer trading with itself pays
// the fee, recovers at most half, and its validator share can only fall.
func TestWashTradingByAValidator(t *testing.T) {
	h := newHarnessRule(t, decay.Fixed(500_000))
	val, trader := qlm.NewPrivKey(), qlm.NewPrivKey()
	h.stakeFor(val, 200_000)
	h.claim(200_000, trader.PubKey())
	for i := 0; i < 5; i++ {
		h.next(val)
	}
	for round := 0; round < 5; round++ {
		_, before := h.outputsOf(trader.PubKey())
		fee := qlm.Amount(2000 * (round + 1))
		tx := h.spendAll(trader, fee)
		tx.Outputs[0].Key = trader.PubKey()
		tx.Sign(trader, h.owner)
		quiet, _, err := h.s.Build(Proposal{Time: h.s.Time + 60, Producer: val.PubKey(), BTCHeight: h.s.BTCHeight}, h.ix, true)
		if err != nil {
			t.Fatal(err)
		}
		b := h.next(val, tx)
		if len(b.Txs) != 1 || before == 0 {
			t.Fatal("trade not included")
		}
		// The trade's net: −fee + rebate, plus any change in the validator's
		// payment against the same block without it.
		gain := -b.Header.Fees + b.Header.Rebates + b.Header.Validators - quiet.Header.Validators
		if gain > -b.Header.Fees/2 || b.Header.Validators > quiet.Header.Validators {
			t.Fatalf("round %d: wash trade netted %d on a fee of %d (validators %d vs %d)", round, gain, b.Header.Fees, b.Header.Validators, quiet.Header.Validators)
		}
	}
}

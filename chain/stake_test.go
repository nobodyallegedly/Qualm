package chain

import (
	"testing"

	"github.com/nobodyallegedly/qualm/qlm"
)

// stakeFor claims QLM for key and stakes nearly all of it.
func (h *harness) stakeFor(key qlm.PrivKey, fee int64) {
	h.t.Helper()
	h.claim(fee, key.PubKey())
	mature(h)
	ops, bal := h.outputsOf(key.PubKey())
	tx := Tx{RebateTo: key.PubKey(), Outputs: []Output{{Value: bal - 200, Key: key.PubKey(), Kind: Stake}}}
	for _, op := range ops {
		tx.Inputs = append(tx.Inputs, Input{Prev: op})
	}
	tx.Sign(key, h.owner)
	if b := h.next(h.boot, tx); len(b.Txs) != 1 {
		h.t.Fatal("stake transaction not included")
	}
	h.join(key)
	if b := h.next(h.boot); len(b.Joins) != 1 {
		h.t.Fatal("join not included")
	}
}

// producerKey finds the private key for the next proposer among keys.
func producerKey(h *harness, keys ...qlm.PrivKey) qlm.PrivKey {
	p := h.s.Proposer()
	for _, k := range append(keys, h.boot) {
		if k.PubKey() == p {
			return k
		}
	}
	h.t.Fatal("no key for the proposer")
	return qlm.PrivKey{}
}

func (h *harness) stakeOps(k qlm.PubKey, kind OutKind) []OutPoint {
	var ops []OutPoint
	for op, u := range h.s.UTXOs {
		if u.Key == k && u.Kind == kind {
			ops = append(ops, op)
		}
	}
	sortOutPoints(ops)
	return ops
}

func TestUnbonding(t *testing.T) {
	h := newHarness(t, 0, qlm.PubKey{})
	val := qlm.NewPrivKey()
	h.stakeFor(val, 50_000)
	op := h.stakeOps(val.PubKey(), Stake)[0]
	v := h.s.Value(h.s.UTXOs[op])
	build := func(tx Tx) error {
		_, _, err := h.s.Build(Proposal{Time: h.s.Time + 60, Producer: h.s.Proposer(), BTCHeight: h.s.BTCHeight, Txs: []Tx{tx}}, h.ix, true)
		return err
	}
	sign := func(outs ...Output) Tx {
		tx := Tx{RebateTo: val.PubKey(), Inputs: []Input{{Prev: op}}, Outputs: outs}
		tx.Sign(val, h.owner)
		return tx
	}
	if build(sign(Output{Value: v - 200, Key: val.PubKey()})) == nil {
		t.Fatal("stake was spent straight to a plain output")
	}
	next := h.s.Height + 1
	if build(sign(Output{Value: v - 200, Key: val.PubKey(), Kind: Unbonding, Until: next + 5})) == nil {
		t.Fatal("unbonding shorter than the unbonding period accepted")
	}
	until := next + h.s.Params.UnbondingBlocks
	unbond := sign(Output{Value: v - 200, Key: val.PubKey(), Kind: Unbonding, Until: until})
	h.next(val, unbond)
	if len(h.s.Validators()) != 0 {
		t.Fatal("unbonding stake still votes")
	}
	uop := h.stakeOps(val.PubKey(), Unbonding)[0]
	release := func() Tx {
		tx := Tx{RebateTo: val.PubKey(), Inputs: []Input{{Prev: uop}},
			Outputs: []Output{{Value: h.s.Value(h.s.UTXOs[uop]) - 200, Key: val.PubKey()}}}
		tx.Sign(val, h.owner)
		return tx
	}
	if _, _, err := h.s.Build(Proposal{Time: h.s.Time + 60, Producer: h.s.Proposer(), BTCHeight: h.s.BTCHeight, Txs: []Tx{release()}}, h.ix, true); err == nil {
		t.Fatal("unbonding output spent early")
	}
	for h.s.Height < until {
		h.next(h.boot)
	}
	if b := h.next(h.boot, release()); len(b.Txs) != 1 {
		t.Fatal("unbonding output not spendable after its period")
	}
}

func TestEquivocationIsSlashed(t *testing.T) {
	h := newHarness(t, 0, qlm.PubKey{})
	val := qlm.NewPrivKey()
	h.stakeFor(val, 50_000)
	staked := h.s.Value(h.s.UTXOs[h.stakeOps(val.PubKey(), Stake)[0]])

	// The validator prevotes for two different blocks at the same step.
	a := Vote{Type: Prevote, Height: h.s.Height, Round: 0, Block: qlm.Hash{1}}
	b := a
	b.Block = qlm.Hash{2}
	a.Sign(h.s.Params.ChainID, val)
	b.Sign(h.s.Params.ChainID, val)
	ev := Evidence{a, b}

	forged := ev
	forged.B.Sig[0] ^= 1
	if _, _, err := h.s.Build(Proposal{Time: h.s.Time + 60, Producer: val.PubKey(), BTCHeight: h.s.BTCHeight, Evidence: []Evidence{forged}}, h.ix, true); err == nil {
		t.Fatal("forged evidence accepted")
	}
	agree := ev
	agree.B = agree.A
	if _, _, err := h.s.Build(Proposal{Time: h.s.Time + 60, Producer: val.PubKey(), BTCHeight: h.s.BTCHeight, Evidence: []Evidence{agree}}, h.ix, true); err == nil {
		t.Fatal("identical votes accepted as evidence")
	}

	blk, ns, err := h.s.Build(Proposal{Time: h.s.Time + 60, Producer: val.PubKey(), BTCHeight: h.s.BTCHeight, Evidence: []Evidence{ev}}, h.ix, true)
	if err != nil {
		t.Fatal(err)
	}
	blk.Sign(val)
	if _, err := h.s.Apply(blk, h.ix); err != nil {
		t.Fatal(err)
	}
	if blk.Header.Slashed < staked*99/100 || len(ns.Validators()) != 0 {
		t.Fatalf("slashed %d of %d", blk.Header.Slashed, staked)
	}
	h.s = ns
	h.checkInvariant()
	if _, _, err := h.s.Build(Proposal{Time: h.s.Time + 60, Producer: h.s.Proposer(), BTCHeight: h.s.BTCHeight, Evidence: []Evidence{ev}}, h.ix, true); err == nil {
		t.Fatal("the same equivocation was slashed twice")
	}
}

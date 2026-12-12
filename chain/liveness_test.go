package chain

import (
	"testing"

	"github.com/nobodyallegedly/qualm/qlm"
)

// stakeOnly claims for key and stakes it, without joining.
func (h *harness) stakeOnly(key qlm.PrivKey, fee int64) {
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
}

func TestJoinsAreChecked(t *testing.T) {
	h := newHarness(t, 0, qlm.PubKey{})
	val, stranger := qlm.NewPrivKey(), qlm.NewPrivKey()
	h.stakeOnly(val, 50_000)
	try := func(j Join) error {
		_, _, err := h.s.Build(Proposal{Time: h.s.Time + 60, Producer: h.boot.PubKey(), BTCHeight: h.s.BTCHeight, Joins: []Join{j}}, h.ix, true)
		return err
	}
	var j Join
	j.Sign(h.s.Params.ChainID, stranger, h.s.Height+1)
	if try(j) == nil {
		t.Fatal("a key with no stake joined")
	}
	j.Sign(h.s.Params.ChainID, val, h.s.Height+1-JoinWindow-1)
	if try(j) == nil {
		t.Fatal("a stale join was accepted")
	}
	j.Sign(h.s.Params.ChainID, val, h.s.Height+1)
	forged := j
	forged.Key = stranger.PubKey()
	if try(forged) == nil {
		t.Fatal("a join signed by another key was accepted")
	}
	if err := try(j); err != nil {
		t.Fatal(err)
	}
	if !h.s.NeedsJoin(val.PubKey()) || h.s.NeedsJoin(stranger.PubKey()) {
		t.Fatal("NeedsJoin")
	}
}

// TestAbsentValidatorDropsOut: a validator that stops precommitting stops
// counting after AbsentBlocks, keeps its stake, and can join again.
func TestAbsentValidatorDropsOut(t *testing.T) {
	h := newHarness(t, 0, qlm.PubKey{})
	h.s.Params.AbsentBlocks = 5
	big, small := qlm.NewPrivKey(), qlm.NewPrivKey()
	h.stakeOnly(big, 200_000)
	h.stakeOnly(small, 20_000) // well under a third: big alone commits
	h.join(big, small)
	h.next(h.boot)
	if len(h.s.Validators()) != 2 {
		t.Fatal("validators did not join")
	}
	// Only big signs from now on; small never appears in a last commit.
	step := func() *Block {
		t.Helper()
		r := int32(0)
		for h.s.ProposerAt(r) != big.PubKey() {
			r++
		}
		b, _, err := h.s.Build(Proposal{Time: h.s.Time + 60, Producer: big.PubKey(), BTCHeight: h.s.BTCHeight, Round: r,
			LastCommit: h.blocks[len(h.blocks)-1].Votes}, h.ix, false)
		if err != nil {
			t.Fatal(err)
		}
		b.Sign(big)
		n, err := h.s.Apply(b, h.ix)
		if err != nil {
			t.Fatal(err)
		}
		h.s = n
		h.blocks = append(h.blocks, b)
		h.checkInvariant()
		return b
	}
	for i := 0; i < 5; i++ {
		step()
		if !h.s.IsActive(small.PubKey()) {
			t.Fatalf("dropped after only %d blocks", i+1)
		}
	}
	step()
	if h.s.IsActive(small.PubKey()) || !h.s.IsActive(big.PubKey()) {
		t.Fatal("absent validator still counts, or the live one was dropped")
	}
	if len(h.stakeOps(small.PubKey(), Stake)) == 0 {
		t.Fatal("dropping out took the stake")
	}
	if !h.s.NeedsJoin(small.PubKey()) {
		t.Fatal("dropped validator cannot rejoin")
	}
}

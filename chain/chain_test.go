package chain

import (
	"context"
	"testing"

	"github.com/nobodyallegedly/qualm/btc"
	"github.com/nobodyallegedly/qualm/decay"
	"github.com/nobodyallegedly/qualm/qlm"
	"github.com/nobodyallegedly/qualm/store"
)

type harness struct {
	t      *testing.T
	btc    *btc.Mock
	ix     *btc.Index
	s      *State
	boot   qlm.PrivKey
	blocks []*Block
	joins  []Join // included in the next block
}

// join has the keys announce themselves; they count from the block after next.
func (h *harness) join(keys ...qlm.PrivKey) {
	for _, k := range keys {
		var j Join
		j.Sign(h.s.Params.ChainID, k, h.s.Height+1)
		h.joins = append(h.joins, j)
	}
}

// newHarness runs the original tests on a fixed 0.1%-a-week rule: the
// adaptive rule's special case in which d never moves.
func newHarness(t *testing.T) *harness {
	return newHarnessRule(t, decay.Fixed(1000))
}

// newHarnessRule makes a chain whose pioneer is boot: boot pays the first
// in-transaction claim after the anchor, a 1-sat fee, already final.
func newHarnessRule(t *testing.T, rule decay.Rule) *harness {
	t.Helper()
	m := btc.NewMock(30, 1000) // background traffic at 1,000 sat/vB
	db, _ := store.Open("")
	p := DefaultParams()
	p.ChainID = "qualm-test"
	p.ClaimDepth = 3
	p.UnbondingBlocks = 10
	p.BTCStartHeight = 30 - 2
	p.Decay = rule
	p.AnchorAfter = 0
	boot := qlm.NewPrivKey()
	bootKey := boot.PubKey()
	if _, err := m.Pay(1, &bootKey); err != nil {
		t.Fatal(err)
	}
	m.Mine(int(p.ClaimDepth))
	ix, err := btc.NewIndex(m, db, 0, p.ClaimDepth)
	if err != nil {
		t.Fatal(err)
	}
	s, g := Genesis(p)
	return &harness{t: t, btc: m, ix: ix, s: s, boot: boot, blocks: []*Block{g}}
}

// started is a harness whose first block is already made: the pioneer's own
// claim is minted and out of the way.
func started(t *testing.T) *harness {
	h := newHarness(t)
	h.next(h.boot)
	return h
}

// next builds, signs, re-validates and applies a block.
func (h *harness) next(producer qlm.PrivKey, txs ...Tx) *Block {
	h.t.Helper()
	return h.nextWith(producer, txs, nil)
}

func (h *harness) nextWith(producer qlm.PrivKey, txs []Tx, claims []btc.InputClaim) *Block {
	h.t.Helper()
	if err := h.ix.Sync(context.Background()); err != nil {
		h.t.Fatal(err)
	}
	target := max(h.s.BTCHeight, min(h.ix.Final(), h.s.BTCHeight+h.s.Params.MaxBTCBlocksPerBlock))
	var last []Vote
	if len(h.blocks) > 1 {
		last = h.blocks[len(h.blocks)-1].Votes
	}
	b, _, err := h.s.Build(Proposal{Time: h.s.Time + 60, Producer: producer.PubKey(), BTCHeight: target, Txs: txs, Claims: claims,
		LastCommit: last, Joins: h.joins}, h.ix, false)
	h.joins = nil
	if err != nil {
		h.t.Fatal(err)
	}
	b.Sign(producer)
	n, err := h.s.Apply(b, h.ix)
	if err != nil {
		h.t.Fatalf("own block rejected: %v", err)
	}
	h.s = n
	h.blocks = append(h.blocks, b)
	h.checkInvariant()
	return b
}

func (h *harness) checkInvariant() {
	h.t.Helper()
	s := h.s
	if s.Supply != s.Totals.Minted-s.Totals.Fees-s.Totals.Slashed-s.Totals.Destroyed {
		h.t.Fatalf("supply %d != minted %d - fees %d - slashed %d - destroyed %d", s.Supply, s.Totals.Minted, s.Totals.Fees, s.Totals.Slashed, s.Totals.Destroyed)
	}
	if len(h.blocks) > 1 {
		hd := h.blocks[len(h.blocks)-1].Header
		if hd.Pot+hd.Minted != hd.ClaimsPaid+hd.Rebates+hd.Validators+hd.PotDestroyed+hd.Carry {
			h.t.Fatalf("pot %d + minted %d not fully accounted for: %+v", hd.Pot, hd.Minted, hd)
		}
		if hd.ClaimsPaid > hd.Minted || hd.Rebates > hd.Fees/2 {
			h.t.Fatalf("a queue was paid over its ceiling: %+v", hd)
		}
	}
}

// claim pays a Bitcoin fee naming key and mines it deep enough to mint.
func (h *harness) claim(fee int64, key qlm.PubKey) {
	h.t.Helper()
	if _, err := h.btc.Pay(fee, &key); err != nil {
		h.t.Fatal(err)
	}
	h.btc.Mine(int(h.s.Params.ClaimDepth))
}

func (h *harness) owner(op OutPoint) (qlm.PubKey, bool) {
	u, ok := h.s.UTXOs[op]
	if !ok {
		return qlm.PubKey{}, false
	}
	return u.Key, true
}

func (h *harness) outputsOf(k qlm.PubKey) (ops []OutPoint, total qlm.Amount) {
	for op, u := range h.s.UTXOs {
		if u.Key == k {
			ops = append(ops, op)
			total += h.s.Value(u)
		}
	}
	sortOutPoints(ops)
	return
}

func TestClaimMintsFeeUpToCap(t *testing.T) {
	h := started(t)
	alice := qlm.NewPrivKey()
	h.claim(2000, alice.PubKey()) // well below 1,000 sat/vB × size: not capped
	var mints []Mint
	for i := 0; i < 3 && len(mints) == 0; i++ {
		mints = h.next(h.boot).Mints
	}
	if len(mints) != 1 || mints[0].Amount != 2000 {
		t.Fatalf("mints: %+v", mints)
	}
	if _, bal := h.outputsOf(alice.PubKey()); bal != 2000 {
		t.Fatalf("alice has %d pangs, want 2000", bal)
	}

	// Overpaying is permitted, not rewarded.
	bob := qlm.NewPrivKey()
	h.claim(10_000_000, bob.PubKey())
	mints = nil
	for i := 0; i < 3 && len(mints) == 0; i++ {
		mints = h.next(h.boot).Mints
	}
	m := mints[0]
	if m.Reference != 1_000_000 || m.Amount != m.Cap || m.Cap != qlm.Amount(m.Claim.VSize*1000) {
		t.Fatalf("expected the cap at 10 sat/vB × %d vB, got %+v", m.Claim.VSize, m)
	}
}

func TestThePioneerIsTheFirstClaimant(t *testing.T) {
	m := btc.NewMock(30, 1000)
	db, _ := store.Open("")
	p := DefaultParams()
	p.ChainID, p.ClaimDepth, p.BTCStartHeight, p.AnchorAfter = "qualm-test", 3, 28, 0
	ix, err := btc.NewIndex(m, db, 0, p.ClaimDepth)
	if err != nil {
		t.Fatal(err)
	}
	s, _ := Genesis(p)
	sync := func() {
		if err := ix.Sync(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	// No claim yet: no pioneer, nobody votes, no block can be made.
	sync()
	if s.WithPioneer(ix).Proposer() != (qlm.PubKey{}) {
		t.Fatal("a proposer before anyone claimed")
	}
	if _, total := s.WithPioneer(ix).Weights(); total != 0 {
		t.Fatal("votes before anyone claimed")
	}
	first, second := qlm.NewPrivKey().PubKey(), qlm.NewPrivKey().PubKey()
	m.Pay(500, &first)
	m.Pay(9000, &second) // bigger, same block, but second in Bitcoin order
	m.Mine(1)
	sync()
	if s.WithPioneer(ix).Proposer() != (qlm.PubKey{}) {
		t.Fatal("a pioneer before the claim was final")
	}
	m.Mine(int(p.ClaimDepth))
	sync()
	if got := s.WithPioneer(ix).Proposer(); got != first {
		t.Fatal("the pioneer is not the first claimant")
	}
}

func mature(h *harness) {
	for i := 0; i < 4; i++ {
		h.next(h.boot)
	}
}

func TestTransferDecaysRebatesAndDestroysFee(t *testing.T) {
	h := newHarness(t)
	alice, bob := qlm.NewPrivKey(), qlm.NewPrivKey()
	h.claim(10_000, alice.PubKey())
	h.claim(10_000, alice.PubKey())
	mature(h)
	// Let a week pass so the pot is not trivial.
	for i := 0; i < 50; i++ {
		h.next(h.boot)
	}
	ops, bal := h.outputsOf(alice.PubKey())
	if bal >= 20_000 || bal < 19_990 {
		t.Fatalf("alice balance %d: expected a little decay", bal)
	}
	tx := Tx{RebateTo: alice.PubKey(), Outputs: []Output{{Value: bal - 400, Key: bob.PubKey()}}}
	for _, op := range ops {
		tx.Inputs = append(tx.Inputs, Input{Prev: op})
	}
	tx.Sign(alice, h.owner)
	b := h.next(h.boot, tx)
	if len(b.Txs) != 1 {
		t.Fatal("transaction not included")
	}
	hd := b.Header
	if hd.Fees < 400 {
		t.Fatalf("fee %d", hd.Fees)
	}
	if hd.Rebates > hd.Fees/2 || hd.Rebates != min(hd.Fees/2, hd.Pot) {
		t.Fatalf("rebate %d for fee %d and pot %d", hd.Rebates, hd.Fees, hd.Pot)
	}
	// Nothing is staked, so the validators' queue is empty and the rest of
	// the pot is destroyed.
	if hd.Validators != 0 || hd.PotDestroyed != hd.Pot+hd.Minted-hd.ClaimsPaid-hd.Rebates {
		t.Fatalf("validators %d, destroyed %d", hd.Validators, hd.PotDestroyed)
	}
	if _, got := h.outputsOf(bob.PubKey()); got != bal-400 {
		t.Fatalf("bob has %d", got)
	}
}

func TestWashTradingLosesAtLeastATenthOfTheFee(t *testing.T) {
	h := newHarness(t)
	// The producer is the bootstrap key here and trades with itself.
	h.claim(100_000, h.boot.PubKey())
	mature(h)
	for i := 0; i < 20; i++ {
		h.next(h.boot)
	}
	for round := 0; round < 5; round++ {
		ops, before := h.outputsOf(h.boot.PubKey())
		fee := qlm.Amount(1000 * (round + 1))
		tx := Tx{RebateTo: h.boot.PubKey(), Outputs: []Output{{Value: before - fee, Key: h.boot.PubKey()}}}
		for _, op := range ops {
			tx.Inputs = append(tx.Inputs, Input{Prev: op})
		}
		tx.Sign(h.boot, h.owner)
		// Counterfactual: the same block without the trade.
		quiet, _, err := h.s.Build(Proposal{Time: h.s.Time + 60, Producer: h.boot.PubKey(), BTCHeight: h.s.BTCHeight, Txs: nil, Claims: nil}, h.ix, true)
		if err != nil {
			t.Fatal(err)
		}
		b := h.next(h.boot, tx)
		_, after := h.outputsOf(h.boot.PubKey())
		// After the trade the producer holds (before decayed) − fee + rebate +
		// any validator payment. Without it, (before decayed) + the quiet
		// block's validator payment.
		withTrade := after
		withoutTrade := after + b.Header.Fees - b.Header.Rebates - b.Header.Validators + quiet.Header.Validators
		if loss := withoutTrade - withTrade; loss < b.Header.Fees/10 {
			t.Fatalf("round %d: wash trade lost only %d on a fee of %d", round, loss, b.Header.Fees)
		}
	}
}

func TestValidatorRejectsTamperedBlocks(t *testing.T) {
	h := started(t)
	alice := qlm.NewPrivKey()
	h.claim(5000, alice.PubKey())
	if err := h.ix.Sync(context.Background()); err != nil {
		t.Fatal(err)
	}
	target := max(h.s.BTCHeight, min(h.ix.Final(), h.s.BTCHeight+h.s.Params.MaxBTCBlocksPerBlock))
	b, _, err := h.s.Build(Proposal{Time: h.s.Time + 60, Producer: h.boot.PubKey(), BTCHeight: target, Txs: nil, Claims: nil}, h.ix, false)
	if err != nil || len(b.Mints) != 1 {
		t.Fatalf("setup: %v %d", err, len(b.Mints))
	}

	skip := *b
	skip.Mints = nil
	skip.Header.Minted = 0
	skip.Header.BodyRoot = skip.BodyRoot()
	skip.Sign(h.boot)
	if _, err := h.s.Apply(&skip, h.ix); err == nil {
		t.Fatal("accepted a block that skips an in-transaction claim")
	}

	greedy := *b
	greedy.Settlement = []Output{{Value: 1_000_000, Key: h.boot.PubKey()}}
	greedy.Header.BodyRoot = greedy.BodyRoot()
	greedy.Sign(h.boot)
	if _, err := h.s.Apply(&greedy, h.ix); err == nil {
		t.Fatal("accepted a block that pays its producer more than the pot")
	}

	unsigned := *b
	if _, err := h.s.Apply(&unsigned, h.ix); err == nil {
		t.Fatal("accepted an unsigned block")
	}

	b.Sign(qlm.NewPrivKey())
	if _, err := h.s.Apply(b, h.ix); err == nil {
		t.Fatal("accepted a block signed by a stranger")
	}
}

func TestDustIsRemovedIntoThePot(t *testing.T) {
	h := newHarness(t)
	alice := qlm.NewPrivKey()
	h.claim(3000, alice.PubKey())
	mature(h)
	ops, bal := h.outputsOf(alice.PubKey())
	// Send one pang to bob; it decays to zero in the next block.
	bob := qlm.NewPrivKey().PubKey()
	tx := Tx{RebateTo: alice.PubKey(), Inputs: []Input{{Prev: ops[0]}},
		Outputs: []Output{{Value: 1, Key: bob}, {Value: bal - 100, Key: alice.PubKey()}}}
	tx.Sign(alice, h.owner)
	h.next(h.boot, tx)
	if _, got := h.outputsOf(bob); got != 1 {
		t.Fatalf("bob should hold one pang for one block, has %d", got)
	}
	h.next(h.boot)
	if ops, _ := h.outputsOf(bob); len(ops) != 0 {
		t.Fatal("dust output survived")
	}
}

func TestStakeTakesOverFromThePioneer(t *testing.T) {
	h := newHarness(t)
	val := qlm.NewPrivKey()
	h.claim(50_000, val.PubKey())
	mature(h)
	ops, bal := h.outputsOf(val.PubKey())
	tx := Tx{RebateTo: val.PubKey(), Inputs: []Input{{Prev: ops[0]}},
		Outputs: []Output{{Value: bal - 100, Key: val.PubKey(), Kind: Stake}}}
	tx.Sign(val, h.owner)
	h.next(h.boot, tx)
	// Stake alone does not count: a wallet with no node behind it must not
	// take the chain's votes. The pioneer carries on.
	if p := h.s.Proposer(); p != h.boot.PubKey() || len(h.s.Validators()) != 0 {
		t.Fatal("stake counted before its key joined")
	}
	for i := 0; i < 3; i++ {
		h.next(h.boot)
	}
	h.join(val)
	h.next(h.boot)
	if p := h.s.Proposer(); p != val.PubKey() {
		t.Fatal("the only joined staker should propose")
	}
	// The pioneer can no longer produce.
	b, _, err := h.s.Build(Proposal{Time: h.s.Time + 60, Producer: h.boot.PubKey(), BTCHeight: h.s.BTCHeight, Txs: nil, Claims: nil}, h.ix, true)
	if err != nil {
		t.Fatal(err)
	}
	b.Sign(h.boot)
	if _, err := h.s.Apply(b, h.ix); err == nil {
		t.Fatal("bootstrap key produced after stake existed")
	}
	// The staker produces, and is paid the pot, from which its own stake's
	// decay is also drawn.
	h.next(val)
	if len(h.s.Validators()) != 1 {
		t.Fatal("validator set")
	}
}

func TestDoubleSpendAndBadSignatureRejected(t *testing.T) {
	h := newHarness(t)
	alice, mallory := qlm.NewPrivKey(), qlm.NewPrivKey()
	h.claim(5000, alice.PubKey())
	mature(h)
	ops, bal := h.outputsOf(alice.PubKey())
	steal := Tx{RebateTo: mallory.PubKey(), Inputs: []Input{{Prev: ops[0]}},
		Outputs: []Output{{Value: bal - 10, Key: mallory.PubKey()}}}
	steal.Inputs[0].Sig = mallory.Sign(steal.ID())
	if _, _, err := h.s.Build(Proposal{Time: h.s.Time + 60, Producer: h.boot.PubKey(), BTCHeight: h.s.BTCHeight, Txs: []Tx{steal}, Claims: nil}, h.ix, true); err == nil {
		t.Fatal("accepted a forged signature")
	}
	pay := func(to qlm.PubKey) Tx {
		tx := Tx{RebateTo: alice.PubKey(), Inputs: []Input{{Prev: ops[0]}}, Outputs: []Output{{Value: bal - 10, Key: to}}}
		tx.Sign(alice, h.owner)
		return tx
	}
	b := h.next(h.boot, pay(mallory.PubKey()), pay(qlm.NewPrivKey().PubKey()))
	if len(b.Txs) != 1 {
		t.Fatalf("double spend: %d txs included", len(b.Txs))
	}
	tooMuch := Tx{RebateTo: alice.PubKey(), Inputs: []Input{{Prev: ops[0]}}, Outputs: []Output{{Value: bal, Key: alice.PubKey()}}}
	tooMuch.Sign(alice, h.owner)
	if _, _, err := h.s.Build(Proposal{Time: h.s.Time + 60, Producer: h.boot.PubKey(), BTCHeight: h.s.BTCHeight, Txs: []Tx{tooMuch}, Claims: nil}, h.ix, true); err == nil {
		t.Fatal("accepted a spend of an already-spent output")
	}
}

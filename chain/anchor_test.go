package chain

import (
	"strings"
	"testing"

	"github.com/btcsuite/btcd/chaincfg/chainhash"

	"github.com/nobodyallegedly/qualm/btc"
	"github.com/nobodyallegedly/qualm/qlm"
)

// TestIssuanceIsForwardOnly: fees in Bitcoin blocks at or before the anchor
// mint nothing, by either path; fees after it mint at face value.
func TestIssuanceIsForwardOnly(t *testing.T) {
	h := newHarness(t)
	alice, bob, carol := qlm.NewPrivKey(), qlm.NewPrivKey(), qlm.NewPrivKey()
	ak := alice.PubKey()
	oldPay, err := h.btc.Pay(50_000, &ak)
	if err != nil {
		t.Fatal(err)
	}
	k := newP2WPKH()
	old := h.spend(40_000, []btcKey{k}, []int64{1_000_000})

	// Re-anchor genesis at the newest final block: everything so far is
	// before it.
	tip, _ := h.btc.TipHeight(t.Context())
	p := h.s.Params
	p.BTCStartHeight = tip - p.ClaimDepth + 1
	hdr, _ := h.btc.Header(t.Context(), p.BTCStartHeight)
	p.BTCAnchor = hdr.BlockHash()
	h.s, _ = Genesis(p)
	if b, _, ok := h.btc.Locate(old.TxHash()); !ok || b.Height > p.BTCStartHeight {
		t.Fatal("setup: old transaction is not before the anchor")
	}
	// The old pioneer's claim is before the anchor too: boot claims again.
	bk := h.boot.PubKey()
	if _, err := h.btc.Pay(1, &bk); err != nil {
		t.Fatal(err)
	}
	h.btc.Mine(int(p.ClaimDepth))

	k2 := newP2WPKH()
	fresh := h.spend(40_000, []btcKey{k2}, []int64{1_000_000})
	for i := 0; i < 4; i++ {
		h.next(h.boot)
	}
	if _, ok := h.s.Claimed[oldPay]; ok {
		t.Fatal("an OP_RETURN claim from before the anchor was minted")
	}
	_, err = h.s.CheckClaim(ptr(h.inputClaim(old.TxHash(), 0, k, bob.PubKey())), h.ix)
	if err == nil || !strings.Contains(err.Error(), "forward only") {
		t.Fatalf("claim before the anchor: %v", err)
	}
	c := h.inputClaim(fresh.TxHash(), 0, k2, carol.PubKey())
	b := h.nextWith(h.boot, nil, []btc.InputClaim{c})
	// Face value: the whole (capped) fee of a one-input transaction.
	if len(b.InputMints) != 1 || b.InputMints[0].Amount != min(40_000, b.InputMints[0].Cap) || b.InputMints[0].Amount == 0 {
		t.Fatalf("claim after the anchor: %+v", b.InputMints)
	}
	if b.Header.Minted != b.InputMints[0].Amount {
		t.Fatalf("minted %d, claim %d", b.Header.Minted, b.InputMints[0].Amount)
	}
}

// TestAnchorMustMatch: the first block is refused on a Bitcoin chain that
// does not have the anchor genesis commits to.
func TestAnchorMustMatch(t *testing.T) {
	h := newHarness(t)
	p := h.s.Params
	p.BTCAnchor = chainhash.Hash{1}
	h.s, _ = Genesis(p)
	_ = h.ix.Sync(t.Context())
	if _, _, err := h.s.Build(Proposal{Time: h.s.Time + 60, Producer: h.boot.PubKey(), BTCHeight: h.s.BTCHeight}, h.ix, true); err == nil || !strings.Contains(err.Error(), "anchored") {
		t.Fatalf("wrong anchor accepted: %v", err)
	}
	hdr, _ := h.btc.Header(t.Context(), p.BTCStartHeight)
	p.BTCAnchor = hdr.BlockHash()
	h.s, _ = Genesis(p)
	h.next(h.boot)
}

func ptr[T any](v T) *T { return &v }

// TestRecentAnchor: genesis may anchor to a block with only a few
// confirmations, so nothing paid in the hours before launch is claimable.
// No block can be made until someone's claim after the anchor is final; that
// claimant makes the first block.
func TestRecentAnchor(t *testing.T) {
	h := newHarness(t)
	tip, _ := h.btc.TipHeight(t.Context())
	p := h.s.Params
	p.BTCStartHeight = tip - 1 // two confirmations, well short of claim depth
	hdr, _ := h.btc.Header(t.Context(), p.BTCStartHeight)
	p.BTCAnchor = hdr.BlockHash()
	h.s, _ = Genesis(p)
	_ = h.ix.Sync(t.Context())
	if p.BTCStartHeight <= h.ix.Final() {
		t.Fatal("setup: anchor is already final")
	}
	if b, _, err := h.s.Build(Proposal{Time: h.s.Time + 60, Producer: h.boot.PubKey(), BTCHeight: h.s.BTCHeight}, h.ix, false); err == nil {
		b.Sign(h.boot)
		if _, err := h.s.Apply(b, h.ix); err == nil {
			t.Fatal("a block was made before anyone claimed after the anchor")
		}
	}
	alice := qlm.NewPrivKey()
	h.claim(5_000, alice.PubKey())
	for i := 0; i < 6; i++ {
		h.next(alice)
	}
	if _, bal := h.outputsOf(alice.PubKey()); bal < 4_900 {
		t.Fatalf("the first claimant after a recent anchor has %d pangs", bal)
	}
}

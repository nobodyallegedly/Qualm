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
	h := newHarness(t, 0, qlm.PubKey{})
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
	h := newHarness(t, 0, qlm.PubKey{})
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

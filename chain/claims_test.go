package chain

import (
	"strings"
	"testing"

	"github.com/btcsuite/btcd/btcec/v2"
	"github.com/btcsuite/btcd/btcutil"
	"github.com/btcsuite/btcd/txscript"
	"github.com/btcsuite/btcd/wire"

	"github.com/nobodyallegedly/qualm/btc"
	"github.com/nobodyallegedly/qualm/qlm"
)

type btcKey struct {
	priv   *btcec.PrivateKey
	script []byte
}

func newP2WPKH() btcKey {
	k, _ := btcec.NewPrivateKey()
	s, _ := txscript.NewScriptBuilder().AddOp(txscript.OP_0).AddData(btcutil.Hash160(k.PubKey().SerializeCompressed())).Script()
	return btcKey{k, s}
}

func newP2TR() btcKey {
	k, _ := btcec.NewPrivateKey()
	s, _ := txscript.PayToTaprootScript(txscript.ComputeTaprootKeyNoScript(k.PubKey()))
	return btcKey{k, s}
}

// spend funds the keys with the given values, then spends them all in one
// Bitcoin transaction paying fee, buried deep enough to claim.
func (h *harness) spend(fee int64, keys []btcKey, values []int64) *wire.MsgTx {
	h.t.Helper()
	var ops []wire.OutPoint
	for i, k := range keys {
		op, err := h.btc.Fund(k.script, values[i])
		if err != nil {
			h.t.Fatal(err)
		}
		ops = append(ops, op)
	}
	h.btc.Mine(1)
	id, err := h.btc.SpendFrom(ops, fee)
	if err != nil {
		h.t.Fatal(err)
	}
	h.btc.Mine(int(h.s.Params.ClaimDepth))
	b, i, _ := h.btc.Locate(id)
	return b.Txs[i]
}

func (h *harness) inputClaim(txid [32]byte, input uint32, k btcKey, to qlm.PubKey) btc.InputClaim {
	h.t.Helper()
	c, challenge, err := h.btc.ProveInput(txid, input, to)
	if err != nil {
		h.t.Fatal(err)
	}
	c.Signature, err = btc.SignBIP322(k.priv, challenge, btc.ClaimMessage(h.s.Genesis, txid, input, to))
	if err != nil {
		h.t.Fatal(err)
	}
	return *c
}

func TestAfterTheFactClaimsSplitTheFeeByInputValue(t *testing.T) {
	h := newHarness(t, 0, qlm.PubKey{})
	a, b := newP2WPKH(), newP2TR()
	tx := h.spend(3000, []btcKey{a, b}, []int64{100_000, 300_000})
	txid := tx.TxHash()
	mature(h)
	for h.s.BTCHeight < h.ix.Final() {
		h.next(h.boot)
	}
	alice, bob := qlm.NewPrivKey().PubKey(), qlm.NewPrivKey().PubKey()
	ca := h.inputClaim(txid, 0, a, alice)
	cb := h.inputClaim(txid, 1, b, bob)
	blk := h.nextWith(h.boot, nil, []btc.InputClaim{ca, cb})
	if len(blk.InputMints) != 2 {
		t.Fatalf("minted %d claims", len(blk.InputMints))
	}
	// 3,000 sats is under the cap, split 1:3.
	if blk.InputMints[0].Amount != 750 || blk.InputMints[1].Amount != 2250 {
		t.Fatalf("shares: %d and %d", blk.InputMints[0].Amount, blk.InputMints[1].Amount)
	}
	if _, bal := h.outputsOf(bob); bal != 2250 {
		t.Fatalf("bob has %d", bal)
	}
	// Each input once.
	if _, _, err := h.s.Build(Proposal{Time: h.s.Time + 60, Producer: h.boot.PubKey(), BTCHeight: h.s.BTCHeight, Claims: []btc.InputClaim{ca}}, h.ix, true); err == nil {
		t.Fatal("an input was claimed twice")
	}
}

func TestClaimsMustBeSignedByTheInputsOwner(t *testing.T) {
	h := newHarness(t, 0, qlm.PubKey{})
	a, b := newP2WPKH(), newP2WPKH()
	tx := h.spend(3000, []btcKey{a, b}, []int64{100_000, 100_000})
	mature(h)
	for h.s.BTCHeight < h.ix.Final() {
		h.next(h.boot)
	}
	thief := qlm.NewPrivKey().PubKey()
	try := func(c btc.InputClaim, why string) {
		t.Helper()
		if _, _, err := h.s.Build(Proposal{Time: h.s.Time + 60, Producer: h.boot.PubKey(), BTCHeight: h.s.BTCHeight, Claims: []btc.InputClaim{c}}, h.ix, true); err == nil {
			t.Fatalf("accepted %s", why)
		}
	}
	// b signs for a's input.
	c := h.inputClaim(tx.TxHash(), 0, b, thief)
	try(c, "a signature by another input's key")
	// A valid claim redirected to another key.
	c = h.inputClaim(tx.TxHash(), 0, a, qlm.NewPrivKey().PubKey())
	c.Key = thief
	try(c, "a claim whose key was changed after signing")
	// A valid signature for the same claim on another Qualm network.
	c = h.inputClaim(tx.TxHash(), 0, a, thief)
	other := h.s.Genesis
	other[0] ^= 1
	c.Signature, _ = btc.SignBIP322(a.priv, a.script, btc.ClaimMessage(other, tx.TxHash(), 0, thief))
	try(c, "a claim signed for another Qualm network")
	// A parent with a forged value.
	c = h.inputClaim(tx.TxHash(), 0, a, thief)
	c.Parents = c.Parents[1:]
	try(c, "a claim missing a parent")
	c = h.inputClaim(tx.TxHash(), 0, a, thief)
	c.Parents = append(c.Parents, c.Parents[0])
	try(c, "a claim carrying a parent twice")
	// Not yet deep enough.
	shallow := newP2WPKH()
	op, _ := h.btc.Fund(shallow.script, 50_000)
	h.btc.Mine(1)
	id, _ := h.btc.SpendFrom([]wire.OutPoint{op}, 1000)
	h.btc.Mine(int(h.s.Params.ClaimDepth) - 2)
	h.next(h.boot)
	try(h.inputClaim(id, 0, shallow, thief), "a claim on a transaction less than ClaimDepth deep")
}

func TestOpReturnClaimsTakePrecedence(t *testing.T) {
	h := newHarness(t, 0, qlm.PubKey{})
	key := qlm.NewPrivKey().PubKey()
	id2, _ := h.btc.Pay(2000, &key)
	h.btc.Mine(int(h.s.Params.ClaimDepth))
	mature(h)
	for h.s.BTCHeight < h.ix.Final() {
		h.next(h.boot)
	}
	c, _, err := h.btc.ProveInput(id2, 0, qlm.NewPrivKey().PubKey())
	if err != nil {
		t.Fatal(err)
	}
	c.Signature = "smpAA=="
	_, err = h.s.CheckClaim(c, h.ix)
	if err == nil || !strings.Contains(err.Error(), "precedence") {
		t.Fatalf("an after-the-fact claim on a transaction with an OP_RETURN claim: %v", err)
	}
}

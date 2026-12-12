package btc

import (
	"bytes"
	"context"
	"crypto/sha256"
	"os"
	"testing"

	"github.com/btcsuite/btcd/wire"

	"github.com/nobodyallegedly/qualm/qlm"
	"github.com/nobodyallegedly/qualm/store"
)

type headers map[int64]wire.BlockHeader

func (h headers) HeaderAt(x int64) (wire.BlockHeader, error) { return h[x], nil }

func TestMerkleProofsAndCoinbaseDepth(t *testing.T) {
	m := NewMock(3, 5)
	k := qlm.NewPrivKey().PubKey()
	for i := 0; i < 4; i++ {
		if _, err := m.Pay(int64(1000+i), &k); err != nil {
			t.Fatal(err)
		}
	}
	m.Mine(1)
	b, _ := m.Block(context.Background(), 4)
	if len(b.Txs) < 5 { // coinbase + 4, plus background if coins remain
		t.Fatalf("txs: %d", len(b.Txs))
	}
	hs := headers{4: b.Header}
	cb := Prove(b, 0)
	for i := 1; i < len(b.Txs); i++ {
		p := Prove(b, i)
		tx, err := p.Verify(hs, cb)
		if err != nil || tx.TxHash() != b.Txs[i].TxHash() {
			t.Fatalf("tx %d: %v", i, err)
		}
		bad := p
		bad.Index ^= 1
		// An odd last leaf is paired with itself, so its position is
		// ambiguous; that proves nothing new, so it is not tested.
		if _, err := bad.Verify(hs, cb); err == nil && p.Branch[0] != b.Txs[i].TxHash() {
			t.Fatal("accepted a proof at the wrong index")
		}
		short := p
		short.Branch = p.Branch[1:]
		if _, err := short.Verify(hs, cb); err == nil {
			t.Fatal("accepted a proof shorter than the tree's depth")
		}
	}
}

func TestMedianFeeRateIsByVirtualBytes(t *testing.T) {
	// Three transactions: a big cheap one and two small dear ones. Most bytes
	// paid the cheap rate, so the median is the cheap rate.
	m := NewMock(1, 0)
	k := qlm.NewPrivKey().PubKey()
	if _, err := m.PayPadded(2000, &k, 60); err != nil { // ~2,000 vB at ~1 sat/vB
		t.Fatal(err)
	}
	m.Mine(1)
	for i := 0; i < 2; i++ {
		if _, err := m.Pay(50_000, nil); err != nil { // ~140 vB at ~350 sat/vB
			t.Fatal(err)
		}
	}
	m.Mine(1)
	// Put all three in one block's accounting.
	b1, _ := m.Block(context.Background(), 2)
	b2, _ := m.Block(context.Background(), 3)
	merged := &Block{Txs: append(append([]*wire.MsgTx{}, b1.Txs...), b2.Txs[1:]...),
		PrevOutValues: append(append([][]int64{}, b1.PrevOutValues...), b2.PrevOutValues[1:]...)}
	r, ok, err := MedianFeeRate(merged)
	if err != nil || !ok {
		t.Fatal(err)
	}
	if r > 2000 {
		t.Fatalf("median %d sat/kvB: should be the big cheap transaction's rate", r)
	}
	if _, ok, _ := MedianFeeRate(&Block{Txs: b1.Txs[:1], PrevOutValues: [][]int64{nil}}); ok {
		t.Fatal("a coinbase-only block must be skipped")
	}
}

func TestReferenceRateIsLowerMedian(t *testing.T) {
	if r := ReferenceRate([]int64{5, 1, 9, 7}); r != 5 {
		t.Fatalf("got %d", r)
	}
	if ReferenceRate(nil) != 0 {
		t.Fatal("empty window")
	}
}

func TestClaimScriptRoundTrip(t *testing.T) {
	k := qlm.NewPrivKey().PubKey()
	tx := wire.NewMsgTx(2)
	tx.AddTxOut(wire.NewTxOut(0, []byte{0x6a, 0x03, 'Q', 'L', 'X'}))
	tx.AddTxOut(wire.NewTxOut(0, ClaimScript(k)))
	got, ok := ClaimKey(tx)
	if !ok || got != k {
		t.Fatal("claim key not found")
	}
}

func TestIndexPersistsAndWaitsForDepth(t *testing.T) {
	m := NewMock(10, 5)
	db, _ := store.Open(t.TempDir() + "/x.db")
	ix, _ := NewIndex(m, db, 0, 100)
	if err := ix.Sync(context.Background()); err != nil {
		t.Fatal(err)
	}
	if ix.Final() != -1 {
		t.Fatalf("scanned blocks with fewer than 100 confirmations: final %d", ix.Final())
	}
	k := qlm.NewPrivKey().PubKey()
	id, _ := m.Pay(1234, &k)
	m.Mine(100)
	if err := ix.Sync(context.Background()); err != nil {
		t.Fatal(err)
	}
	f, ok := ix.FindClaim(id)
	if !ok || f.Fee != 1234 || f.Key != k {
		t.Fatalf("claim: %+v %v", f, ok)
	}
}

func TestIndexReloadsFromDisk(t *testing.T) {
	m := NewMock(10, 5)
	path := t.TempDir() + "/x.db"
	db, _ := store.Open(path)
	k := qlm.NewPrivKey().PubKey()
	id, _ := m.Pay(1234, &k)
	m.Mine(5)
	ix, _ := NewIndex(m, db, 0, 3)
	if err := ix.Sync(context.Background()); err != nil {
		t.Fatal(err)
	}
	final := ix.Final()
	db.Close()
	db, _ = store.Open(path)
	defer db.Close()
	ix2, _ := NewIndex(m, db, 0, 3)
	if ix2.Final() != final {
		t.Fatalf("reloaded final %d, want %d", ix2.Final(), final)
	}
	if _, ok := ix2.FindClaim(id); !ok {
		t.Fatal("claim lost on reload")
	}
}

func TestParseBTC(t *testing.T) {
	for s, want := range map[string]int64{"0.00000001": 1, "1": 100_000_000, "21.5": 2_150_000_000, "0.1": 10_000_000} {
		if got, err := ParseBTC(s); err != nil || got != want {
			t.Fatalf("%s: %d %v", s, got, err)
		}
	}
}

func TestHistoryCoversHeightsBeforeTheIndex(t *testing.T) {
	m := NewMock(40, 7)
	var buf bytes.Buffer
	if err := BuildHistory(t.Context(), m, 30, &buf, nil); err != nil {
		t.Fatal(err)
	}
	path := t.TempDir() + "/h.bin"
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadHistory(path, qlm.Hash{}); err == nil {
		t.Fatal("accepted a history file with the wrong hash")
	}
	hist, err := LoadHistory(path, qlm.Hash(sha256.Sum256(buf.Bytes())))
	if err != nil {
		t.Fatal(err)
	}
	db, _ := store.Open("")
	ix, _ := NewIndex(m, db, 30, 3)
	ix.History = hist
	if err := ix.Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	// A transaction at height 20 is capped by medians from the history.
	if r := ix.ReferenceRate(20); r != 7000 {
		t.Fatalf("reference rate from history: %d", r)
	}
	if _, err := ix.HeaderAt(5); err != nil {
		t.Fatal("no header before the index start:", err)
	}
	if w, ok := ix.WeightAt(5); !ok || w <= 0 {
		t.Fatal("no weight from history")
	}
}

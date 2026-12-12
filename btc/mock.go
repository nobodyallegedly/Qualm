package btc

import (
	"context"
	"encoding/binary"
	"fmt"
	"sync"
	"time"

	"github.com/btcsuite/btcd/blockchain"
	"github.com/btcsuite/btcd/btcutil"
	"github.com/btcsuite/btcd/chaincfg/chainhash"
	"github.com/btcsuite/btcd/wire"

	"github.com/nobodyallegedly/qualm/qlm"
)

// Mock is an in-memory Bitcoin chain made of real, serialisable transactions
// that spend real parents. Signatures and proof of work are not checked by
// anything in Qualm (validators trust their own bitcoind for those), so the
// mock leaves them out.
type Mock struct {
	mu      sync.Mutex
	blocks  []*Block
	mempool []mockTx
	coins   []mockCoin // spendable outputs of earlier mock transactions
	// Background fee rate (sat/vB) for the filler transactions mined in every
	// block, so the reference rate is not zero.
	BackgroundRate int64
	nonce          uint32
	start          int64 // genesis timestamp
}

type mockTx struct {
	tx   *wire.MsgTx
	prev []int64
}

type mockCoin struct {
	op    wire.OutPoint
	value int64
}

var mockPayScript = []byte{0x00, 0x14, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20}

// NewMock creates a chain with a genesis block and mines n more empty-ish
// blocks of background traffic.
func NewMock(n int, backgroundRate int64) *Mock {
	m := &Mock{BackgroundRate: backgroundRate, start: time.Now().Unix() - int64(n)*600}
	m.mine(false)
	for i := 0; i < n; i++ {
		m.mine(true)
	}
	return m
}

func (m *Mock) TipHeight(context.Context) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return int64(len(m.blocks) - 1), nil
}

func (m *Mock) Block(_ context.Context, h int64) (*Block, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if h < 0 || h >= int64(len(m.blocks)) {
		return nil, fmt.Errorf("mock bitcoin: no block at height %d", h)
	}
	return m.blocks[h], nil
}

// Header implements Source.
func (m *Mock) Header(ctx context.Context, h int64) (wire.BlockHeader, error) {
	b, err := m.Block(ctx, h)
	if err != nil {
		return wire.BlockHeader{}, err
	}
	return b.Header, nil
}

// Fund queues a transaction paying value to script and returns the outpoint.
func (m *Mock) Fund(script []byte, value int64) (wire.OutPoint, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	id, err := m.pay(1000, nil, 0)
	if err != nil {
		return wire.OutPoint{}, err
	}
	t := &m.mempool[len(m.mempool)-1]
	change := t.tx.TxOut[len(t.tx.TxOut)-1]
	if change.Value < value+1000 {
		return wire.OutPoint{}, fmt.Errorf("mock bitcoin: no coin large enough to fund %d sats", value)
	}
	change.Value -= value
	t.tx.AddTxOut(wire.NewTxOut(value, script))
	id = t.tx.TxHash()
	return *wire.NewOutPoint(&id, uint32(len(t.tx.TxOut)-1)), nil
}

// SpendFrom queues a transaction spending the given mined outputs, paying
// fee and returning the rest to a throwaway script.
func (m *Mock) SpendFrom(ops []wire.OutPoint, fee int64) (chainhash.Hash, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	tx := wire.NewMsgTx(2)
	var prev []int64
	var in int64
	for _, op := range ops {
		found := -1
		for i, c := range m.coins {
			if c.op == op {
				found = i
				break
			}
		}
		if found < 0 {
			return chainhash.Hash{}, fmt.Errorf("mock bitcoin: %v is not a mined, unspent output", op)
		}
		c := m.coins[found]
		m.coins = append(m.coins[:found], m.coins[found+1:]...)
		tx.AddTxIn(wire.NewTxIn(&c.op, nil, [][]byte{make([]byte, 64)}))
		prev = append(prev, c.value)
		in += c.value
	}
	tx.AddTxOut(wire.NewTxOut(in-fee, mockPayScript))
	m.mempool = append(m.mempool, mockTx{tx, prev})
	return tx.TxHash(), nil
}

// Locate finds a mined transaction.
func (m *Mock) Locate(txid chainhash.Hash) (*Block, int, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, b := range m.blocks {
		for i, tx := range b.Txs {
			if tx.TxHash() == txid {
				return b, i, true
			}
		}
	}
	return nil, 0, false
}

// ProveInput assembles an unsigned InputClaim for a mined transaction from
// the mock chain: the transaction, its parents, and coinbase proofs.
func (m *Mock) ProveInput(txid chainhash.Hash, input uint32, key qlm.PubKey) (*InputClaim, []byte, error) {
	b, i, ok := m.Locate(txid)
	if !ok {
		return nil, nil, fmt.Errorf("mock bitcoin: %s not mined", txid)
	}
	c := &InputClaim{Tx: Prove(b, i), Coinbase: Prove(b, 0), Input: input, Key: key}
	seen := map[chainhash.Hash]bool{}
	var challenge []byte
	for j, in := range b.Txs[i].TxIn {
		pb, pi, ok := m.Locate(in.PreviousOutPoint.Hash)
		if !ok {
			return nil, nil, fmt.Errorf("mock bitcoin: parent %s not mined", in.PreviousOutPoint.Hash)
		}
		if uint32(j) == input {
			challenge = pb.Txs[pi].TxOut[in.PreviousOutPoint.Index].PkScript
		}
		if !seen[in.PreviousOutPoint.Hash] {
			seen[in.PreviousOutPoint.Hash] = true
			c.Parents = append(c.Parents, ParentProof{Prove(pb, pi), Prove(pb, 0)})
		}
	}
	return c, challenge, nil
}

// Pay queues a transaction paying fee sats. If claim is non-nil, it carries
// an OP_RETURN "QLM" <key> output. It returns the txid.
func (m *Mock) Pay(fee int64, claim *qlm.PubKey) (chainhash.Hash, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.pay(fee, claim, 0)
}

// PayPadded is Pay with extra outputs to make the transaction larger.
func (m *Mock) PayPadded(fee int64, claim *qlm.PubKey, extraOutputs int) (chainhash.Hash, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.pay(fee, claim, extraOutputs)
}

func (m *Mock) pay(fee int64, claim *qlm.PubKey, extra int) (chainhash.Hash, error) {
	// Spend the largest coin.
	best := -1
	for i, c := range m.coins {
		if best < 0 || c.value > m.coins[best].value {
			best = i
		}
	}
	if best < 0 || m.coins[best].value < fee+1000*int64(extra+1) {
		return chainhash.Hash{}, fmt.Errorf("mock bitcoin: no coin large enough to pay %d sats", fee)
	}
	c := m.coins[best]
	m.coins = append(m.coins[:best], m.coins[best+1:]...)
	tx := wire.NewMsgTx(2)
	in := wire.NewTxIn(&c.op, nil, [][]byte{make([]byte, 71), make([]byte, 33)})
	tx.AddTxIn(in)
	if claim != nil {
		tx.AddTxOut(wire.NewTxOut(0, ClaimScript(*claim)))
	}
	rest := c.value - fee
	for i := 0; i < extra; i++ {
		tx.AddTxOut(wire.NewTxOut(1000, mockPayScript))
		rest -= 1000
	}
	tx.AddTxOut(wire.NewTxOut(rest, mockPayScript))
	m.mempool = append(m.mempool, mockTx{tx, []int64{c.value}})
	return tx.TxHash(), nil
}

// Mine mines n blocks, the first containing the queued transactions.
func (m *Mock) Mine(n int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := 0; i < n; i++ {
		m.mine(true)
	}
}

func (m *Mock) mine(background bool) {
	height := int64(len(m.blocks))
	m.nonce++
	if background && m.BackgroundRate > 0 && len(m.coins) > 0 {
		// Two filler transactions at the background rate.
		for j := 0; j < 2; j++ {
			fee := m.BackgroundRate * 141 // a 1-in-2-out P2WPKH is about 141 vB
			if _, err := m.pay(fee, nil, 0); err != nil {
				break
			}
			// Correct the fee to the real vsize so the rate is exact.
			t := &m.mempool[len(m.mempool)-1]
			vs := VSize(t.tx)
			want := m.BackgroundRate * vs
			last := t.tx.TxOut[len(t.tx.TxOut)-1]
			last.Value += fee - want
		}
	}
	cb := wire.NewMsgTx(1)
	script := binary.LittleEndian.AppendUint64([]byte{0x08}, uint64(height))
	script = binary.LittleEndian.AppendUint32(script, m.nonce)
	cb.AddTxIn(wire.NewTxIn(wire.NewOutPoint(&chainhash.Hash{}, wire.MaxPrevOutIndex), script, nil))
	var fees int64
	b := &Block{Height: height, Txs: []*wire.MsgTx{cb}, PrevOutValues: [][]int64{nil}}
	for _, t := range m.mempool {
		f, _ := Fee(t.tx, t.prev)
		fees += f
		b.Txs = append(b.Txs, t.tx)
		b.PrevOutValues = append(b.PrevOutValues, t.prev)
	}
	m.mempool = nil
	cb.AddTxOut(wire.NewTxOut(50_0000_0000+fees, mockPayScript))
	var prev chainhash.Hash
	if height > 0 {
		prev = m.blocks[height-1].Hash()
	}
	// Ten minutes apart (or later, if the clock says so), the genesis placed
	// so that a new mock's tip is now.
	ts := time.Unix(m.start, 0)
	if height > 0 {
		ts = m.blocks[height-1].Header.Timestamp.Add(10 * time.Minute)
		if now := time.Now().Truncate(time.Second); now.After(ts) {
			ts = now
		}
	}
	utxs := make([]*btcutil.Tx, len(b.Txs))
	for i, tx := range b.Txs {
		utxs[i] = btcutil.NewTx(tx)
	}
	root := blockchain.CalcMerkleRoot(utxs, false)
	b.Header = wire.BlockHeader{Version: 0x20000000, PrevBlock: prev, MerkleRoot: root,
		Timestamp: ts, Bits: 0x207fffff, Nonce: m.nonce}
	m.blocks = append(m.blocks, b)
	for _, tx := range b.Txs {
		h := tx.TxHash()
		for i, o := range tx.TxOut {
			if o.Value > 0 && len(o.PkScript) > 0 && o.PkScript[0] != 0x6a {
				m.coins = append(m.coins, mockCoin{*wire.NewOutPoint(&h, uint32(i)), o.Value})
			}
		}
	}
}

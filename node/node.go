// Package node runs a Qualm validator: it follows Bitcoin, keeps the ledger,
// holds a mempool and produces blocks when it is its turn.
package node

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"sync"
	"time"

	"github.com/btcsuite/btcd/chaincfg/chainhash"

	"github.com/nobodyallegedly/qualm/btc"
	"github.com/nobodyallegedly/qualm/chain"
	"github.com/nobodyallegedly/qualm/qlm"
	"github.com/nobodyallegedly/qualm/store"
)

// MinRelayFee is the smallest fee this node accepts into its mempool. It is
// policy, not consensus.
const MinRelayFee qlm.Amount = 100

// Config configures a node.
type Config struct {
	DB *store.DB
	// HistoryFile is the btc.History file, required if the genesis names one.
	HistoryFile string
	Params      chain.Params
	BTC         btc.Source
	Key         *qlm.PrivKey  // nil for a node that only follows
	Interval    time.Duration // block interval; Params.BlockSeconds unless overridden for a devnet
	Log         *slog.Logger
}

// TxLocation says where a transaction was included.
type TxLocation struct {
	Height int64 `json:"height"`
	Index  int   `json:"index"`
}

// Node is a running validator.
type Node struct {
	cfg Config
	ix  *btc.Index
	log *slog.Logger

	mu      sync.RWMutex
	state   *chain.State
	genesis *chain.Block
	txIndex map[qlm.Hash]TxLocation
	byHash  map[qlm.Hash]int64
	mempool map[qlm.Hash]*pending
	claims  map[btc.InputRef]*pendingClaim
	seq     uint64
	notify  []chan *chain.Block
}

type pendingClaim struct {
	c    btc.InputClaim
	seq  uint64
	mint chain.InputMint
}

type pending struct {
	tx  chain.Tx
	seq uint64
	fee qlm.Amount
}

const bucketBlocks = "blocks"

// New opens a node, replaying stored blocks against the stored Bitcoin index.
func New(cfg Config) (*Node, error) {
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	if err := cfg.Params.Decay.Validate(); err != nil {
		return nil, fmt.Errorf("genesis: %w", err)
	}
	if cfg.Interval == 0 {
		cfg.Interval = time.Duration(cfg.Params.BlockSeconds) * time.Second
	}
	// Index from far enough back that the first claims have a full reference
	// window.
	start := max(0, cfg.Params.BTCStartHeight-btc.ReferenceWindow)
	ix, err := btc.NewIndex(cfg.BTC, cfg.DB, start, cfg.Params.ClaimDepth)
	if err != nil {
		return nil, err
	}
	if !cfg.Params.BTCHistory.IsZero() {
		if ix.History, err = btc.LoadHistory(cfg.HistoryFile, cfg.Params.BTCHistory); err != nil {
			return nil, fmt.Errorf("bitcoin history: %w", err)
		}
		if int64(len(ix.History.Median)) < start {
			return nil, fmt.Errorf("bitcoin history covers %d blocks; the index starts at %d", len(ix.History.Median), start)
		}
	}
	s, g := chain.Genesis(cfg.Params)
	n := &Node{cfg: cfg, ix: ix, log: cfg.Log, state: s, genesis: g,
		txIndex: map[qlm.Hash]TxLocation{}, byHash: map[qlm.Hash]int64{g.Header.Hash(): 0}, mempool: map[qlm.Hash]*pending{}, claims: map[btc.InputRef]*pendingClaim{}}
	for h := int64(1); ; h++ {
		var b chain.Block
		if err := cfg.DB.Get(bucketBlocks, store.HeightKey(h), &b); errors.Is(err, store.ErrNotFound) {
			break
		} else if err != nil {
			return nil, err
		}
		ns, err := n.state.Apply(&b, ix)
		if err != nil {
			return nil, fmt.Errorf("replaying block %d: %w", h, err)
		}
		n.state = ns
		n.indexBlock(&b)
	}
	n.log.Info("ledger loaded", "height", n.state.Height, "supply", n.state.Supply.String(), "btc_height", n.state.BTCHeight)
	return n, nil
}

func (n *Node) indexBlock(b *chain.Block) {
	n.byHash[b.Header.Hash()] = b.Header.Height
	for i := range b.Txs {
		n.txIndex[b.Txs[i].ID()] = TxLocation{b.Header.Height, i}
	}
}

// Index exposes the Bitcoin index.
func (n *Node) Index() *btc.Index { return n.ix }

// State returns the current ledger. Callers must not modify it.
func (n *Node) State() *chain.State {
	n.mu.RLock()
	defer n.mu.RUnlock()
	return n.state
}

// Block loads a block by height.
func (n *Node) Block(h int64) (*chain.Block, error) {
	if h == 0 {
		return n.genesis, nil
	}
	var b chain.Block
	if err := n.cfg.DB.Get(bucketBlocks, store.HeightKey(h), &b); err != nil {
		return nil, err
	}
	return &b, nil
}

// HeightOf finds a block's height by its hash.
func (n *Node) HeightOf(h qlm.Hash) (int64, bool) {
	n.mu.RLock()
	defer n.mu.RUnlock()
	v, ok := n.byHash[h]
	return v, ok
}

// TxLocation finds an included transaction.
func (n *Node) TxLocation(id qlm.Hash) (TxLocation, bool) {
	n.mu.RLock()
	defer n.mu.RUnlock()
	l, ok := n.txIndex[id]
	return l, ok
}

// Pending returns a mempool transaction.
func (n *Node) Pending(id qlm.Hash) (chain.Tx, qlm.Amount, bool) {
	n.mu.RLock()
	defer n.mu.RUnlock()
	p, ok := n.mempool[id]
	if !ok {
		return chain.Tx{}, 0, false
	}
	return p.tx, p.fee, true
}

// MempoolSize is the number of pending transactions.
func (n *Node) MempoolSize() int {
	n.mu.RLock()
	defer n.mu.RUnlock()
	return len(n.mempool)
}

// Claim looks up whether a Bitcoin transaction's fee has been claimed.
func (n *Node) Claim(txid chainhash.Hash) (chain.ClaimRecord, bool) {
	n.mu.RLock()
	defer n.mu.RUnlock()
	r, ok := n.state.Claimed[txid]
	return r, ok
}

// Submit validates a transaction and adds it to the mempool.
func (n *Node) Submit(tx chain.Tx) (qlm.Hash, qlm.Amount, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	id := tx.ID()
	if _, ok := n.mempool[id]; ok {
		return id, n.mempool[id].fee, nil
	}
	if _, ok := n.txIndex[id]; ok {
		return id, 0, errors.New("already included")
	}
	fee, err := n.state.CheckTx(&tx)
	if err != nil {
		return id, 0, err
	}
	if fee < MinRelayFee {
		return id, fee, fmt.Errorf("fee %s is below this node's minimum of %s", fee, MinRelayFee)
	}
	for _, p := range n.mempool {
		for _, a := range p.tx.Inputs {
			for _, b := range tx.Inputs {
				if a.Prev == b.Prev {
					return id, 0, errors.New("conflicts with a pending transaction")
				}
			}
		}
	}
	n.seq++
	n.mempool[id] = &pending{tx, n.seq, fee}
	return id, fee, nil
}

// SubmitClaim validates an after-the-fact claim and queues it for the next
// block. It returns what the claim would mint.
func (n *Node) SubmitClaim(c btc.InputClaim) (*chain.InputMint, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	m, err := n.state.CheckClaim(&c, n.ix)
	if err != nil {
		return nil, err
	}
	if p, ok := n.claims[m.Ref]; ok {
		if p.c.Key != c.Key {
			return nil, errors.New("another claim on this input is already pending")
		}
		return &p.mint, nil
	}
	n.seq++
	n.claims[m.Ref] = &pendingClaim{c, n.seq, *m}
	return m, nil
}

// PendingClaim returns a queued claim's expected mint.
func (n *Node) PendingClaim(r btc.InputRef) (chain.InputMint, bool) {
	n.mu.RLock()
	defer n.mu.RUnlock()
	p, ok := n.claims[r]
	if !ok {
		return chain.InputMint{}, false
	}
	return p.mint, true
}

// InputClaim looks up an after-the-fact claim on one input.
func (n *Node) InputClaim(r btc.InputRef) (chain.ClaimRecord, bool) {
	n.mu.RLock()
	defer n.mu.RUnlock()
	rec, ok := n.state.ClaimedInputs[r]
	return rec, ok
}

// InputClaims lists the minted and pending after-the-fact claims on a
// Bitcoin transaction's inputs.
func (n *Node) InputClaims(txid chainhash.Hash) []map[string]any {
	n.mu.RLock()
	defer n.mu.RUnlock()
	var out []map[string]any
	for r, rec := range n.state.ClaimedInputs {
		if r.Txid == txid {
			out = append(out, map[string]any{"input": r.Input, "status": "minted", "height": rec.Height, "mint_id": rec.Mint})
		}
	}
	for r, p := range n.claims {
		if r.Txid == txid {
			out = append(out, map[string]any{"input": r.Input, "status": "pending", "mint": p.mint})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i]["input"].(uint32) < out[j]["input"].(uint32) })
	return out
}

// Subscribe returns a channel that receives each new block.
func (n *Node) Subscribe() <-chan *chain.Block {
	n.mu.Lock()
	defer n.mu.Unlock()
	c := make(chan *chain.Block, 16)
	n.notify = append(n.notify, c)
	return c
}

// Run follows Bitcoin and produces blocks until ctx ends.
func (n *Node) Run(ctx context.Context) error {
	t := time.NewTicker(n.cfg.Interval)
	defer t.Stop()
	for {
		if err := n.ix.Sync(ctx); err != nil && ctx.Err() == nil {
			n.log.Warn("bitcoin sync failed", "err", err)
		}
		if n.cfg.Key != nil {
			if _, err := n.Produce(time.Now()); err != nil && !errors.Is(err, ErrNotOurTurn) {
				n.log.Error("block production failed", "err", err)
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
		}
	}
}

// ErrNotOurTurn means another validator proposes the next block.
var ErrNotOurTurn = errors.New("not this validator's turn")

// Produce builds, signs and applies the next block if it is our turn.
func (n *Node) Produce(now time.Time) (*chain.Block, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	s := n.state
	if n.cfg.Key == nil || s.Proposer() != n.cfg.Key.PubKey() {
		return nil, ErrNotOurTurn
	}
	ps := make([]*pending, 0, len(n.mempool))
	for _, p := range n.mempool {
		ps = append(ps, p)
	}
	sort.Slice(ps, func(i, j int) bool { return ps[i].seq < ps[j].seq })
	txs := make([]chain.Tx, len(ps))
	for i, p := range ps {
		txs[i] = p.tx
	}
	cs := make([]*pendingClaim, 0, len(n.claims))
	for _, c := range n.claims {
		cs = append(cs, c)
	}
	sort.Slice(cs, func(i, j int) bool { return cs[i].seq < cs[j].seq })
	claims := make([]btc.InputClaim, len(cs))
	for i, c := range cs {
		claims[i] = c.c
	}
	ts := max(now.Unix(), s.Time+1)
	target := min(n.ix.Final(), s.BTCHeight+s.Params.MaxBTCBlocksPerBlock)
	if target < s.BTCHeight {
		target = s.BTCHeight
	}
	b, _, err := s.Build(chain.Proposal{Time: ts, Producer: n.cfg.Key.PubKey(), BTCHeight: target, Txs: txs, Claims: claims}, n.ix, false)
	if err != nil {
		return nil, err
	}
	b.Sign(*n.cfg.Key)
	ns, err := s.Apply(b, n.ix)
	if err != nil {
		return nil, fmt.Errorf("own block failed validation: %w", err)
	}
	if err := n.cfg.DB.Put(bucketBlocks, store.HeightKey(b.Header.Height), b); err != nil {
		return nil, err
	}
	n.state = ns
	n.indexBlock(b)
	// Drop what was included and anything that no longer validates.
	for id, p := range n.mempool {
		if _, in := n.txIndex[id]; in {
			delete(n.mempool, id)
			continue
		}
		if _, err := ns.CheckTx(&p.tx); err != nil {
			delete(n.mempool, id)
		}
	}
	for r, p := range n.claims {
		if _, err := ns.CheckClaim(&p.c, n.ix); err != nil {
			delete(n.claims, r) // included, or no longer valid
		}
	}
	h := b.Header
	n.log.Info("block", "height", h.Height, "txs", len(b.Txs), "mints", len(b.Mints)+len(b.InputMints),
		"pot", h.Pot.String(), "rebates", h.Rebates.String(), "remainder", h.Remainder.String(),
		"fees_destroyed", h.Fees.String(), "minted", h.Minted.String(), "supply", h.Supply.String(), "btc", h.BTCHeight)
	for _, c := range n.notify {
		select {
		case c <- b:
		default:
		}
	}
	return b, nil
}

// GenesisJSON renders the parameters as a genesis file.
func GenesisJSON(p chain.Params) ([]byte, error) { return json.MarshalIndent(p, "", "  ") }

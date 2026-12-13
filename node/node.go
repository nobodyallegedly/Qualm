// Package node runs a Qualm validator: it follows Bitcoin, keeps the ledger,
// holds a mempool, gossips with its peers and runs consensus.
package node

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/btcsuite/btcd/chaincfg/chainhash"

	"github.com/nobodyallegedly/qualm/btc"
	"github.com/nobodyallegedly/qualm/chain"
	"github.com/nobodyallegedly/qualm/consensus"
	"github.com/nobodyallegedly/qualm/p2p"
	"github.com/nobodyallegedly/qualm/qlm"
	"github.com/nobodyallegedly/qualm/store"
)

// MinRelayFee is the smallest fee this node accepts into its mempool. It is
// policy, not consensus.
const MinRelayFee qlm.Amount = 100

// Config configures a node.
type Config struct {
	DB       *store.DB
	Params   chain.Params
	BTC      btc.Source
	Key      *qlm.PrivKey  // nil for a node that only follows
	Interval time.Duration // block interval; Params.BlockSeconds unless overridden for a devnet
	Log      *slog.Logger
	// Peers are other nodes' base URLs, for gossip and block sync.
	Peers []string
	// Consensus overrides the engine timing derived from Interval.
	Consensus *consensus.Config
	// SignerState is where the validator remembers what it signed, so that a
	// restart cannot make it equivocate. Empty keeps it in memory only.
	SignerState string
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

	net       *p2p.Net
	joins     map[qlm.PubKey]chain.Join // stakers' joins awaiting a block
	lastVotes []chain.Vote              // precommits of the last committed block
	engine    atomic.Pointer[consensus.Engine]
	syncing   sync.Mutex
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
	if a := cfg.Params.BTCAnchor; a != (chainhash.Hash{}) {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		hdr, err := cfg.BTC.Header(ctx, cfg.Params.BTCStartHeight)
		cancel()
		if err != nil {
			return nil, fmt.Errorf("reading the bitcoin anchor block %d: %w", cfg.Params.BTCStartHeight, err)
		}
		if got := hdr.BlockHash(); got != a {
			return nil, fmt.Errorf("genesis is anchored to bitcoin block %s at height %d, but this bitcoind has %s there", a, cfg.Params.BTCStartHeight, got)
		}
	}
	s, g := chain.Genesis(cfg.Params)
	n := &Node{cfg: cfg, ix: ix, log: cfg.Log, state: s, genesis: g,
		txIndex: map[qlm.Hash]TxLocation{}, byHash: map[qlm.Hash]int64{g.Header.Hash(): 0}, mempool: map[qlm.Hash]*pending{}, claims: map[btc.InputRef]*pendingClaim{}, joins: map[qlm.PubKey]chain.Join{}}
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
		n.lastVotes = b.Votes
		n.indexBlock(&b)
	}
	n.net = p2p.New(cfg.Peers, n.receive, cfg.Log)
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
	n.mu.Lock()
	defer n.mu.Unlock()
	n.state = n.state.WithPioneer(n.ix)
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

// Submit validates a transaction, adds it to the mempool and gossips it.
func (n *Node) Submit(tx chain.Tx) (qlm.Hash, qlm.Amount, error) {
	id, fee, added, err := n.submit(tx)
	if added {
		n.net.Broadcast(p2p.Envelope{Tx: &tx})
	}
	return id, fee, err
}

func (n *Node) submit(tx chain.Tx) (qlm.Hash, qlm.Amount, bool, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	id := tx.ID()
	if _, ok := n.mempool[id]; ok {
		return id, n.mempool[id].fee, false, nil
	}
	if _, ok := n.txIndex[id]; ok {
		return id, 0, false, errors.New("already included")
	}
	fee, err := n.state.CheckTx(&tx)
	if err != nil {
		return id, 0, false, err
	}
	if fee < MinRelayFee {
		return id, fee, false, fmt.Errorf("fee %s is below this node's minimum of %s", fee, MinRelayFee)
	}
	for _, p := range n.mempool {
		for _, a := range p.tx.Inputs {
			for _, b := range tx.Inputs {
				if a.Prev == b.Prev {
					return id, 0, false, errors.New("conflicts with a pending transaction")
				}
			}
		}
	}
	n.seq++
	n.mempool[id] = &pending{tx, n.seq, fee}
	return id, fee, true, nil
}

// SubmitClaim validates an after-the-fact claim, queues it for the next
// block and gossips it. It returns what the claim would mint.
func (n *Node) SubmitClaim(c btc.InputClaim) (*chain.InputMint, error) {
	m, added, err := n.submitClaim(c)
	if added {
		n.net.Broadcast(p2p.Envelope{Claim: &c})
	}
	return m, err
}

func (n *Node) submitClaim(c btc.InputClaim) (*chain.InputMint, bool, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	m, err := n.state.CheckClaim(&c, n.ix)
	if err != nil {
		return nil, false, err
	}
	if p, ok := n.claims[m.Ref]; ok {
		if p.c.Key != c.Key {
			return nil, false, errors.New("another claim on this input is already pending")
		}
		return &p.mint, false, nil
	}
	n.seq++
	n.claims[m.Ref] = &pendingClaim{c, n.seq, *m}
	return m, true, nil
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

// Run follows Bitcoin and the peers, and takes part in consensus (or only
// follows it, without a key) until ctx ends.
func (n *Node) Run(ctx context.Context) error {
	cc := ConsensusConfig(n.cfg.Interval)
	if n.cfg.Consensus != nil {
		cc = *n.cfg.Consensus
	}
	var signer consensus.Signer
	if n.cfg.Key != nil {
		ks, err := consensus.NewKeySigner(n.cfg.Params.ChainID, *n.cfg.Key, n.cfg.SignerState)
		if err != nil {
			return err
		}
		signer = ks
	}
	if err := n.ix.Sync(ctx); err != nil && ctx.Err() == nil {
		n.log.Warn("bitcoin sync failed", "err", err)
	}
	go n.net.Run(ctx)
	n.syncPeers(ctx)
	n.mu.Lock()
	n.announceLocked()
	n.mu.Unlock()
	eng := consensus.New(cc, backend{n}, signer, n.log)
	n.engine.Store(eng)
	eng.Start()
	defer eng.Stop()

	btcTick := time.NewTicker(min(10*time.Second, max(time.Second, n.cfg.Interval)))
	defer btcTick.Stop()
	peerTick := time.NewTicker(15 * time.Second)
	defer peerTick.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-btcTick.C:
			if err := n.ix.Sync(ctx); err != nil && ctx.Err() == nil {
				n.log.Warn("bitcoin sync failed", "err", err)
			}
		case <-peerTick.C:
			n.syncPeers(ctx)
		}
	}
}

// ErrNotOurTurn means another validator proposes the next block.
var ErrNotOurTurn = errors.New("not this validator's turn")

// Produce builds, signs and applies the next block on its own, without
// consensus, if this validator is the round-0 proposer and holds every vote
// that counts (a lone validator). Tests and tools use it; Run does not.
func (n *Node) Produce(now time.Time) (*chain.Block, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.state = n.state.WithPioneer(n.ix)
	s := n.state
	if n.cfg.Key == nil || s.Proposer() != n.cfg.Key.PubKey() {
		return nil, ErrNotOurTurn
	}
	txs, claims := n.queuedLocked()
	ts := max(now.Unix(), s.Time+1)
	target := max(s.BTCHeight, min(n.ix.Final(), s.BTCHeight+s.Params.MaxBTCBlocksPerBlock))
	b, _, err := s.Build(chain.Proposal{Time: ts, Producer: n.cfg.Key.PubKey(), BTCHeight: target, Txs: txs, Claims: claims}, n.ix, false)
	if err != nil {
		return nil, err
	}
	b.Sign(*n.cfg.Key)
	ns, err := s.Apply(b, n.ix)
	if err != nil {
		return nil, fmt.Errorf("own block failed validation: %w", err)
	}
	return b, n.commitLocked(b, ns)
}

// commitLocked persists a block that has been applied, giving ns.
func (n *Node) commitLocked(b *chain.Block, ns *chain.State) error {
	if err := n.cfg.DB.Put(bucketBlocks, store.HeightKey(b.Header.Height), b); err != nil {
		return err
	}
	n.state = ns
	n.lastVotes = b.Votes
	n.indexBlock(b)
	for k, j := range n.joins {
		if !ns.NeedsJoin(k) || j.Height < ns.Height+1-chain.JoinWindow {
			delete(n.joins, k)
		}
	}
	n.announceLocked()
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
	n.log.Info("block", "height", h.Height, "round", h.Round, "producer", h.Producer.Address(), "votes", len(b.Votes),
		"txs", len(b.Txs), "mints", len(b.Mints)+len(b.InputMints),
		"pot", h.Pot.String(), "rebates", h.Rebates.String(), "claims_paid", h.ClaimsPaid.String(), "validators", h.Validators.String(),
		"fees_destroyed", h.Fees.String(), "minted", h.Minted.String(), "supply", h.Supply.String(), "btc", h.BTCHeight)
	for _, c := range n.notify {
		select {
		case c <- b:
		default:
		}
	}
	return nil
}

// GenesisJSON renders the parameters as a genesis file.
func GenesisJSON(p chain.Params) ([]byte, error) { return json.MarshalIndent(p, "", "  ") }

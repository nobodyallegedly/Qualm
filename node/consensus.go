package node

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"time"

	"github.com/nobodyallegedly/qualm/btc"
	"github.com/nobodyallegedly/qualm/chain"
	"github.com/nobodyallegedly/qualm/consensus"
	"github.com/nobodyallegedly/qualm/p2p"
	"github.com/nobodyallegedly/qualm/qlm"
)

// ConsensusConfig picks engine timing for a block interval: mainnet's
// timeouts for 60-second blocks, shorter ones for a fast devnet.
func ConsensusConfig(interval time.Duration) consensus.Config {
	c := consensus.DefaultConfig()
	if interval >= time.Minute {
		c.Interval = interval - 5*time.Second
		return c
	}
	return consensus.Config{Interval: interval, ILDelay: 250 * time.Millisecond, Propose: 2 * time.Second,
		Prevote: time.Second, Precommit: time.Second, Delta: 500 * time.Millisecond, MaxDrift: 15 * time.Second}
}

// backend adapts a Node to consensus.Backend.
type backend struct{ n *Node }

func (b backend) State() *chain.State { return b.n.State() }

func (b backend) Validate(blk *chain.Block) (*chain.State, error) {
	b.n.ensureBTC(blk.Header.BTCHeight)
	return b.n.State().Validate(blk, b.n.ix)
}

func (b backend) Propose(round int32, now time.Time, evidence []chain.Evidence, include []chain.Tx) (*chain.Block, error) {
	n := b.n
	if n.cfg.Key == nil {
		return nil, errors.New("not a validator")
	}
	n.mu.RLock()
	s := n.state
	txs, claims := n.queuedLocked()
	last := n.lastVotes
	joins := make([]chain.Join, 0, len(n.joins))
	for _, j := range n.joins {
		joins = append(joins, j)
	}
	n.mu.RUnlock()
	sort.Slice(joins, func(i, j int) bool { return bytes.Compare(joins[i].Key[:], joins[j].Key[:]) < 0 })
	// Listed transactions first, so that a full block still honours them.
	seen := map[qlm.Hash]bool{}
	var all []chain.Tx
	for _, tx := range append(include, txs...) {
		if id := tx.ID(); !seen[id] {
			seen[id] = true
			all = append(all, tx)
		}
	}
	target := max(s.BTCHeight, min(n.ix.Final(), s.BTCHeight+s.Params.MaxBTCBlocksPerBlock))
	blk, _, err := s.Build(chain.Proposal{Time: max(now.Unix(), s.Time+1), Producer: n.cfg.Key.PubKey(), BTCHeight: target,
		Txs: all, Claims: claims, Evidence: evidence, Round: round, LastCommit: last, Joins: joins}, n.ix, false)
	return blk, err
}

func (b backend) Commit(blk *chain.Block) error {
	n := b.n
	n.mu.Lock()
	defer n.mu.Unlock()
	if blk.Header.Height <= n.state.Height {
		if h, ok := n.byHash[blk.Header.Hash()]; ok && h == blk.Header.Height {
			return nil // already committed by sync
		}
		return fmt.Errorf("block %d is behind the ledger at %d", blk.Header.Height, n.state.Height)
	}
	ns, err := n.state.Apply(blk, n.ix)
	if err != nil {
		return err
	}
	return n.commitLocked(blk, ns)
}

func (b backend) Pending(k int) []chain.Tx {
	b.n.mu.RLock()
	defer b.n.mu.RUnlock()
	txs, _ := b.n.queuedLocked()
	return txs[:min(k, len(txs))]
}

func (b backend) Broadcast(m consensus.Message) { b.n.net.Broadcast(p2p.Envelope{Consensus: &m}) }

func (b backend) Behind(int64) { go b.n.syncPeers(context.Background()) }

// queuedLocked returns the mempool and claim queue, oldest first.
func (n *Node) queuedLocked() ([]chain.Tx, []btc.InputClaim) {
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
	return txs, claims
}

// ensureBTC syncs the Bitcoin index if a block refers to Bitcoin blocks this
// node has not yet seen as final.
func (n *Node) ensureBTC(h int64) {
	if h <= n.ix.Final() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := n.ix.Sync(ctx); err != nil {
		n.log.Warn("bitcoin sync failed", "err", err)
	}
}

// receive handles an envelope from a peer and reports whether to relay it.
func (n *Node) receive(e p2p.Envelope) bool {
	switch {
	case e.Consensus != nil:
		if eng := n.engine.Load(); eng != nil {
			eng.Receive(*e.Consensus) // the engine relays what it accepts
		}
		return false
	case e.Tx != nil:
		_, _, added, err := n.submit(*e.Tx)
		return err == nil && added
	case e.Join != nil:
		return n.addJoin(*e.Join)
	case e.Claim != nil:
		_, added, err := n.submitClaim(*e.Claim)
		return err == nil && added
	}
	return false
}

// P2P serves POST /p2p/msg (gossip) and GET /p2p/blocks/{height} (sync).
func (n *Node) P2P() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("POST /p2p/msg", n.net)
	mux.HandleFunc("GET /p2p/blocks/{height}", func(w http.ResponseWriter, r *http.Request) {
		h, err := strconv.ParseInt(r.PathValue("height"), 10, 64)
		if err != nil || h < 1 {
			http.Error(w, "bad height", http.StatusBadRequest)
			return
		}
		b, err := n.Block(h)
		if err != nil {
			http.Error(w, "no such block", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(b)
	})
	return mux
}

// Peers lists the configured peers.
func (n *Node) Peers() []string { return n.net.Peers() }

// syncPeers fetches committed blocks from any peer that is ahead.
func (n *Node) syncPeers(ctx context.Context) {
	if !n.syncing.TryLock() {
		return
	}
	defer n.syncing.Unlock()
	moved := false
	for _, peer := range n.net.Peers() {
		var st struct {
			ChainID string `json:"chain_id"`
			Height  int64  `json:"height"`
		}
		if err := n.getJSON(ctx, peer+"/v1/status", &st); err != nil {
			n.log.Debug("peer status", "peer", peer, "err", err)
			continue
		}
		if st.ChainID != n.cfg.Params.ChainID {
			n.log.Warn("peer is on another chain", "peer", peer, "chain_id", st.ChainID)
			continue
		}
		for h := n.State().Height + 1; h <= st.Height; h++ {
			var b chain.Block
			if err := n.getJSON(ctx, fmt.Sprintf("%s/p2p/blocks/%d", peer, h), &b); err != nil {
				n.log.Warn("sync", "peer", peer, "height", h, "err", err)
				break
			}
			n.ensureBTC(b.Header.BTCHeight)
			if err := (backend{n}).Commit(&b); err != nil {
				n.log.Warn("sync: peer's block rejected", "peer", peer, "height", h, "err", err)
				break
			}
			moved = true
		}
	}
	if eng := n.engine.Load(); moved && eng != nil {
		eng.Synced()
	}
}

func (n *Node) getJSON(ctx context.Context, url string, v any) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: HTTP %d", url, resp.StatusCode)
	}
	return json.NewDecoder(http.MaxBytesReader(nil, resp.Body, p2p.MaxMessageBytes)).Decode(v)
}

// addJoin pools a staker's join for proposers to include, and reports
// whether it was new and plausible, to relay.
func (n *Node) addJoin(j chain.Join) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	s := n.state
	if old, ok := n.joins[j.Key]; (ok && old.Height >= j.Height) || !s.NeedsJoin(j.Key) ||
		j.Height < s.Height+1-chain.JoinWindow || j.Height > s.Height+2 ||
		!qlm.Verify(j.Key, j.Digest(s.Params.ChainID), j.Sig) {
		return false
	}
	n.joins[j.Key] = j
	return true
}

// announceLocked has this node's validator key join, if its stake does not
// count yet: a running node is the proof that the key is live.
func (n *Node) announceLocked() {
	if n.cfg.Key == nil || !n.state.NeedsJoin(n.cfg.Key.PubKey()) {
		return
	}
	var j chain.Join
	j.Sign(n.cfg.Params.ChainID, *n.cfg.Key, n.state.Height+1)
	n.joins[j.Key] = j
	n.net.Broadcast(p2p.Envelope{Join: &j})
}

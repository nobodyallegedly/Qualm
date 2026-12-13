package api

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/nobodyallegedly/qualm/btc"
	"github.com/nobodyallegedly/qualm/chain"
	"github.com/nobodyallegedly/qualm/consensus"
	"github.com/nobodyallegedly/qualm/decay"
	"github.com/nobodyallegedly/qualm/node"
	"github.com/nobodyallegedly/qualm/qlm"
	"github.com/nobodyallegedly/qualm/store"
)

// swap lets a test server exist (and have a URL) before its node does, and
// go dark when the node is stopped.
type swap struct {
	mu sync.RWMutex
	h  http.Handler
}

func (s *swap) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.RLock()
	h := s.h
	s.mu.RUnlock()
	if h == nil {
		http.Error(w, "down", http.StatusServiceUnavailable)
		return
	}
	h.ServeHTTP(w, r)
}

func (s *swap) set(h http.Handler) {
	s.mu.Lock()
	s.h = h
	s.mu.Unlock()
}

// TestNetworkOfValidators runs five nodes over HTTP: the bootstrap node, and
// four validators that claim QLM from (mock) Bitcoin fees, stake it through
// gossip, and then take over block production by consensus. One of them is
// then stopped, and the other three carry on. The validators read Bitcoin
// through the mock's bitcoind-compatible JSON-RPC.
func TestNetworkOfValidators(t *testing.T) {
	if testing.Short() {
		t.Skip("network test")
	}
	mock := btc.NewMock(20, 1000)
	rpc := httptest.NewServer(mock)
	defer rpc.Close()
	boot := qlm.NewPrivKey()
	p := chain.DefaultParams()
	p.ChainID = "qualm-network-test"
	p.ClaimDepth = 3
	p.BTCStartHeight = 18
	p.UnbondingBlocks = 50
	p.Decay = decay.Fixed(1000)
	p.AnchorAfter = 0
	bk := boot.PubKey()
	if _, err := mock.Pay(1, &bk); err != nil { // node 0 is the first claimant
		t.Fatal(err)
	}
	mock.Mine(int(p.ClaimDepth))
	p.GenesisTime = time.Now().Unix() - 10

	const k = 5 // node 0 is the first claimant
	keys := []qlm.PrivKey{boot}
	for i := 1; i < k; i++ {
		keys = append(keys, qlm.NewPrivKey())
	}
	swaps := make([]*swap, k)
	srvs := make([]*httptest.Server, k)
	for i := range swaps {
		swaps[i] = &swap{}
		srvs[i] = httptest.NewServer(swaps[i])
		defer srvs[i].Close()
	}
	var w io.Writer = io.Discard
	if os.Getenv("QLM_DEBUG") != "" {
		w = os.Stderr
	}
	cc := consensus.Config{Interval: 150 * time.Millisecond, ILDelay: 50 * time.Millisecond, Propose: 600 * time.Millisecond,
		Prevote: 300 * time.Millisecond, Precommit: 300 * time.Millisecond, Delta: 200 * time.Millisecond, MaxDrift: time.Hour}
	nodes := make([]*node.Node, k)
	cfgs := make([]node.Config, k)
	cancels := make([]context.CancelFunc, k)
	var wg sync.WaitGroup
	for i := range nodes {
		var peers []string
		for j, s := range srvs {
			if j != i {
				peers = append(peers, s.URL)
			}
		}
		dir := t.TempDir()
		db, err := store.Open(dir + "/chain.db")
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		var src btc.Source = mock
		if i > 0 {
			src = &btc.RPCSource{URL: rpc.URL}
		}
		key := keys[i]
		log := slog.New(slog.NewTextHandler(w, nil)).With("node", i)
		cfgs[i] = node.Config{DB: db, Params: p, BTC: src, Key: &key, Interval: time.Second, Log: log,
			Peers: peers, Consensus: &cc, SignerState: dir + "/signer.json"}
		n, err := node.New(cfgs[i])
		if err != nil {
			t.Fatal(err)
		}
		nodes[i] = n
		swaps[i].set(New(n, nil))
		ctx, cancel := context.WithCancel(context.Background())
		cancels[i] = cancel
		wg.Add(1)
		go func() { defer wg.Done(); _ = n.Run(ctx) }()
	}
	defer func() {
		for _, c := range cancels {
			c()
		}
		wg.Wait()
	}()

	waitFor := func(what string, d time.Duration, ok func() bool) {
		t.Helper()
		deadline := time.Now().Add(d)
		for !ok() {
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for %s (heights %v)", what, heights(nodes))
			}
			time.Sleep(50 * time.Millisecond)
		}
	}

	// Each validator claims QLM from a Bitcoin fee.
	for _, key := range keys[1:] {
		pk := key.PubKey()
		if _, err := mock.Pay(100_000, &pk); err != nil {
			t.Fatal(err)
		}
	}
	mock.Mine(4)
	balance := func(n *node.Node, pk qlm.PubKey) (qlm.Amount, []chain.OutPoint) {
		st := n.State()
		var bal qlm.Amount
		var ops []chain.OutPoint
		for op, u := range st.UTXOs {
			if u.Key == pk && u.Kind == chain.Plain {
				bal += st.Value(u)
				ops = append(ops, op)
			}
		}
		return bal, ops
	}
	waitFor("claims to mint", 30*time.Second, func() bool {
		for i, key := range keys[1:] {
			if b, _ := balance(nodes[i+1], key.PubKey()); b == 0 {
				return false
			}
		}
		return true
	})

	// Each stakes through its own node; gossip carries it to the proposer.
	for i, key := range keys[1:] {
		n := nodes[i+1]
		bal, ops := balance(n, key.PubKey())
		tx := chain.Tx{RebateTo: key.PubKey(), Expiry: n.State().Height + 1000}
		for _, op := range ops {
			tx.Inputs = append(tx.Inputs, chain.Input{Prev: op})
		}
		tx.Outputs = []chain.Output{{Value: bal - 500, Key: key.PubKey(), Kind: chain.Stake}}
		tx.Sign(key, func(chain.OutPoint) (qlm.PubKey, bool) { return key.PubKey(), true })
		if _, _, err := n.Submit(tx); err != nil {
			t.Fatalf("stake %d: %v", i+1, err)
		}
	}
	waitFor("four validators", 30*time.Second, func() bool { return len(nodes[0].State().Validators()) == k-1 })

	// From here on, blocks need precommits from more than two thirds of the
	// staked validators; the bootstrap key no longer counts.
	staked := nodes[0].State().Height
	waitFor("consensus blocks", 30*time.Second, func() bool { return minHeight(nodes) >= staked+5 })
	checkSameChain(t, nodes, staked+5)
	b, err := nodes[0].Block(staked + 3)
	if err != nil {
		t.Fatal(err)
	}
	if b.Header.Producer == boot.PubKey() || len(b.Votes) < 3 {
		t.Fatalf("block %d: producer %s with %d votes", staked+3, b.Header.Producer.Address(), len(b.Votes))
	}

	// A stranger stakes more than a third of all stake from a wallet with no
	// node behind it. Its stake never joins, so it takes no votes and the
	// chain carries on.
	stranger := qlm.NewPrivKey()
	sk := stranger.PubKey()
	for i := 0; i < 3; i++ {
		if _, err := mock.Pay(150_000, &sk); err != nil {
			t.Fatal(err)
		}
	}
	mock.Mine(4)
	waitFor("the stranger's claims", 30*time.Second, func() bool { b, _ := balance(nodes[1], sk); return b > 0 })
	{
		n := nodes[1]
		bal, ops := balance(n, sk)
		tx := chain.Tx{RebateTo: sk, Expiry: n.State().Height + 1000}
		for _, op := range ops {
			tx.Inputs = append(tx.Inputs, chain.Input{Prev: op})
		}
		tx.Outputs = []chain.Output{{Value: bal - 500, Key: sk, Kind: chain.Stake}}
		tx.Sign(stranger, func(chain.OutPoint) (qlm.PubKey, bool) { return sk, true })
		if _, _, err := n.Submit(tx); err != nil {
			t.Fatalf("stranger's stake: %v", err)
		}
	}
	waitFor("the stranger's stake", 30*time.Second, func() bool { return nodes[0].State().NeedsJoin(sk) })
	var total qlm.Amount
	for _, v := range nodes[0].State().Validators() {
		total += v.Stake
	}
	var strangerStake qlm.Amount
	for _, u := range nodes[0].State().UTXOs {
		if u.Key == sk && u.Kind == chain.Stake {
			strangerStake += nodes[0].State().Value(u)
		}
	}
	if strangerStake*2 < total {
		t.Fatalf("setup: stranger staked %d against %d", strangerStake, total)
	}
	h0 := minHeight(nodes)
	waitFor("blocks after the stranger staked", 30*time.Second, func() bool { return minHeight(nodes) >= h0+5 })

	// Stop one validator: three of four is still more than two thirds.
	cancels[4]()
	swaps[4].set(nil)
	alive := nodes[:4]
	h := minHeight(alive)
	waitFor("blocks without node 4", 60*time.Second, func() bool { return minHeight(alive) >= h+5 })
	checkSameChain(t, alive, h+5)

	if nodes[4].State().Height >= h+5 {
		t.Fatal("stopped node kept committing")
	}

	// Node 4 restarts from its database, catches up from its peers and
	// rejoins consensus.
	n4, err := node.New(cfgs[4])
	if err != nil {
		t.Fatal(err)
	}
	nodes[4] = n4
	swaps[4].set(New(n4, nil))
	ctx, cancel := context.WithCancel(context.Background())
	cancels[4] = cancel
	wg.Add(1)
	go func() { defer wg.Done(); _ = n4.Run(ctx) }()
	h = minHeight(alive)
	waitFor("node 4 to catch up", 60*time.Second, func() bool { return n4.State().Height >= h+3 })
	checkSameChain(t, nodes, h+3)
}

func heights(ns []*node.Node) []int64 {
	var out []int64
	for _, n := range ns {
		out = append(out, n.State().Height)
	}
	return out
}

func minHeight(ns []*node.Node) int64 {
	m := int64(1 << 62)
	for _, n := range ns {
		m = min(m, n.State().Height)
	}
	return m
}

func checkSameChain(t *testing.T, ns []*node.Node, upTo int64) {
	t.Helper()
	for h := int64(1); h <= upTo; h++ {
		var want qlm.Hash
		for i, n := range ns {
			b, err := n.Block(h)
			if err != nil {
				t.Fatalf("node %d has no block %d: %v", i, h, err)
			}
			if i == 0 {
				want = b.Header.Hash()
			} else if b.Header.Hash() != want {
				t.Fatal(fmt.Sprintf("node %d disagrees at height %d", i, h))
			}
		}
	}
}

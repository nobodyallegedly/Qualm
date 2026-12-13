package consensus

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/nobodyallegedly/qualm/btc"
	"github.com/nobodyallegedly/qualm/chain"
	"github.com/nobodyallegedly/qualm/decay"
	"github.com/nobodyallegedly/qualm/qlm"
	"github.com/nobodyallegedly/qualm/store"
)

// testNet connects in-process engines. Messages are delivered
// asynchronously, and a node can be cut off.
type testNet struct {
	mu    sync.Mutex
	nodes []*testNode
}

type testNode struct {
	t    *testing.T
	net  *testNet
	idx  int
	key  qlm.PrivKey
	ix   *btc.Index
	eng  *Engine
	down bool
	// omit makes this node, as proposer, leave out every mempool tx.
	omit bool
	// equivocate makes this node prevote for nil and for the proposal.
	equivocate bool

	mu      sync.Mutex
	st      *chain.State
	blocks  []*chain.Block
	mempool []chain.Tx
}

func (n *testNode) State() *chain.State {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.st
}

func (n *testNode) Validate(b *chain.Block) (*chain.State, error) { return n.State().Validate(b, n.ix) }

func (n *testNode) Propose(round int32, now time.Time, ev []chain.Evidence, include []chain.Tx) (*chain.Block, error) {
	s := n.State()
	txs := append(append([]chain.Tx{}, n.Pending(1000)...), include...)
	if n.omit {
		txs = nil
	}
	target := max(s.BTCHeight, min(n.ix.Final(), s.BTCHeight+s.Params.MaxBTCBlocksPerBlock))
	var last []chain.Vote
	n.mu.Lock()
	if len(n.blocks) > 0 {
		last = n.blocks[len(n.blocks)-1].Votes
	}
	n.mu.Unlock()
	b, _, err := s.Build(chain.Proposal{Time: max(now.Unix(), s.Time+1), Producer: n.key.PubKey(), BTCHeight: target, LastCommit: last,
		Txs: dedupe(txs), Evidence: ev, Round: round}, n.ix, false)
	return b, err
}

func dedupe(txs []chain.Tx) []chain.Tx {
	seen := map[qlm.Hash]bool{}
	var out []chain.Tx
	for _, tx := range txs {
		if id := tx.ID(); !seen[id] {
			seen[id] = true
			out = append(out, tx)
		}
	}
	return out
}

func (n *testNode) Commit(b *chain.Block) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	ns, err := n.st.Apply(b, n.ix)
	if err != nil {
		return err
	}
	n.st = ns
	n.blocks = append(n.blocks, b)
	var keep []chain.Tx
	for _, tx := range n.mempool {
		if _, err := ns.CheckTx(&tx); err == nil {
			keep = append(keep, tx)
		}
	}
	n.mempool = keep
	return nil
}

func (n *testNode) Pending(k int) []chain.Tx {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]chain.Tx(nil), n.mempool[:min(k, len(n.mempool))]...)
}

func (n *testNode) Broadcast(m Message) {
	n.net.mu.Lock()
	nodes := n.net.nodes
	down := n.down
	n.net.mu.Unlock()
	if down {
		return
	}
	for _, o := range nodes {
		if o == n {
			continue
		}
		o := o
		go func() {
			n.net.mu.Lock()
			d := o.down
			n.net.mu.Unlock()
			if !d {
				o.eng.Receive(m)
			}
		}()
	}
}

// Behind syncs committed blocks from any peer that has them.
func (n *testNode) Behind(int64) {
	go func() {
		n.net.mu.Lock()
		nodes := n.net.nodes
		n.net.mu.Unlock()
		for _, o := range nodes {
			o.mu.Lock()
			blocks := append([]*chain.Block(nil), o.blocks...)
			o.mu.Unlock()
			moved := false
			for _, b := range blocks {
				n.mu.Lock()
				if b.Header.Height == n.st.Height+1 {
					if ns, err := n.st.Apply(b, n.ix); err == nil {
						n.st = ns
						n.blocks = append(n.blocks, b)
						moved = true
					}
				}
				n.mu.Unlock()
			}
			if moved {
				n.eng.Synced()
			}
		}
	}()
}

// setup builds a chain on which k validators hold roughly equal stake, and
// returns its state, the mock Bitcoin and the validator keys.
func setup(t *testing.T, k int) (*chain.State, *btc.Mock, []qlm.PrivKey, chain.Params) {
	t.Helper()
	m := btc.NewMock(20, 1000)
	p := chain.DefaultParams()
	p.ChainID = "qualm-consensus-test"
	p.ClaimDepth = 3
	p.BTCStartHeight = 18
	p.UnbondingBlocks = 50
	p.Decay = decay.Fixed(1000)
	boot := qlm.NewPrivKey()
	p.AnchorAfter = 0
	bk := boot.PubKey()
	if _, err := m.Pay(1, &bk); err != nil { // boot is the first claimant
		t.Fatal(err)
	}
	m.Mine(int(p.ClaimDepth))
	s, _ := chain.Genesis(p)
	db, _ := store.Open("")
	ix, _ := btc.NewIndex(m, db, 0, p.ClaimDepth)
	_ = ix.Sync(context.Background())
	s = s.WithPioneer(ix)
	var joins []chain.Join
	next := func(txs ...chain.Tx) {
		t.Helper()
		_ = ix.Sync(context.Background())
		target := max(s.BTCHeight, min(ix.Final(), s.BTCHeight+p.MaxBTCBlocksPerBlock))
		b, _, err := s.Build(chain.Proposal{Time: s.Time + 60, Producer: s.Proposer(), BTCHeight: target, Txs: txs, Joins: joins}, ix, false)
		if err != nil {
			t.Fatal(err)
		}
		b.Sign(boot)
		if s, err = s.Apply(b, ix); err != nil {
			t.Fatal(err)
		}
	}
	var keys []qlm.PrivKey
	for i := 0; i < k; i++ {
		key := qlm.NewPrivKey()
		keys = append(keys, key)
		pk := key.PubKey()
		if _, err := m.Pay(100_000, &pk); err != nil {
			t.Fatal(err)
		}
	}
	m.Mine(4)
	for i := 0; i < 6; i++ {
		next()
	}
	var stakes []chain.Tx
	for _, key := range keys {
		tx := chain.Tx{RebateTo: key.PubKey()}
		var bal qlm.Amount
		for op, u := range s.UTXOs {
			if u.Key == key.PubKey() {
				tx.Inputs = append(tx.Inputs, chain.Input{Prev: op})
				bal += s.Value(u)
			}
		}
		if bal == 0 {
			t.Fatal("validator has no QLM to stake")
		}
		tx.Outputs = []chain.Output{{Value: bal - 300, Key: key.PubKey(), Kind: chain.Stake}}
		tx.Sign(key, func(op chain.OutPoint) (qlm.PubKey, bool) { return key.PubKey(), true })
		stakes = append(stakes, tx)
	}
	next(stakes...)
	for _, key := range keys {
		var j chain.Join
		j.Sign(p.ChainID, key, s.Height+1)
		joins = append(joins, j)
	}
	next()
	if len(s.Validators()) != k {
		t.Fatalf("%d validators staked", len(s.Validators()))
	}
	return s, m, keys, p
}

func fastConfig() Config {
	return Config{Interval: 20 * time.Millisecond, ILDelay: 20 * time.Millisecond, Propose: 300 * time.Millisecond,
		Prevote: 150 * time.Millisecond, Precommit: 150 * time.Millisecond, Delta: 100 * time.Millisecond, MaxDrift: time.Hour}
}

func startNet(t *testing.T, s *chain.State, m *btc.Mock, keys []qlm.PrivKey, p chain.Params, configure func(*testNode)) *testNet {
	t.Helper()
	net := &testNet{}
	var w io.Writer = io.Discard
	if os.Getenv("QLM_DEBUG") != "" {
		w = os.Stderr
	}
	quiet := slog.New(slog.NewTextHandler(w, &slog.HandlerOptions{Level: slog.LevelDebug}))
	for i, k := range keys {
		db, _ := store.Open("")
		ix, _ := btc.NewIndex(m, db, 0, p.ClaimDepth)
		_ = ix.Sync(context.Background())
		n := &testNode{t: t, net: net, idx: i, key: k, ix: ix, st: s}
		if configure != nil {
			configure(n)
		}
		signer, _ := NewKeySigner(p.ChainID, k, "")
		var sg Signer = signer
		if n.equivocate {
			sg = &twoFaced{signer, k, p.ChainID, net, n}
		}
		n.eng = New(fastConfig(), n, sg, quiet)
		net.nodes = append(net.nodes, n)
	}
	for _, n := range net.nodes {
		n.eng.Start()
	}
	t.Cleanup(func() {
		for _, n := range net.nodes {
			n.eng.Stop()
		}
	})
	return net
}

// twoFaced signs every prevote twice: once as asked, and once for nil.
type twoFaced struct {
	*KeySigner
	key     qlm.PrivKey
	chainID string
	net     *testNet
	n       *testNode
}

func (s *twoFaced) SignVote(v *chain.Vote) error {
	if err := s.KeySigner.SignVote(v); err != nil {
		return err
	}
	if v.Type == chain.Prevote && !v.Block.IsZero() {
		other := *v
		other.Block = qlm.Hash{}
		other.Sign(s.chainID, s.key)
		s.n.Broadcast(Message{Vote: &other})
	}
	return nil
}

func waitHeight(t *testing.T, net *testNet, h int64, timeout time.Duration, nodes ...int) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		ok := true
		for _, i := range nodes {
			if net.nodes[i].State().Height < h {
				ok = false
			}
		}
		if ok {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	var hs []int64
	for _, n := range net.nodes {
		hs = append(hs, n.State().Height)
	}
	t.Fatalf("heights %v after %v, want %d", hs, timeout, h)
}

func checkAgreement(t *testing.T, net *testNet) {
	t.Helper()
	tips := map[int64]qlm.Hash{}
	for _, n := range net.nodes {
		n.mu.Lock()
		for _, b := range n.blocks {
			h := b.Header.Hash()
			if prev, ok := tips[b.Header.Height]; ok && prev != h {
				t.Fatalf("fork at height %d", b.Header.Height)
			}
			tips[b.Header.Height] = h
		}
		n.mu.Unlock()
	}
}

func TestFourValidatorsAgree(t *testing.T) {
	s, m, keys, p := setup(t, 4)
	net := startNet(t, s, m, keys, p, nil)
	target := s.Height + 10
	waitHeight(t, net, target, 20*time.Second, 0, 1, 2, 3)
	checkAgreement(t, net)
}

func TestOneValidatorDownStillCommits(t *testing.T) {
	s, m, keys, p := setup(t, 4)
	net := startNet(t, s, m, keys, p, func(n *testNode) { n.down = n.idx == 3 })
	target := s.Height + 8
	waitHeight(t, net, target, 30*time.Second, 0, 1, 2)
	checkAgreement(t, net)
	// It comes back and catches up.
	net.mu.Lock()
	net.nodes[3].down = false
	net.mu.Unlock()
	waitHeight(t, net, target+3, 30*time.Second, 0, 1, 2, 3)
	checkAgreement(t, net)
}

func TestTwoDownHalts(t *testing.T) {
	s, m, keys, p := setup(t, 4)
	net := startNet(t, s, m, keys, p, func(n *testNode) { n.down = n.idx >= 2 })
	time.Sleep(2 * time.Second)
	for _, n := range net.nodes {
		if n.State().Height != s.Height {
			t.Fatal("committed without two thirds of stake")
		}
	}
}

func TestEquivocatorIsSlashed(t *testing.T) {
	s, m, keys, p := setup(t, 4)
	net := startNet(t, s, m, keys, p, func(n *testNode) { n.equivocate = n.idx == 2 })
	cheat := keys[2].PubKey()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		st := net.nodes[0].State()
		staked := false
		for _, v := range st.Validators() {
			if v.Key == cheat {
				staked = true
			}
		}
		if !staked {
			if st.Totals.Slashed == 0 {
				t.Fatal("stake gone without slashing")
			}
			checkAgreement(t, net)
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("equivocating validator was not slashed")
}

func TestInclusionListsForceInclusion(t *testing.T) {
	s, m, keys, p := setup(t, 4)
	// Every validator but node 0 omits everything when it proposes. A user
	// transaction must still get in, because the others' inclusion lists
	// bind each proposer and nobody prevotes for a block that leaves it out.
	user := qlm.NewPrivKey()
	pk := user.PubKey()
	if _, err := m.Pay(50_000, &pk); err != nil {
		t.Fatal(err)
	}
	m.Mine(4)
	net := startNet(t, s, m, keys, p, func(n *testNode) { n.omit = n.idx != 0 })
	var tx chain.Tx
	deadline := time.Now().Add(30 * time.Second)
	submitted := false
	for time.Now().Before(deadline) {
		st := net.nodes[0].State()
		if !submitted {
			var bal qlm.Amount
			tx = chain.Tx{RebateTo: pk}
			for op, u := range st.UTXOs {
				if u.Key == pk {
					tx.Inputs = append(tx.Inputs, chain.Input{Prev: op})
					bal += st.Value(u)
				}
			}
			if bal > 0 {
				tx.Outputs = []chain.Output{{Value: bal - 1000, Key: qlm.NewPrivKey().PubKey()}}
				tx.Expiry = st.Height + 1000
				tx.Sign(user, func(chain.OutPoint) (qlm.PubKey, bool) { return pk, true })
				for _, n := range net.nodes {
					n.mu.Lock()
					n.mempool = append(n.mempool, tx)
					n.mu.Unlock()
				}
				submitted = true
			}
		} else {
			for _, n := range net.nodes {
				n.mu.Lock()
				for _, b := range n.blocks {
					for i := range b.Txs {
						if b.Txs[i].ID() == tx.ID() {
							n.mu.Unlock()
							checkAgreement(t, net)
							return
						}
					}
				}
				n.mu.Unlock()
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal(fmt.Sprintf("listed transaction never included (submitted=%v)", submitted))
}

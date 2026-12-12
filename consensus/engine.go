package consensus

import (
	"log/slog"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/nobodyallegedly/qualm/chain"
	"github.com/nobodyallegedly/qualm/qlm"
)

// Backend is what the engine needs from a node.
type Backend interface {
	// State is the committed ledger; the engine decides the block after it.
	State() *chain.State
	// Validate checks a proposed block (all but its votes) and returns the
	// state after it.
	Validate(b *chain.Block) (*chain.State, error)
	// Propose builds an unsigned block for a round from the mempool,
	// including the given evidence and inclusion-list transactions.
	Propose(round int32, now time.Time, evidence []chain.Evidence, include []chain.Tx) (*chain.Block, error)
	// Commit applies a block with its precommits and persists it.
	Commit(b *chain.Block) error
	// Pending returns up to n pending transactions, oldest first, for an
	// inclusion list.
	Pending(n int) []chain.Tx
	// Broadcast sends a message to every peer.
	Broadcast(m Message)
	// Behind is called when messages show peers at a later height.
	Behind(height int64)
}

// Signer signs votes and refuses to sign two different things for the same
// step, even across restarts.
type Signer interface {
	PubKey() qlm.PubKey
	SignVote(v *chain.Vote) error
	SignProposal(p *Proposal) error
	SignInclusionList(l *InclusionList) error
}

// Config sets the engine's timing.
type Config struct {
	// Interval is the wait after a commit before the next height's round 0,
	// which sets the block interval (60 s on mainnet).
	Interval time.Duration
	// ILDelay is how long a proposer waits for inclusion lists.
	ILDelay time.Duration
	// Propose, Prevote and Precommit are round 0's timeouts; each later
	// round adds Delta to each.
	Propose, Prevote, Precommit, Delta time.Duration
	// MaxDrift is how far ahead of the local clock a block's time may be.
	MaxDrift time.Duration
}

// DefaultConfig is for 60-second blocks.
func DefaultConfig() Config {
	return Config{Interval: 55 * time.Second, ILDelay: time.Second, Propose: 4 * time.Second,
		Prevote: 2 * time.Second, Precommit: 2 * time.Second, Delta: time.Second, MaxDrift: 15 * time.Second}
}

type step int

const (
	stepWait step = iota // between heights
	stepPropose
	stepPrevote
	stepPrecommit
)

// Engine runs consensus for one validator (or follows, with a nil Signer).
type Engine struct {
	cfg    Config
	b      Backend
	signer Signer
	log    *slog.Logger

	mu     sync.Mutex
	events chan func()
	stop   chan struct{}

	// Per height.
	height       int64
	state        *chain.State
	weights      map[qlm.PubKey]qlm.Amount
	total        qlm.Amount
	round        int32
	step         step
	lockedRound  int32
	lockedBlock  *chain.Block
	validRound   int32
	validBlock   *chain.Block
	proposals    map[int32]*Proposal
	valid        map[qlm.Hash]*chain.State // validation results by block hash; nil if invalid
	votes        map[voteKey]map[qlm.PubKey]*chain.Vote
	ils          map[qlm.PubKey]*InclusionList
	ilsAtPropose map[int32]map[qlm.PubKey]*InclusionList
	done         map[string]bool // "first time" rule flags
	future       []Message       // messages for later heights
	evidence     map[qlm.PubKey]chain.Evidence
	roundStart   time.Time
}

type voteKey struct {
	typ   chain.VoteType
	round int32
}

// New creates an engine.
func New(cfg Config, b Backend, signer Signer, log *slog.Logger) *Engine {
	if log == nil {
		log = slog.Default()
	}
	return &Engine{cfg: cfg, b: b, signer: signer, log: log, events: make(chan func(), 1024),
		stop: make(chan struct{}), evidence: map[qlm.PubKey]chain.Evidence{}}
}

// Start runs the engine until Stop.
func (e *Engine) Start() {
	e.do(func() { e.newHeight(0) })
	go func() {
		for {
			select {
			case f := <-e.events:
				e.mu.Lock()
				f()
				e.mu.Unlock()
			case <-e.stop:
				return
			}
		}
	}()
}

// Stop halts the engine.
func (e *Engine) Stop() { close(e.stop) }

func (e *Engine) do(f func()) {
	select {
	case e.events <- f:
	case <-e.stop:
	}
}

func (e *Engine) after(d time.Duration, f func()) {
	time.AfterFunc(d, func() { e.do(f) })
}

// Receive handles a gossiped message. It reports whether the message was
// new and valid enough to relay.
func (e *Engine) Receive(m Message) {
	e.do(func() { e.receive(m) })
}

// Height is the height being decided.
func (e *Engine) Height() int64 {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.height
}

// Synced tells the engine the backend's state moved on (by sync).
func (e *Engine) Synced() {
	e.do(func() {
		if e.b.State().Height+1 > e.height {
			e.newHeight(0)
		}
	})
}

func (e *Engine) newHeight(wait time.Duration) {
	e.state = e.b.State()
	e.height = e.state.Height + 1
	e.weights, e.total = e.state.Weights()
	e.round, e.step = 0, stepWait
	e.lockedRound, e.validRound = -1, -1
	e.lockedBlock, e.validBlock = nil, nil
	e.proposals = map[int32]*Proposal{}
	e.valid = map[qlm.Hash]*chain.State{}
	e.votes = map[voteKey]map[qlm.PubKey]*chain.Vote{}
	e.ils = map[qlm.PubKey]*InclusionList{}
	e.ilsAtPropose = map[int32]map[qlm.PubKey]*InclusionList{}
	e.done = map[string]bool{}
	h := e.height
	// Publish this validator's inclusion list for the height.
	if e.signer != nil && e.inILCommittee(e.signer.PubKey()) {
		l := &InclusionList{ChainID: e.state.Params.ChainID, Height: h, Key: e.signer.PubKey(),
			Txs: e.b.Pending(MaxInclusionListTxs)}
		if len(l.Txs) > 0 && e.signer.SignInclusionList(l) == nil {
			e.ils[l.Key] = l
			e.b.Broadcast(Message{InclusionList: l})
		}
	}
	future := e.future
	e.future = nil
	for _, m := range future {
		e.receive(m)
	}
	e.after(wait, func() {
		if e.height == h && e.step == stepWait {
			e.startRound(0)
		}
	})
}

// inILCommittee: the 16 largest stakes (ties by key) publish inclusion lists.
func (e *Engine) inILCommittee(k qlm.PubKey) bool {
	type kv struct {
		k qlm.PubKey
		v qlm.Amount
	}
	var all []kv
	for key, v := range e.weights {
		all = append(all, kv{key, v})
	}
	sort.Slice(all, func(i, j int) bool {
		if all[i].v != all[j].v {
			return all[i].v > all[j].v
		}
		return string(all[i].k[:]) < string(all[j].k[:])
	})
	for i := 0; i < len(all) && i < 16; i++ {
		if all[i].k == k {
			return true
		}
	}
	return false
}

func (e *Engine) startRound(r int32) {
	e.round, e.step = r, stepPropose
	e.roundStart = time.Now()
	h := e.height
	if e.signer != nil && e.state.ProposerAt(r) == e.signer.PubKey() {
		e.after(e.cfg.ILDelay, func() {
			if e.height != h || e.round != r || e.step != stepPropose {
				return
			}
			e.propose(r)
		})
	}
	e.after(e.cfg.Propose+time.Duration(r)*e.cfg.Delta, func() { e.onTimeoutPropose(h, r) })
	e.evaluate()
}

func (e *Engine) propose(r int32) {
	var blk *chain.Block
	vr := int32(-1)
	if e.validBlock != nil {
		c := *e.validBlock
		blk, vr = &c, e.validRound
	} else {
		var ev []chain.Evidence
		for _, x := range e.evidence {
			ev = append(ev, x)
		}
		var include []chain.Tx
		for _, l := range e.ils {
			include = append(include, l.Txs...)
		}
		var err error
		blk, err = e.b.Propose(r, time.Now(), ev, include)
		if err != nil {
			e.log.Error("propose", "height", e.height, "round", r, "err", err)
			return
		}
	}
	p := &Proposal{Block: *blk, ValidRound: vr, Round: r}
	if err := e.signer.SignProposal(p); err != nil {
		e.log.Error("sign proposal", "err", err)
		return
	}
	e.addProposal(p) // stores and broadcasts
	e.evaluate()
}

func (e *Engine) receive(m Message) {
	switch {
	case m.Proposal != nil:
		h := m.Proposal.Block.Header.Height
		if h > e.height {
			e.queueFuture(m, h)
			return
		}
		if h == e.height {
			e.addProposal(m.Proposal)
		}
	case m.Vote != nil:
		if m.Vote.Height > e.height {
			e.queueFuture(m, m.Vote.Height)
			return
		}
		if m.Vote.Height == e.height {
			e.addVote(m.Vote)
		}
	case m.InclusionList != nil:
		l := m.InclusionList
		if l.Height > e.height {
			e.queueFuture(m, l.Height)
			return
		}
		if l.Height != e.height || l.ChainID != e.state.Params.ChainID || len(l.Txs) > MaxInclusionListTxs {
			return
		}
		if _, ok := e.ils[l.Key]; ok || !e.inILCommittee(l.Key) || !qlm.Verify(l.Key, l.Digest(), l.Sig) {
			return
		}
		e.ils[l.Key] = l
		e.b.Broadcast(m)
	}
	e.evaluate()
}

func (e *Engine) queueFuture(m Message, h int64) {
	if len(e.future) < 10_000 {
		e.future = append(e.future, m)
	}
	if h > e.height {
		e.b.Behind(h)
	}
}

func (e *Engine) addProposal(p *Proposal) {
	if p.Round < 0 || p.ValidRound >= p.Round || p.Block.Header.Height != e.height {
		return
	}
	if _, ok := e.proposals[p.Round]; ok {
		return
	}
	proposer := e.state.ProposerAt(p.Round)
	if p.Block.Header.Producer != proposer && p.ValidRound < 0 {
		return
	}
	if !qlm.Verify(proposer, p.Digest(), p.Sig) {
		return
	}
	e.proposals[p.Round] = p
	// Record the inclusion lists we had when this proposal arrived; only
	// those bind the proposer.
	snap := map[qlm.PubKey]*InclusionList{}
	for k, l := range e.ils {
		snap[k] = l
	}
	e.ilsAtPropose[p.Round] = snap
	e.b.Broadcast(Message{Proposal: p})
}

func (e *Engine) addVote(v *chain.Vote) {
	if v.Round < 0 || (v.Type != chain.Prevote && v.Type != chain.Precommit) {
		return
	}
	if e.weights[v.Key] == 0 || !v.Verify(e.state.Params.ChainID) {
		return
	}
	k := voteKey{v.Type, v.Round}
	m := e.votes[k]
	if m == nil {
		m = map[qlm.PubKey]*chain.Vote{}
		e.votes[k] = m
	}
	if old, ok := m[v.Key]; ok {
		if old.Block != v.Block {
			if _, have := e.evidence[v.Key]; !have {
				e.evidence[v.Key] = chain.Evidence{A: *old, B: *v}
				e.log.Warn("equivocation", "key", v.Key, "height", v.Height, "round", v.Round)
			}
		}
		return
	}
	m[v.Key] = v
	e.b.Broadcast(Message{Vote: v})
}

// tally sums stake voting for each block hash in a step.
func (e *Engine) tally(t chain.VoteType, r int32) (byBlock map[qlm.Hash]qlm.Amount, any qlm.Amount) {
	byBlock = map[qlm.Hash]qlm.Amount{}
	for k, v := range e.votes[voteKey{t, r}] {
		w := e.weights[k]
		byBlock[v.Block] += w
		any += w
	}
	return
}

func (e *Engine) isValid(b *chain.Block) bool { return e.after_(b) != nil }

// after_ validates a block once and caches the state after it.
func (e *Engine) after_(b *chain.Block) *chain.State {
	h := b.Header.Hash()
	if s, ok := e.valid[h]; ok {
		return s
	}
	s, err := e.b.Validate(b)
	if err != nil {
		e.log.Warn("invalid proposal", "height", b.Header.Height, "round", b.Header.Round, "err", err)
		s = nil
	}
	e.valid[h] = s
	return s
}

// acceptable adds the prevote-only conditions: a sane time, and no
// transaction from a binding inclusion list left out while there was room.
func (e *Engine) acceptable(p *Proposal) bool {
	b := &p.Block
	if time.Unix(b.Header.Time, 0).After(time.Now().Add(e.cfg.MaxDrift)) {
		return false
	}
	if len(b.Txs) >= e.state.Params.MaxTxsPerBlock {
		return true
	}
	after := e.after_(b)
	if after == nil {
		return false
	}
	in := map[qlm.Hash]bool{}
	for i := range b.Txs {
		in[b.Txs[i].ID()] = true
	}
	for _, l := range e.ilsAtPropose[p.Round] {
		for i := range l.Txs {
			tx := &l.Txs[i]
			if in[tx.ID()] {
				continue
			}
			if _, err := after.CheckTx(tx); err == nil {
				e.log.Warn("proposal omits a listed transaction", "height", e.height, "round", p.Round, "tx", tx.ID())
				return false
			}
		}
	}
	return true
}

func (e *Engine) vote(t chain.VoteType, block qlm.Hash) {
	if e.signer == nil {
		return
	}
	v := &chain.Vote{Type: t, Height: e.height, Round: e.round, Block: block}
	if err := e.signer.SignVote(v); err != nil {
		e.log.Error("refused to sign", "err", err)
		return
	}
	e.addVote(v) // stores and broadcasts
}

func (e *Engine) once(key string) bool {
	if e.done[key] {
		return false
	}
	e.done[key] = true
	return true
}

func rk(name string, r int32) string { return name + "/" + strconv.Itoa(int(r)) }

// evaluate applies every rule of the algorithm until none fires.
func (e *Engine) evaluate() {
	for e.evaluateOnce() {
	}
}

func (e *Engine) evaluateOnce() bool {
	if e.step == stepWait {
		// Even between heights, a commit for this height can arrive.
		return e.tryDecide()
	}
	r := e.round

	// Lines 22-27: a fresh proposal in our round.
	if p := e.proposals[r]; p != nil && e.step == stepPropose && p.ValidRound == -1 {
		hash := p.Block.Header.Hash()
		if e.isValid(&p.Block) && e.acceptable(p) && (e.lockedRound == -1 || e.lockedBlock.Header.Hash() == hash) {
			e.vote(chain.Prevote, hash)
		} else {
			e.vote(chain.Prevote, qlm.Hash{})
		}
		e.step = stepPrevote
		return true
	}
	// Lines 28-33: a re-proposal of a block that had a polka in round vr.
	if p := e.proposals[r]; p != nil && e.step == stepPropose && p.ValidRound >= 0 && p.ValidRound < r {
		hash := p.Block.Header.Hash()
		by, _ := e.tally(chain.Prevote, p.ValidRound)
		if MoreThanTwoThirds(by[hash], e.total) {
			if e.isValid(&p.Block) && (e.lockedRound <= p.ValidRound || e.lockedBlock.Header.Hash() == hash) {
				e.vote(chain.Prevote, hash)
			} else {
				e.vote(chain.Prevote, qlm.Hash{})
			}
			e.step = stepPrevote
			return true
		}
	}
	// Lines 34-35: any polka, schedule the prevote timeout.
	if _, anyPre := e.tally(chain.Prevote, r); e.step == stepPrevote && MoreThanTwoThirds(anyPre, e.total) && e.once(rk("prevote-timeout", r)) {
		h := e.height
		e.after(e.cfg.Prevote+time.Duration(r)*e.cfg.Delta, func() { e.onTimeoutPrevote(h, r) })
	}
	// Lines 36-43: a polka for the proposal in our round.
	if p := e.proposals[r]; p != nil && e.step >= stepPrevote {
		hash := p.Block.Header.Hash()
		by, _ := e.tally(chain.Prevote, r)
		if MoreThanTwoThirds(by[hash], e.total) && e.isValid(&p.Block) && e.once(rk("polka", r)) {
			if e.step == stepPrevote {
				blk := p.Block
				e.lockedBlock, e.lockedRound = &blk, r
				e.vote(chain.Precommit, hash)
				e.step = stepPrecommit
			}
			blk := p.Block
			e.validBlock, e.validRound = &blk, r
			return true
		}
	}
	// Lines 44-46: a polka for nil.
	if e.step == stepPrevote {
		by, _ := e.tally(chain.Prevote, r)
		if MoreThanTwoThirds(by[qlm.Hash{}], e.total) {
			e.vote(chain.Precommit, qlm.Hash{})
			e.step = stepPrecommit
			return true
		}
	}
	// Lines 47-48: any 2/3 of precommits, schedule the precommit timeout.
	if _, anyPc := e.tally(chain.Precommit, r); MoreThanTwoThirds(anyPc, e.total) && e.once(rk("precommit-timeout", r)) {
		h := e.height
		e.after(e.cfg.Precommit+time.Duration(r)*e.cfg.Delta, func() { e.onTimeoutPrecommit(h, r) })
	}
	// Lines 49-54: decide.
	if e.tryDecide() {
		return true
	}
	// A commit for a block we never saw proposed: fetch it from peers.
	for k, m := range e.votes {
		if k.typ != chain.Precommit {
			continue
		}
		by := map[qlm.Hash]qlm.Amount{}
		for key, v := range m {
			by[v.Block] += e.weights[key]
		}
		for hash, w := range by {
			if !hash.IsZero() && MoreThanTwoThirds(w, e.total) && !e.haveProposal(hash) && e.once("behind/"+hash.String()) {
				e.b.Behind(e.height + 1)
			}
		}
	}
	// Lines 55-56: f+1 of stake in a later round: skip ahead.
	for k := range e.votes {
		if k.round <= r {
			continue
		}
		var w qlm.Amount
		seen := map[qlm.PubKey]bool{}
		for _, t := range []chain.VoteType{chain.Prevote, chain.Precommit} {
			for key := range e.votes[voteKey{t, k.round}] {
				if !seen[key] {
					seen[key] = true
					w += e.weights[key]
				}
			}
		}
		if MoreThanOneThird(w, e.total) {
			e.startRound(k.round)
			return true
		}
	}
	return false
}

func (e *Engine) tryDecide() bool {
	for r, p := range e.proposals {
		hash := p.Block.Header.Hash()
		for cr := r; cr <= e.maxVoteRound(); cr++ {
			by, _ := e.tally(chain.Precommit, cr)
			if !MoreThanTwoThirds(by[hash], e.total) || !e.isValid(&p.Block) {
				continue
			}
			blk := p.Block
			blk.CommitRound = cr
			blk.Votes = nil
			for _, v := range e.votes[voteKey{chain.Precommit, cr}] {
				if v.Block == hash {
					blk.Votes = append(blk.Votes, *v)
				}
			}
			sort.Slice(blk.Votes, func(i, j int) bool { return string(blk.Votes[i].Key[:]) < string(blk.Votes[j].Key[:]) })
			if err := e.b.Commit(&blk); err != nil {
				e.log.Error("commit failed", "height", e.height, "err", err)
				return false
			}
			// Evidence that made it into the block is spent.
			for _, ev := range blk.Evidence {
				delete(e.evidence, ev.A.Key)
			}
			e.newHeight(e.cfg.Interval)
			return true
		}
	}
	return false
}

func (e *Engine) haveProposal(hash qlm.Hash) bool {
	for _, p := range e.proposals {
		if p.Block.Header.Hash() == hash {
			return true
		}
	}
	return false
}

func (e *Engine) maxVoteRound() int32 {
	m := int32(0)
	for k := range e.votes {
		m = max(m, k.round)
	}
	return m
}

func (e *Engine) onTimeoutPropose(h int64, r int32) {
	if e.height == h && e.round == r && e.step == stepPropose {
		e.vote(chain.Prevote, qlm.Hash{})
		e.step = stepPrevote
		e.evaluate()
	}
}

func (e *Engine) onTimeoutPrevote(h int64, r int32) {
	if e.height == h && e.round == r && e.step == stepPrevote {
		e.vote(chain.Precommit, qlm.Hash{})
		e.step = stepPrecommit
		e.evaluate()
	}
}

func (e *Engine) onTimeoutPrecommit(h int64, r int32) {
	if e.height == h && e.round == r {
		e.startRound(r + 1)
	}
}

// MoreThanTwoThirds and MoreThanOneThird are re-exported for brevity.
var (
	MoreThanTwoThirds = chain.MoreThanTwoThirds
	MoreThanOneThird  = chain.MoreThanOneThird
)

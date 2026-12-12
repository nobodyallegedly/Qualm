package chain

import (
	"errors"
	"fmt"
	"math/big"
	"slices"
	"sort"

	"github.com/btcsuite/btcd/btcec/v2/schnorr"
	"github.com/btcsuite/btcd/chaincfg/chainhash"
	"github.com/btcsuite/btcd/wire"

	"github.com/nobodyallegedly/qualm/btc"
	"github.com/nobodyallegedly/qualm/decay"
	"github.com/nobodyallegedly/qualm/qlm"
)

// Params are fixed at genesis. Changing any of them is a hard fork.
type Params struct {
	ChainID      string `json:"chain_id"`
	GenesisTime  int64  `json:"genesis_time"`
	BlockSeconds int64  `json:"block_seconds"` // 60

	// BTCStartHeight is the Bitcoin height the chain starts from: in-transaction
	// claims are read from the blocks after it.
	BTCStartHeight int64 `json:"btc_start_height"`
	// ClaimDepth is how many confirmations a Bitcoin block needs before its
	// claims are minted (100, as for a coinbase).
	ClaimDepth int64 `json:"claim_depth"`
	// MaxBTCBlocksPerBlock bounds how far one Qualm block may advance through
	// Bitcoin, so catching up is spread over several blocks.
	MaxBTCBlocksPerBlock int64 `json:"max_btc_blocks_per_block"`
	MaxTxsPerBlock       int   `json:"max_txs_per_block"`
	// UnbondingBlocks is how long unstaked QLM stays slashable and locked,
	// and how old evidence of equivocation may be.
	UnbondingBlocks int64 `json:"unbonding_blocks"`

	// FounderPPM is the founder's share φ, in millionths of each claim,
	// minted on top of the claim to FounderKey. It is printed in every header.
	FounderPPM uint32     `json:"founder_ppm"`
	FounderKey qlm.PubKey `json:"founder_key"`

	// BTCHistory is the SHA-256 of the file giving median fee rates and
	// weights for Bitcoin blocks before the index starts (btc.History), so
	// claims on older transactions can be capped. Zero means none.
	BTCHistory qlm.Hash `json:"btc_history"`

	// Decay is the adaptive decay rule. Its rate starts at the ceiling.
	Decay decay.Rule `json:"decay"`

	// Bootstrap produces blocks while no QLM is staked: at genesis, there is
	// nothing to stake.
	Bootstrap qlm.PubKey `json:"bootstrap"`
}

// DefaultParams are mainnet's parameters, less the keys and start height.
func DefaultParams() Params {
	return Params{ChainID: "qualm", BlockSeconds: 60, ClaimDepth: 100, MaxBTCBlocksPerBlock: 6, MaxTxsPerBlock: 5000,
		UnbondingBlocks: 2 * decay.BlocksPerWeek,
		Decay:           decay.DefaultRule()}
}

// Claims is a validator's view of Bitcoin: final blocks and their claims.
type Claims interface {
	Final() int64
	Get(height int64) (*btc.Scanned, bool)
	ReferenceRate(height int64) int64
	HeaderAt(height int64) (wire.BlockHeader, error)
	WeightAt(height int64) (int64, bool)
}

// Totals are running sums since genesis.
type Totals struct {
	Minted    qlm.Amount `json:"minted"`
	Founder   qlm.Amount `json:"founder"`
	Fees      qlm.Amount `json:"fees_destroyed"`
	Decayed   qlm.Amount `json:"decayed"`
	Rebates   qlm.Amount `json:"rebates"`
	Remainder qlm.Amount `json:"remainder"`
	BTCFees   int64      `json:"btc_fees_claimed"` // sats of Bitcoin fee claimed, before the cap
	// MintedNominal is what Minted would have been without decay from
	// origin: the capped fees claimed, in pangs. The difference was never
	// created.
	MintedNominal qlm.Amount `json:"minted_nominal"`
	// MintedHalfEmpty is the part of Minted claimed from Bitcoin blocks less
	// than half full, where the cap is weakest.
	MintedHalfEmpty qlm.Amount `json:"minted_half_empty"`
	// Slashed is stake destroyed for equivocation.
	Slashed qlm.Amount `json:"slashed"`
}

// ClaimRecord says where a Bitcoin transaction's claim was minted.
type ClaimRecord struct {
	Height int64    `json:"height"` // Qualm height
	Mint   qlm.Hash `json:"mint"`
}

// State is the ledger after a block.
type State struct {
	Params    Params
	Height    int64
	Tip       qlm.Hash
	Time      int64
	BTCHeight int64
	UTXOs     map[OutPoint]*UTXO
	Supply    qlm.Amount
	Claimed   map[chainhash.Hash]ClaimRecord
	// ClaimedInputs records after-the-fact claims, one per input.
	ClaimedInputs map[btc.InputRef]ClaimRecord
	// Punished records equivocations already slashed.
	Punished map[evidenceKey]int64
	Totals   Totals

	// Decay: the weekly rate in force, its per-block λ in Q64 nats, the index
	// D after this block, and the last measured use.
	DecayPPM uint32
	Lambda   uint64
	D        decay.Index
	LastUse  uint64
	// Fees minus rebates destroyed in the current week so far, and in each
	// of the three weeks before it. Updates fall on week boundaries and the
	// window is four weeks, so these sum to exactly the window.
	WeekDestroyed qlm.Amount
	PastDestroyed [3]qlm.Amount
	// Segments are the decay rates in force since genesis, one per weekly
	// update, for decaying claimed fees from their origin.
	Segments []RateSegment
}

// Genesis returns the genesis block and the state after it. The genesis
// block contains no coins.
func Genesis(p Params) (*State, *Block) {
	b := &Block{Header: Header{
		ChainID: p.ChainID, Height: 0, Time: p.GenesisTime, BTCHeight: p.BTCStartHeight,
		FounderPPM: p.FounderPPM, FounderKey: p.FounderKey,
		DecayPPM: p.Decay.CeilingPPM, NextDecayPPM: p.Decay.CeilingPPM,
	}}
	b.Header.BodyRoot = b.BodyRoot()
	b.Header.UTXORoot = utxoRoot(nil)
	s := &State{
		Params: p, Height: 0, Tip: b.Header.Hash(), Time: p.GenesisTime, BTCHeight: p.BTCStartHeight,
		UTXOs: map[OutPoint]*UTXO{}, Claimed: map[chainhash.Hash]ClaimRecord{},
		ClaimedInputs: map[btc.InputRef]ClaimRecord{}, Punished: map[evidenceKey]int64{},
		DecayPPM: p.Decay.CeilingPPM, Lambda: decay.Lambda(p.Decay.CeilingPPM),
		Segments: []RateSegment{{Height: 1, Time: p.GenesisTime, Lambda: decay.Lambda(p.Decay.CeilingPPM)}},
	}
	return s, b
}

// Clone copies the state so a block can be tried without harming it.
func (s *State) Clone() *State {
	c := *s
	c.UTXOs = make(map[OutPoint]*UTXO, len(s.UTXOs))
	for k, v := range s.UTXOs {
		c.UTXOs[k] = v // UTXOs are never mutated in place
	}
	c.Claimed = make(map[chainhash.Hash]ClaimRecord, len(s.Claimed))
	for k, v := range s.Claimed {
		c.Claimed[k] = v
	}
	c.Punished = make(map[evidenceKey]int64, len(s.Punished))
	for k, v := range s.Punished {
		c.Punished[k] = v
	}
	c.ClaimedInputs = make(map[btc.InputRef]ClaimRecord, len(s.ClaimedInputs))
	for k, v := range s.ClaimedInputs {
		c.ClaimedInputs[k] = v
	}
	return &c
}

// ValueAt is what an output is worth when the decay index is d.
func (u *UTXO) ValueAt(d decay.Index) qlm.Amount { return decay.Value(u.Value, u.D, d) }

// Value is what an output is worth now.
func (s *State) Value(u *UTXO) qlm.Amount { return u.ValueAt(s.D) }

// ValueInAYear is what an output will be worth in a year at the current rate.
func (s *State) ValueInAYear(u *UTXO) qlm.Amount {
	return u.ValueAt(s.D.AddN(s.Lambda, decay.BlocksPerYear))
}

// Validator is a key with stake.
type Validator struct {
	Key   qlm.PubKey `json:"key"`
	Stake qlm.Amount `json:"stake"`
}

// Validators returns stake by key, valued at the state's height, sorted by key.
func (s *State) Validators() []Validator {
	m := map[qlm.PubKey]qlm.Amount{}
	for _, u := range s.UTXOs {
		if u.Kind == Stake {
			m[u.Key] += s.Value(u)
		}
	}
	var vs []Validator
	for k, v := range m {
		if v > 0 {
			vs = append(vs, Validator{k, v})
		}
	}
	sort.Slice(vs, func(i, j int) bool { return compareHash(qlm.Hash(vs[i].Key), qlm.Hash(vs[j].Key)) < 0 })
	return vs
}

// Proposal is what a producer chooses; everything else in a block follows
// from it and the previous state.
type Proposal struct {
	Time      int64
	Producer  qlm.PubKey
	BTCHeight int64
	Txs       []Tx
	Claims    []btc.InputClaim
	Evidence  []Evidence
	Round     int32
}

// ErrTx wraps a reason a transaction is invalid in a block.
type ErrTx struct {
	Index int
	Err   error
}

func (e *ErrTx) Error() string { return fmt.Sprintf("tx %d: %v", e.Index, e.Err) }

// Build applies a proposal to a copy of s and returns the resulting unsigned
// block and state. If strict is false, invalid transactions are dropped
// instead of failing the block, which is how producers assemble blocks.
func (s *State) Build(p Proposal, claims Claims, strict bool) (*Block, *State, error) {
	n := s.Clone()
	h := s.Height + 1
	if p.Time <= s.Time {
		return nil, nil, errors.New("block time must be after its parent's")
	}
	if p.BTCHeight < s.BTCHeight || p.BTCHeight-s.BTCHeight > s.Params.MaxBTCBlocksPerBlock {
		return nil, nil, fmt.Errorf("bitcoin height %d out of range after %d", p.BTCHeight, s.BTCHeight)
	}
	if p.BTCHeight > s.BTCHeight && (claims == nil || p.BTCHeight > claims.Final()) {
		return nil, nil, fmt.Errorf("bitcoin block %d is not final here yet", p.BTCHeight)
	}
	if len(p.Claims) > MaxClaimsPerBlock {
		if strict {
			return nil, nil, errors.New("too many claims")
		}
		p.Claims = p.Claims[:MaxClaimsPerBlock]
	}
	if len(p.Txs) > s.Params.MaxTxsPerBlock {
		if strict {
			return nil, nil, errors.New("too many transactions")
		}
		p.Txs = p.Txs[:s.Params.MaxTxsPerBlock]
	}

	// 1. Decay. The index advances by this week's λ, every output is
	//    revalued, and what they lost is the pot. Outputs worth less than one
	//    pang are removed.
	d := s.D.Add(s.Lambda)
	memo := decay.Memo{}
	var after qlm.Amount
	for op, u := range n.UTXOs {
		v := memo.Value(u.Value, u.D, d)
		if v == 0 {
			delete(n.UTXOs, op)
			continue
		}
		after += v
	}
	pot := s.Supply - after
	if pot < 0 {
		return nil, nil, errors.New("decay increased value")
	}

	// 1b. Evidence of equivocation destroys the signer's stake and unbonding
	//     stake, before any transaction can move it.
	var slashed qlm.Amount
	var evidence []Evidence
	if len(p.Evidence) > MaxEvidencePerBlock && strict {
		return nil, nil, errors.New("too much evidence")
	}
	for i := range p.Evidence {
		e := &p.Evidence[i]
		amt, err := n.slash(e, h, d, memo)
		if err != nil {
			if strict {
				return nil, nil, fmt.Errorf("evidence %d: %w", i, err)
			}
			continue
		}
		slashed += amt
		after -= amt
		evidence = append(evidence, *e)
		if len(evidence) == MaxEvidencePerBlock {
			break
		}
	}

	// 2. Transactions. Inputs count at their decayed value; fees are destroyed.
	b := &Block{Evidence: evidence}
	var fees []qlm.Amount
	var feeTotal qlm.Amount
	type created struct {
		op OutPoint
		u  *UTXO
	}
	var outs []created
	for i := range p.Txs {
		tx := &p.Txs[i]
		fee, err := n.checkTx(tx, h, d, memo)
		if err != nil {
			if strict {
				return nil, nil, &ErrTx{i, err}
			}
			continue
		}
		for _, in := range tx.Inputs {
			delete(n.UTXOs, in.Prev)
		}
		id := tx.ID()
		for j, o := range tx.Outputs {
			outs = append(outs, created{OutPoint{id, uint32(j)}, &UTXO{o, h, d}})
		}
		b.Txs = append(b.Txs, *tx)
		fees = append(fees, fee)
		feeTotal += fee
	}

	// 3. Mints for every in-transaction claim in the Bitcoin blocks passed.
	var minted, founder, nominal qlm.Amount
	for bh := s.BTCHeight + 1; bh <= p.BTCHeight; bh++ {
		sc, ok := claims.Get(bh)
		if !ok {
			return nil, nil, fmt.Errorf("bitcoin block %d missing from index", bh)
		}
		var mtp int64
		if len(sc.Claims) > 0 {
			var err error
			if mtp, err = MedianTimePast(claims, bh); err != nil {
				return nil, nil, err
			}
		}
		for _, f := range sc.Claims {
			if _, dup := n.Claimed[f.Txid]; dup {
				continue
			}
			m := Mint{Claim: f, Reference: claims.ReferenceRate(f.BTCHeight), Origin: mtp}
			m.Cap = qlm.Amount(btc.Cap(f.VSize, m.Reference))
			m.Nominal = min(qlm.Amount(f.Fee), m.Cap)
			if _, err := schnorr.ParsePubKey(f.Key[:]); err != nil {
				m.Nominal = 0 // the claim names no spendable key; it is used up
			}
			m.Amount = s.originValue(m.Nominal, mtp, d)
			if !s.Params.FounderKey.IsZero() {
				m.Founder = mulDiv(m.Amount, qlm.Amount(s.Params.FounderPPM), 1_000_000)
			}
			id := m.ID()
			if m.Amount > 0 {
				outs = append(outs, created{OutPoint{id, 0}, &UTXO{Output{Value: m.Amount, Key: f.Key}, h, d}})
			}
			if m.Founder > 0 {
				outs = append(outs, created{OutPoint{id, 1}, &UTXO{Output{Value: m.Founder, Key: s.Params.FounderKey}, h, d}})
			}
			n.Claimed[f.Txid] = ClaimRecord{h, id}
			n.Totals.BTCFees += f.Fee
			minted += m.Amount
			nominal += m.Nominal
			founder += m.Founder
			if f.BlockWeight*2 < btc.MaxBlockWeight {
				n.Totals.MintedHalfEmpty += m.Amount
			}
			b.Mints = append(b.Mints, m)
		}
	}

	// 3b. After-the-fact claims on single inputs, proven by BIP-322.
	for i := range p.Claims {
		c := &p.Claims[i]
		m, err := s.checkClaim(c, claims, p.BTCHeight, d)
		if err != nil {
			if strict {
				return nil, nil, fmt.Errorf("claim %d: %w", i, err)
			}
			continue
		}
		id := InputMintID(m.Ref)
		if m.Amount > 0 {
			outs = append(outs, created{OutPoint{id, 0}, &UTXO{Output{Value: m.Amount, Key: m.Key}, h, d}})
		}
		if m.Founder > 0 {
			outs = append(outs, created{OutPoint{id, 1}, &UTXO{Output{Value: m.Founder, Key: s.Params.FounderKey}, h, d}})
		}
		n.ClaimedInputs[m.Ref] = ClaimRecord{h, id}
		n.Totals.BTCFees += int64(mulDiv(qlm.Amount(m.Fee), qlm.Amount(m.InputValue), qlm.Amount(m.TotalIn)))
		if w, ok := claims.WeightAt(m.BTCHeight); ok && w*2 < btc.MaxBlockWeight {
			n.Totals.MintedHalfEmpty += m.Amount
		}
		minted += m.Amount
		nominal += m.Nominal
		founder += m.Founder
		b.Claims = append(b.Claims, *c)
		b.InputMints = append(b.InputMints, *m)
	}

	// 4. Settlement: rebates strictly below each fee, never above half of it,
	//    and the remainder of the pot to the producer.
	var rebates qlm.Amount
	for i, f := range fees {
		r := min(f/2, mulDiv(pot, f, feeTotal))
		rebates += r
		b.TxFees = append(b.TxFees, f)
		b.TxRebates = append(b.TxRebates, r)
		if r > 0 {
			b.Settlement = append(b.Settlement, Output{Value: r, Key: b.Txs[i].RebateTo})
		}
	}
	remainder := pot - rebates
	if remainder > 0 {
		b.Settlement = append(b.Settlement, Output{Value: remainder, Key: p.Producer})
	}
	sid := SettlementID(h)
	for j, o := range b.Settlement {
		outs = append(outs, created{OutPoint{sid, uint32(j)}, &UTXO{o, h, d}})
	}
	for _, c := range outs {
		n.UTXOs[c.op] = c.u
	}

	// 5. The ledger.
	n.Supply = s.Supply - feeTotal - slashed + minted + founder
	n.Totals.Slashed += slashed
	n.Height, n.Time, n.BTCHeight = h, p.Time, p.BTCHeight
	n.Totals.Minted += minted
	n.Totals.MintedNominal += nominal
	n.Totals.Founder += founder
	n.Totals.Fees += feeTotal
	n.Totals.Decayed += pot
	n.Totals.Rebates += rebates
	n.Totals.Remainder += remainder
	// 6. The decay rate: once a week, measure use over the last four weeks
	//    and move the rate toward its target, from the next block on.
	n.D = d
	n.WeekDestroyed += feeTotal - rebates
	var use uint64
	if h%decay.BlocksPerWeek == 0 {
		span := min(int64(decay.Window), h)
		destroyed := n.WeekDestroyed + n.PastDestroyed[0] + n.PastDestroyed[1] + n.PastDestroyed[2]
		n.PastDestroyed = [3]qlm.Amount{n.WeekDestroyed, n.PastDestroyed[0], n.PastDestroyed[1]}
		n.WeekDestroyed = 0
		use = decay.Use(destroyed, n.Supply, span)
		n.LastUse = use
		n.DecayPPM = s.Params.Decay.Next(s.DecayPPM, use)
		n.Lambda = decay.Lambda(n.DecayPPM)
		// A new slice: sibling proposals at this height must not share one.
		n.Segments = append(slices.Clip(s.Segments), RateSegment{Height: h + 1, Time: p.Time, D: d, Lambda: n.Lambda})
	}

	var staked, check qlm.Amount
	for _, u := range n.UTXOs {
		v := memo.Value(u.Value, u.D, d)
		check += v
		if u.Kind == Stake {
			staked += v
		}
	}
	if check != n.Supply {
		return nil, nil, fmt.Errorf("ledger does not balance: outputs %d, supply %d", check, n.Supply)
	}
	b.Header = Header{
		ChainID: s.Params.ChainID, Height: h, Prev: s.Tip, Time: p.Time,
		BTCHeight: p.BTCHeight, Producer: p.Producer,
		Pot: pot, Rebates: rebates, Remainder: remainder, Fees: feeTotal,
		Minted: minted, MintedNominal: nominal, Founder: founder, Supply: n.Supply, Staked: staked, Slashed: slashed, Round: p.Round,
		FounderPPM: s.Params.FounderPPM, FounderKey: s.Params.FounderKey,
		DecayPPM: s.DecayPPM, D: d, Use: use, NextDecayPPM: n.DecayPPM,
	}
	b.Header.BodyRoot = b.BodyRoot()
	b.Header.UTXORoot = utxoRoot(n.UTXOs)
	n.Tip = b.Header.Hash()
	return b, n, nil
}

// MaxEvidencePerBlock bounds the evidence in one block.
const MaxEvidencePerBlock = 100

// slash validates evidence against the state at height h and destroys the
// offender's stake and unbonding outputs, returning their value at index d.
func (s *State) slash(e *Evidence, h int64, d decay.Index, memo decay.Memo) (qlm.Amount, error) {
	if err := e.Validate(s.Params.ChainID); err != nil {
		return 0, err
	}
	if e.A.Height >= h {
		return 0, errors.New("evidence is from the future")
	}
	if e.A.Height < h-s.Params.UnbondingBlocks {
		return 0, errors.New("evidence is older than the unbonding period")
	}
	if _, done := s.Punished[e.id()]; done {
		return 0, errors.New("already slashed for this equivocation")
	}
	var amt qlm.Amount
	for op, u := range s.UTXOs {
		if u.Key == e.A.Key && (u.Kind == Stake || u.Kind == Unbonding) {
			amt += memo.Value(u.Value, u.D, d)
			delete(s.UTXOs, op)
		}
	}
	if amt == 0 {
		return 0, errors.New("offender has no stake left to slash")
	}
	s.Punished[e.id()] = h
	return amt, nil
}

// MaxClaimsPerBlock bounds the after-the-fact claims in one block.
const MaxClaimsPerBlock = 200

// checkClaim validates an after-the-fact claim against the state and
// Bitcoin, and computes what it mints: the input's value-weighted share of
// min(fee, cap).
//
// A claim's transaction must be in a Bitcoin block at or below btcHeight,
// the height the block has processed Bitcoin through, so the depth rule
// depends on the chain and not on how far a validator's own node has synced.
func (s *State) checkClaim(c *btc.InputClaim, claims Claims, btcHeight int64, d decay.Index) (*InputMint, error) {
	if claims == nil {
		return nil, errors.New("no view of Bitcoin")
	}
	if _, err := schnorr.ParsePubKey(c.Key[:]); err != nil {
		return nil, errors.New("claim key is not a valid public key")
	}
	if c.Tx.Height > btcHeight {
		return nil, fmt.Errorf("bitcoin block %d is not yet %d deep as of Bitcoin height %d", c.Tx.Height, s.Params.ClaimDepth, btcHeight)
	}
	v, err := c.Verify(claims)
	if err != nil {
		return nil, err
	}
	if _, dup := s.ClaimedInputs[v.Ref]; dup {
		return nil, errors.New("input already claimed")
	}
	if _, dup := s.Claimed[v.Ref.Txid]; dup {
		return nil, errors.New("transaction already claimed in full")
	}
	m := &InputMint{Ref: v.Ref, BTCHeight: v.Height, Fee: v.Fee, VSize: v.VSize,
		InputValue: v.InputValue, TotalIn: v.TotalIn, Key: c.Key, Reference: claims.ReferenceRate(v.Height)}
	m.Cap = qlm.Amount(btc.Cap(v.VSize, m.Reference))
	m.Nominal = mulDiv(min(qlm.Amount(v.Fee), m.Cap), qlm.Amount(v.InputValue), qlm.Amount(v.TotalIn))
	if m.Origin, err = MedianTimePast(claims, v.Height); err != nil {
		return nil, err
	}
	m.Amount = s.originValue(m.Nominal, m.Origin, d)
	if !s.Params.FounderKey.IsZero() {
		m.Founder = mulDiv(m.Amount, qlm.Amount(s.Params.FounderPPM), 1_000_000)
	}
	return m, nil
}

// CheckClaim validates an after-the-fact claim for the next block and
// returns what it would mint.
func (s *State) CheckClaim(c *btc.InputClaim, claims Claims) (*InputMint, error) {
	return s.checkClaim(c, claims, s.BTCHeight, s.D.Add(s.Lambda))
}

// originValue decays a claimed fee from its Bitcoin median time t to index d.
func (s *State) originValue(nominal qlm.Amount, t int64, d decay.Index) qlm.Amount {
	return OriginValue(nominal, s.Segments, s.Params.GenesisTime, decay.Lambda(s.Params.Decay.CeilingPPM), t, d)
}

// checkTx validates a transaction against the state at height h and decay
// index d (after this block's decay and earlier transactions) and returns its
// fee.
func (s *State) checkTx(tx *Tx, h int64, d decay.Index, memo decay.Memo) (qlm.Amount, error) {
	if len(tx.Inputs) == 0 {
		return 0, errors.New("no inputs")
	}
	if tx.Expiry != 0 && h > tx.Expiry {
		return 0, errors.New("expired")
	}
	if _, err := schnorr.ParsePubKey(tx.RebateTo[:]); err != nil {
		return 0, errors.New("rebate key is not a valid public key")
	}
	id := tx.ID()
	seen := map[OutPoint]bool{}
	var in, out qlm.Amount
	spendsStake := false
	for _, inp := range tx.Inputs {
		if seen[inp.Prev] {
			return 0, errors.New("input spent twice")
		}
		seen[inp.Prev] = true
		u, ok := s.UTXOs[inp.Prev]
		if !ok {
			return 0, fmt.Errorf("input %s:%d is not unspent", inp.Prev.Tx, inp.Prev.Index)
		}
		if !qlm.Verify(u.Key, id, inp.Sig) {
			return 0, fmt.Errorf("bad signature on input %s:%d", inp.Prev.Tx, inp.Prev.Index)
		}
		switch u.Kind {
		case Stake:
			spendsStake = true
		case Unbonding:
			if h <= u.Until {
				return 0, fmt.Errorf("input %s:%d is unbonding until height %d", inp.Prev.Tx, inp.Prev.Index, u.Until)
			}
		}
		in += memo.Value(u.Value, u.D, d)
	}
	for _, o := range tx.Outputs {
		if o.Value <= 0 {
			return 0, errors.New("output value must be positive")
		}
		switch o.Kind {
		case Plain:
			if spendsStake {
				return 0, errors.New("stake can only be spent into stake or unbonding outputs")
			}
			if o.Until != 0 {
				return 0, errors.New("only unbonding outputs have an until height")
			}
		case Stake:
			if o.Until != 0 {
				return 0, errors.New("only unbonding outputs have an until height")
			}
		case Unbonding:
			if o.Until < h+s.Params.UnbondingBlocks {
				return 0, fmt.Errorf("unbonding must last until at least height %d", h+s.Params.UnbondingBlocks)
			}
		default:
			return 0, errors.New("unknown output kind")
		}
		if _, err := schnorr.ParsePubKey(o.Key[:]); err != nil {
			return 0, errors.New("output key is not a valid public key")
		}
		out += o.Value
		if out < 0 {
			return 0, errors.New("output overflow")
		}
	}
	if out > in {
		return 0, fmt.Errorf("outputs %s exceed decayed inputs %s", out, in)
	}
	return in - out, nil
}

// Apply validates a block against s and returns the new state. A validator
// recomputes the block from its proposal and requires an identical header
// and body; then it checks the votes.
func (s *State) Apply(b *Block, claims Claims) (*State, error) {
	if b.Header.Height != s.Height+1 || b.Header.Prev != s.Tip {
		return nil, errors.New("block does not extend the tip")
	}
	n, err := s.Validate(b, claims)
	if err != nil {
		return nil, err
	}
	if err := s.CheckCommit(n.Tip, b.CommitRound, b.Votes); err != nil {
		return nil, err
	}
	return n, nil
}

// Validate checks everything about a block except its votes, and returns
// the state after it. Validators run it on a proposal before voting for it.
func (s *State) Validate(b *Block, claims Claims) (*State, error) {
	if b.Header.Height != s.Height+1 || b.Header.Prev != s.Tip {
		return nil, errors.New("block does not extend the tip")
	}
	if b.Header.Round < 0 || b.Header.Producer != s.ProposerAt(b.Header.Round) {
		return nil, errors.New("block produced out of turn")
	}
	want, n, err := s.Build(Proposal{b.Header.Time, b.Header.Producer, b.Header.BTCHeight, b.Txs, b.Claims, b.Evidence, b.Header.Round}, claims, true)
	if err != nil {
		return nil, err
	}
	if want.Header.BodyRoot != b.BodyRoot() {
		return nil, errors.New("mints or settlement differ from what the block's transactions and Bitcoin require")
	}
	if want.Header.Hash() != b.Header.Hash() {
		return nil, errors.New("header does not match the ledger")
	}
	return n, nil
}

// mulDiv computes floor(a*b/c) without overflow. It returns 0 when c is 0.
func mulDiv(a, b, c qlm.Amount) qlm.Amount {
	if c == 0 {
		return 0
	}
	r := new(big.Int).Mul(big.NewInt(int64(a)), big.NewInt(int64(b)))
	return qlm.Amount(r.Quo(r, big.NewInt(int64(c))).Int64())
}

// CheckTx validates a transaction for inclusion in the next block and
// returns the fee it would pay there. It does not change the state.
func (s *State) CheckTx(tx *Tx) (qlm.Amount, error) {
	return s.checkTx(tx, s.Height+1, s.D.Add(s.Lambda), decay.Memo{})
}

// Package chain is Qualm's ledger: transactions, blocks, the UTXO set, decay,
// the pot and its three queues (claimants, spenders, validators) and proof-of-fee mints.
package chain

import (
	"sort"

	"github.com/btcsuite/btcd/chaincfg/chainhash"

	"github.com/nobodyallegedly/qualm/btc"
	"github.com/nobodyallegedly/qualm/decay"
	"github.com/nobodyallegedly/qualm/qlm"
)

// OutPoint names an output: the id of the transaction, mint or settlement
// that created it, and its position.
type OutPoint struct {
	Tx    qlm.Hash `json:"tx"`
	Index uint32   `json:"index"`
}

// OutKind distinguishes ordinary outputs from stake.
type OutKind uint8

const (
	// Plain is an ordinary output.
	Plain OutKind = 0
	// Stake is an output its key has locked as validator stake. It decays
	// like any other output, and it can only be spent into stake or
	// unbonding outputs.
	Stake OutKind = 1
	// Unbonding is stake on its way out: it no longer votes, it can still be
	// slashed, and it cannot be spent until after its Until height.
	Unbonding OutKind = 2
)

// Output is a value paid to a key. Its value is nominal at creation and
// decays from the height at which it was created.
type Output struct {
	Value qlm.Amount `json:"value"`
	Key   qlm.PubKey `json:"key"`
	Kind  OutKind    `json:"kind,omitempty"`
	Until int64      `json:"until,omitempty"` // unbonding outputs only
}

// Input spends an output. Sig is the BIP-340 signature of the spent
// output's key over the transaction id.
type Input struct {
	Prev OutPoint      `json:"prev"`
	Sig  qlm.Signature `json:"sig"`
}

// Tx moves QLM. Its fee is the decayed value of its inputs at the height it
// is included, minus its outputs. The fee is destroyed; part of it may be
// rebated from the block's pot to RebateTo.
type Tx struct {
	Inputs   []Input    `json:"inputs"`
	Outputs  []Output   `json:"outputs"`
	RebateTo qlm.PubKey `json:"rebate_to"`
	// Expiry, if non-zero, is the last height at which the transaction may be
	// included. Decay lowers its fee by about 1e-7 of its inputs per block.
	Expiry int64 `json:"expiry,omitempty"`
}

// ID is the transaction id. It commits to everything except signatures, and
// it is the message every input signs.
func (tx *Tx) ID() qlm.Hash {
	var w qlm.Writer
	w.U32(uint32(len(tx.Inputs)))
	for _, in := range tx.Inputs {
		w.Fixed(in.Prev.Tx[:])
		w.U32(in.Prev.Index)
	}
	w.U32(uint32(len(tx.Outputs)))
	for _, o := range tx.Outputs {
		encodeOutput(&w, o)
	}
	w.Fixed(tx.RebateTo[:])
	w.I64(tx.Expiry)
	return qlm.TaggedHash("QLM/tx", w.B)
}

func encodeOutput(w *qlm.Writer, o Output) {
	w.I64(int64(o.Value))
	w.Fixed(o.Key[:])
	w.U8(uint8(o.Kind))
	w.I64(o.Until)
}

// Sign signs every input whose spent output belongs to key.
func (tx *Tx) Sign(key qlm.PrivKey, owner func(OutPoint) (qlm.PubKey, bool)) {
	id := tx.ID()
	pub := key.PubKey()
	for i := range tx.Inputs {
		if k, ok := owner(tx.Inputs[i].Prev); ok && k == pub {
			tx.Inputs[i].Sig = key.Sign(id)
		}
	}
}

// Mint is the issuance of QLM against a fee paid on Bitcoin. The claimant's
// output is index 0 of the mint's id; the founder's share, if any, index 1.
type Mint struct {
	Claim     btc.Found  `json:"claim"`
	Reference int64      `json:"reference_rate"` // sat/kvB
	Cap       qlm.Amount `json:"cap"`
	Amount    qlm.Amount `json:"amount"` // the capped claim, put into the pot
	Paid      qlm.Amount `json:"paid"`   // what the pot paid the claimant
	Founder   qlm.Amount `json:"founder"`
}

// ID is the mint's id: a tagged hash of the Bitcoin txid, so each Bitcoin
// transaction can be claimed once.
func (m *Mint) ID() qlm.Hash { return MintID(m.Claim.Txid) }

// MintID derives a mint id from a Bitcoin txid.
func MintID(txid chainhash.Hash) qlm.Hash { return qlm.TaggedHash("QLM/mint/btc", txid[:]) }

// SettlementID is the id of a block's settlement: its rebate outputs, in the
// order of the transactions they belong to, then validators' payments by key.
func SettlementID(height int64) qlm.Hash {
	var w qlm.Writer
	w.I64(height)
	return qlm.TaggedHash("QLM/settlement", w.B)
}

// InputMint is the issuance of QLM against one input's share of a Bitcoin
// fee, claimed after the fact. Its output is index 0 of InputMintID; the
// founder's share, if any, index 1.
type InputMint struct {
	Ref        btc.InputRef `json:"ref"`
	BTCHeight  int64        `json:"btc_height"`
	Fee        int64        `json:"fee"`
	VSize      int64        `json:"vsize"`
	InputValue int64        `json:"input_value"`
	TotalIn    int64        `json:"total_in"`
	Key        qlm.PubKey   `json:"key"`
	Reference  int64        `json:"reference_rate"`
	Cap        qlm.Amount   `json:"cap"`
	Amount     qlm.Amount   `json:"amount"` // the capped share, put into the pot
	Paid       qlm.Amount   `json:"paid"`   // what the pot paid the claimant
	Founder    qlm.Amount   `json:"founder"`
}

// InputMintID derives the id of an input's mint, so each input is claimed once.
func InputMintID(r btc.InputRef) qlm.Hash {
	var w qlm.Writer
	w.Fixed(r.Txid[:])
	w.U32(r.Input)
	return qlm.TaggedHash("QLM/mint/btc-input", w.B)
}

func encodeProven(w *qlm.Writer, p btc.ProvenTx) {
	w.I64(p.Height)
	w.Bytes(p.Raw)
	w.U32(p.Index)
	w.U32(uint32(len(p.Branch)))
	for _, h := range p.Branch {
		w.Fixed(h[:])
	}
}

// ClaimHash commits to everything in an input claim.
func ClaimHash(c *btc.InputClaim) qlm.Hash {
	var w qlm.Writer
	encodeProven(&w, c.Tx)
	encodeProven(&w, c.Coinbase)
	w.U32(uint32(len(c.Parents)))
	for _, p := range c.Parents {
		encodeProven(&w, p.Tx)
		encodeProven(&w, p.Coinbase)
	}
	w.U32(c.Input)
	w.Fixed(c.Key[:])
	w.Bytes([]byte(c.Signature))
	return qlm.TaggedHash("QLM/claim", w.B)
}

// Header is printed in full in every block, including what the block's
// producer was paid and what holding cost everyone else.
type Header struct {
	ChainID   string     `json:"chain_id"`
	Height    int64      `json:"height"`
	Round     int32      `json:"round"` // consensus round in which it was proposed
	Prev      qlm.Hash   `json:"prev"`
	Time      int64      `json:"time"`
	BodyRoot  qlm.Hash   `json:"body_root"`
	UTXORoot  qlm.Hash   `json:"utxo_root"`
	BTCHeight int64      `json:"btc_height"` // Bitcoin claims processed through this height
	Producer  qlm.PubKey `json:"producer"`

	Pot     qlm.Amount `json:"pot"`     // value every output lost during this block
	Rebates qlm.Amount `json:"rebates"` // paid from the pot to this block's transactions
	// The three queues: claimants, spenders (Rebates) and validators.
	ClaimsPaid   qlm.Amount `json:"claims_paid"`   // paid to Bitcoin claimants, at most Minted
	Validators   qlm.Amount `json:"validators"`    // paid to validators, by their stake's decay
	StakeDecay   qlm.Amount `json:"stake_decay"`   // V: what staked outputs lost this block
	PotDestroyed qlm.Amount `json:"pot_destroyed"` // destroyed: no one in the queues, or nothing staked
	Carry        qlm.Amount `json:"carry"`         // dust and forfeits, into the next block's pot
	Fees         qlm.Amount `json:"fees"`          // destroyed
	Minted       qlm.Amount `json:"minted"`        // to claimants, against Bitcoin fees
	Founder      qlm.Amount `json:"founder"`       // to the founder key
	Supply       qlm.Amount `json:"supply"`        // QLM in existence after this block
	Staked       qlm.Amount `json:"staked"`        // stake at the end of this block
	Slashed      qlm.Amount `json:"slashed"`       // stake destroyed for equivocation

	FounderPPM uint32     `json:"founder_ppm"` // φ, in millionths, printed even when zero
	FounderKey qlm.PubKey `json:"founder_key"`

	DecayPPM uint32      `json:"decay_ppm"` // weekly decay rate applied in this block
	D        decay.Index `json:"d"`         // decay index after this block, in 2⁻⁶⁴ nats
	// Use is u, fees destroyed net of rebates as ppm of supply a year,
	// measured at this block if it is a weekly update and 0 otherwise.
	Use uint64 `json:"use_ppm"`
	// NextDecayPPM is the rate from the next block on.
	NextDecayPPM uint32 `json:"next_decay_ppm"`
}

// Hash is the block hash.
func (h *Header) Hash() qlm.Hash {
	var w qlm.Writer
	w.Bytes([]byte(h.ChainID))
	w.I64(h.Height)
	w.U32(uint32(h.Round))
	w.Fixed(h.Prev[:])
	w.I64(h.Time)
	w.Fixed(h.BodyRoot[:])
	w.Fixed(h.UTXORoot[:])
	w.I64(h.BTCHeight)
	w.Fixed(h.Producer[:])
	for _, a := range []qlm.Amount{h.Pot, h.Rebates, h.ClaimsPaid, h.Validators, h.StakeDecay, h.PotDestroyed, h.Carry, h.Fees, h.Minted, h.Founder, h.Supply, h.Staked, h.Slashed} {
		w.I64(int64(a))
	}
	w.U32(h.FounderPPM)
	w.Fixed(h.FounderKey[:])
	w.U32(h.DecayPPM)
	w.U64(h.D.Int)
	w.U64(h.D.Frac)
	w.U64(h.Use)
	w.U32(h.NextDecayPPM)
	return qlm.TaggedHash("QLM/header", w.B)
}

// Block is a header, its body, and the votes that finalised it.
type Block struct {
	Header Header `json:"header"`
	Txs    []Tx   `json:"txs"`
	Mints  []Mint `json:"mints"`
	// Claims are after-the-fact claims the producer included, with their
	// proofs; InputMints are what they minted.
	Claims     []btc.InputClaim `json:"claims"`
	InputMints []InputMint      `json:"input_mints"`
	Settlement []Output         `json:"settlement"`
	// TxFees and TxRebates give, for each transaction, the fee it paid and
	// destroyed and the rebate it received. They follow from the rest of the
	// block but are committed to, so explorers need not recompute them.
	TxFees    []qlm.Amount `json:"tx_fees"`
	TxRebates []qlm.Amount `json:"tx_rebates"`
	// Evidence of equivocation, each of which slashes its signer's stake.
	Evidence []Evidence `json:"evidence"`
	// LastCommit is precommits for the parent block; Joins are stakers
	// becoming active validators.
	LastCommit []Vote `json:"last_commit"`
	Joins      []Join `json:"joins"`
	// Votes are the precommits, all from CommitRound, that finalised the
	// block. They are not part of its hash.
	CommitRound int32  `json:"commit_round"`
	Votes       []Vote `json:"votes"`
}

// BodyRoot commits to the transactions (with signatures), mints and
// settlement.
func (b *Block) BodyRoot() qlm.Hash {
	var w qlm.Writer
	w.U32(uint32(len(b.Txs)))
	for i := range b.Txs {
		id := b.Txs[i].ID()
		w.Fixed(id[:])
		for _, in := range b.Txs[i].Inputs {
			w.Fixed(in.Sig[:])
		}
	}
	w.U32(uint32(len(b.Mints)))
	for _, m := range b.Mints {
		w.Fixed(m.Claim.Txid[:])
		w.I64(m.Claim.BTCHeight)
		w.I64(m.Claim.Fee)
		w.I64(m.Claim.VSize)
		w.Fixed(m.Claim.Key[:])
		w.I64(m.Reference)
		w.I64(int64(m.Cap))
		w.I64(int64(m.Amount))
		w.I64(int64(m.Paid))
		w.I64(int64(m.Founder))
	}
	w.U32(uint32(len(b.Claims)))
	for i := range b.Claims {
		h := ClaimHash(&b.Claims[i])
		w.Fixed(h[:])
	}
	w.U32(uint32(len(b.InputMints)))
	for _, m := range b.InputMints {
		w.Fixed(m.Ref.Txid[:])
		w.U32(m.Ref.Input)
		for _, v := range []int64{m.BTCHeight, m.Fee, m.VSize, m.InputValue, m.TotalIn} {
			w.I64(v)
		}
		w.Fixed(m.Key[:])
		w.I64(m.Reference)
		w.I64(int64(m.Cap))
		w.I64(int64(m.Amount))
		w.I64(int64(m.Paid))
		w.I64(int64(m.Founder))
	}
	w.U32(uint32(len(b.Evidence)))
	for _, e := range b.Evidence {
		for _, v := range []Vote{e.A, e.B} {
			d := v.Digest(b.Header.ChainID)
			w.Fixed(d[:])
			w.Fixed(v.Key[:])
			w.Fixed(v.Sig[:])
		}
	}
	w.U32(uint32(len(b.LastCommit)))
	for _, v := range b.LastCommit {
		w.Fixed(v.Key[:])
		w.U32(uint32(v.Round))
		w.Fixed(v.Sig[:])
	}
	w.U32(uint32(len(b.Joins)))
	for _, j := range b.Joins {
		w.Fixed(j.Key[:])
		w.I64(j.Height)
		w.Fixed(j.Sig[:])
	}
	w.U32(uint32(len(b.Settlement)))
	for _, o := range b.Settlement {
		encodeOutput(&w, o)
	}
	w.U32(uint32(len(b.TxFees)))
	for i := range b.TxFees {
		w.I64(int64(b.TxFees[i]))
	}
	w.U32(uint32(len(b.TxRebates)))
	for i := range b.TxRebates {
		w.I64(int64(b.TxRebates[i]))
	}
	return qlm.TaggedHash("QLM/body", w.B)
}

// UTXO is an unspent output with the height it was created at and the decay
// index D at that height. Its value at a later index D' is v₀·e^−(D'−D).
type UTXO struct {
	Output
	Height int64       `json:"height"`
	D      decay.Index `json:"d"`
}

// utxoRoot commits to the UTXO set, sorted by outpoint.
func utxoRoot(set map[OutPoint]*UTXO) qlm.Hash {
	ops := make([]OutPoint, 0, len(set))
	for op := range set {
		ops = append(ops, op)
	}
	sortOutPoints(ops)
	var w qlm.Writer
	for _, op := range ops {
		u := set[op]
		w.Fixed(op.Tx[:])
		w.U32(op.Index)
		encodeOutput(&w, u.Output)
		w.I64(u.Height)
		w.U64(u.D.Int)
		w.U64(u.D.Frac)
	}
	return qlm.TaggedHash("QLM/utxos", w.B)
}

func sortOutPoints(ops []OutPoint) {
	sort.Slice(ops, func(i, j int) bool {
		if c := compareHash(ops[i].Tx, ops[j].Tx); c != 0 {
			return c < 0
		}
		return ops[i].Index < ops[j].Index
	})
}

func compareHash(a, b qlm.Hash) int {
	for i := range a {
		if a[i] != b[i] {
			if a[i] < b[i] {
				return -1
			}
			return 1
		}
	}
	return 0
}

// Sign adds key's precommit for the block in its proposal round, which is
// how a lone validator commits its own block.
func (b *Block) Sign(key qlm.PrivKey) {
	b.CommitRound = b.Header.Round
	v := Vote{Type: Precommit, Height: b.Header.Height, Round: b.Header.Round, Block: b.Header.Hash()}
	v.Sign(b.Header.ChainID, key)
	b.Votes = append(b.Votes, v)
}

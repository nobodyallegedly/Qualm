// Package consensus decides Qualm blocks among several validators. It is
// Tendermint's algorithm ("The latest gossip on BFT consensus", Buchman,
// Kwon and Milosevic, 2018), weighted by stake: a proposer per round,
// prevotes and precommits, locking on a polka, and timeouts. To it Qualm adds
// inclusion lists after Ethereum's EIP-7805: validators publish the pending
// transactions they see, and refuse to prevote for a block that leaves one
// out while it had room.
package consensus

import (
	"github.com/nobodyallegedly/qualm/chain"
	"github.com/nobodyallegedly/qualm/qlm"
)

// Message is one gossip message. Exactly one field is set.
type Message struct {
	Proposal      *Proposal      `json:"proposal,omitempty"`
	Vote          *chain.Vote    `json:"vote,omitempty"`
	InclusionList *InclusionList `json:"inclusion_list,omitempty"`
}

// Proposal is a block proposed in a round. ValidRound is the round in which
// the block last gathered a polka, or -1.
type Proposal struct {
	Block      chain.Block   `json:"block"`
	ValidRound int32         `json:"valid_round"`
	Round      int32         `json:"round"`
	Sig        qlm.Signature `json:"sig"`
}

// Digest is what the proposer signs.
func (p *Proposal) Digest() qlm.Hash {
	var w qlm.Writer
	w.Bytes([]byte(p.Block.Header.ChainID))
	w.I64(p.Block.Header.Height)
	w.U32(uint32(p.Round))
	w.U32(uint32(p.ValidRound))
	h := p.Block.Header.Hash()
	w.Fixed(h[:])
	return qlm.TaggedHash("QLM/proposal", w.B)
}

// InclusionList is a validator's list of pending transactions that the
// next block must include if it has room and they are still valid.
type InclusionList struct {
	ChainID string        `json:"chain_id"`
	Height  int64         `json:"height"`
	Key     qlm.PubKey    `json:"key"`
	Txs     []chain.Tx    `json:"txs"`
	Sig     qlm.Signature `json:"sig"`
}

// MaxInclusionListTxs bounds one inclusion list.
const MaxInclusionListTxs = 16

// Digest is what the list's validator signs.
func (l *InclusionList) Digest() qlm.Hash {
	var w qlm.Writer
	w.Bytes([]byte(l.ChainID))
	w.I64(l.Height)
	w.Fixed(l.Key[:])
	w.U32(uint32(len(l.Txs)))
	for i := range l.Txs {
		id := l.Txs[i].ID()
		w.Fixed(id[:])
	}
	return qlm.TaggedHash("QLM/inclusion-list", w.B)
}

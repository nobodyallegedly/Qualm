package chain

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math/big"

	"github.com/nobodyallegedly/qualm/qlm"
)

// VoteType distinguishes Tendermint's two voting steps.
type VoteType uint8

const (
	Prevote   VoteType = 1
	Precommit VoteType = 2
)

// Vote is a validator's signed prevote or precommit for a block hash at a
// height and round. A zero Block is a vote for nothing (nil).
type Vote struct {
	Type   VoteType      `json:"type"`
	Height int64         `json:"height"`
	Round  int32         `json:"round"`
	Block  qlm.Hash      `json:"block"`
	Key    qlm.PubKey    `json:"key"`
	Sig    qlm.Signature `json:"sig"`
}

// Digest is what a vote's signature covers.
func (v *Vote) Digest(chainID string) qlm.Hash {
	var w qlm.Writer
	w.Bytes([]byte(chainID))
	w.U8(uint8(v.Type))
	w.I64(v.Height)
	w.U32(uint32(v.Round))
	w.Fixed(v.Block[:])
	return qlm.TaggedHash("QLM/vote", w.B)
}

// Sign signs the vote.
func (v *Vote) Sign(chainID string, k qlm.PrivKey) {
	v.Key = k.PubKey()
	v.Sig = k.Sign(v.Digest(chainID))
}

// Verify checks the vote's signature.
func (v *Vote) Verify(chainID string) bool { return qlm.Verify(v.Key, v.Digest(chainID), v.Sig) }

// Evidence is two conflicting votes by one key for the same step: proof of
// equivocation. Including it in a block destroys the signer's stake and
// unbonding stake.
type Evidence struct {
	A Vote `json:"a"`
	B Vote `json:"b"`
}

// Validate checks that the evidence proves equivocation.
func (e *Evidence) Validate(chainID string) error {
	a, b := e.A, e.B
	if a.Key != b.Key || a.Type != b.Type || a.Height != b.Height || a.Round != b.Round {
		return errors.New("votes are not for the same step by the same key")
	}
	if a.Block == b.Block {
		return errors.New("votes agree")
	}
	if !a.Verify(chainID) || !b.Verify(chainID) {
		return errors.New("bad signature")
	}
	return nil
}

func (e *Evidence) id() evidenceKey {
	return evidenceKey{e.A.Key, e.A.Type, e.A.Height, e.A.Round}
}

type evidenceKey struct {
	Key    qlm.PubKey
	Type   VoteType
	Height int64
	Round  int32
}

// Weights returns voting stake by key for the next block. While nothing is
// staked, the pioneer alone votes, with weight 1; before the pioneer is
// known, nobody does.
func (s *State) Weights() (map[qlm.PubKey]qlm.Amount, qlm.Amount) {
	m := map[qlm.PubKey]qlm.Amount{}
	var total qlm.Amount
	for _, v := range s.Validators() {
		m[v.Key] = v.Stake
		total += v.Stake
	}
	if total == 0 && !s.Pioneer.IsZero() {
		m[s.Pioneer] = 1
		total = 1
	}
	return m, total
}

// ProposerAt picks the proposer of the next block in a round, weighted by
// stake and seeded by the tip, height and round.
func (s *State) ProposerAt(round int32) qlm.PubKey {
	vs := s.Validators()
	var total uint64
	for _, v := range vs {
		total += uint64(v.Stake)
	}
	if total == 0 {
		return s.Pioneer // zero, and so nobody, until the pioneer is known
	}
	var w qlm.Writer
	w.Fixed(s.Tip[:])
	w.I64(s.Height + 1)
	w.U32(uint32(round))
	seed := qlm.TaggedHash("QLM/proposer", w.B)
	r := binary.LittleEndian.Uint64(seed[:8]) % total
	for _, v := range vs {
		if r < uint64(v.Stake) {
			return v.Key
		}
		r -= uint64(v.Stake)
	}
	panic("unreachable")
}

// Proposer is the round-0 proposer of the next block.
func (s *State) Proposer() qlm.PubKey { return s.ProposerAt(0) }

// MoreThanTwoThirds reports whether part is more than two thirds of total.
func MoreThanTwoThirds(part, total qlm.Amount) bool {
	l := new(big.Int).Mul(big.NewInt(3), big.NewInt(int64(part)))
	r := new(big.Int).Mul(big.NewInt(2), big.NewInt(int64(total)))
	return l.Cmp(r) > 0
}

// MoreThanOneThird reports whether part is more than a third of total.
func MoreThanOneThird(part, total qlm.Amount) bool {
	l := new(big.Int).Mul(big.NewInt(3), big.NewInt(int64(part)))
	return l.Cmp(big.NewInt(int64(total))) > 0
}

// CheckCommit requires precommits for hash at the next height and the given
// round from more than two thirds of stake.
func (s *State) CheckCommit(hash qlm.Hash, round int32, votes []Vote) error {
	w, total := s.Weights()
	var signed qlm.Amount
	counted := map[qlm.PubKey]bool{}
	for i := range votes {
		v := &votes[i]
		if v.Type != Precommit || v.Height != s.Height+1 || v.Round != round || v.Block != hash {
			continue
		}
		if counted[v.Key] || w[v.Key] == 0 || !v.Verify(s.Params.ChainID) {
			continue
		}
		counted[v.Key] = true
		signed += w[v.Key]
	}
	if !MoreThanTwoThirds(signed, total) {
		return fmt.Errorf("precommits carry %d of %d stake, need more than two thirds", signed, total)
	}
	return nil
}

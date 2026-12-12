package chain

import (
	"errors"
	"fmt"

	"github.com/nobodyallegedly/qualm/qlm"
)

// Stake counts toward consensus only while its key is live. A staker
// becomes live by a Join, signed by its key and carried in a block, which
// proves a node holds the key and is running. A validator stays live while
// its precommits keep appearing in blocks' LastCommit; one absent for
// Params.AbsentBlocks blocks drops out of the set, keeps its stake, and may
// join again. Without this, anyone who staked from a wallet with no node
// behind it would take a share of the votes and halt the chain.

// MaxJoinsPerBlock bounds joins in one block.
const MaxJoinsPerBlock = 64

// JoinWindow is how many blocks a signed join stays includable.
const JoinWindow = 10

// Join is a staker's request to be counted, signed for a height.
type Join struct {
	Key    qlm.PubKey    `json:"key"`
	Height int64         `json:"height"`
	Sig    qlm.Signature `json:"sig"`
}

// Digest is what a join's signature covers.
func (j *Join) Digest(chainID string) qlm.Hash {
	var w qlm.Writer
	w.Bytes([]byte(chainID))
	w.Fixed(j.Key[:])
	w.I64(j.Height)
	return qlm.TaggedHash("QLM/join", w.B)
}

// Sign signs the join for height h.
func (j *Join) Sign(chainID string, k qlm.PrivKey, h int64) {
	j.Key, j.Height = k.PubKey(), h
	j.Sig = k.Sign(j.Digest(chainID))
}

// IsActive reports whether a key's stake counts.
func (s *State) IsActive(k qlm.PubKey) bool {
	_, ok := s.Active[k]
	return ok
}

// checkJoin validates a join for block h against the state n.
func (s *State) checkJoin(j *Join, h int64, staked map[qlm.PubKey]bool) error {
	if s.IsActive(j.Key) {
		return errors.New("already active")
	}
	if !staked[j.Key] {
		return errors.New("key has no stake")
	}
	if j.Height > h || j.Height < h-JoinWindow {
		return fmt.Errorf("join for height %d is not current at %d", j.Height, h)
	}
	if !qlm.Verify(j.Key, j.Digest(s.Params.ChainID), j.Sig) {
		return errors.New("bad signature")
	}
	return nil
}

// checkLastCommitVote validates one precommit for the parent block.
func (s *State) checkLastCommitVote(v *Vote) error {
	if v.Type != Precommit || v.Height != s.Height || v.Block != s.Tip {
		return errors.New("not a precommit for the parent block")
	}
	if !s.IsActive(v.Key) {
		return errors.New("not an active validator")
	}
	if !v.Verify(s.Params.ChainID) {
		return errors.New("bad signature")
	}
	return nil
}

// NeedsJoin reports whether k holds stake that does not count yet.
func (s *State) NeedsJoin(k qlm.PubKey) bool {
	if s.IsActive(k) {
		return false
	}
	for _, u := range s.UTXOs {
		if u.Key == k && u.Kind == Stake {
			return true
		}
	}
	return false
}

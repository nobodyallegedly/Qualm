package consensus

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync"

	"github.com/nobodyallegedly/qualm/chain"
	"github.com/nobodyallegedly/qualm/qlm"
)

// KeySigner signs with a private key and remembers, on disk, the last thing
// it signed at each step, so that a restarted validator never signs two
// different blocks for the same step and gets itself slashed.
type KeySigner struct {
	ChainID string
	key     qlm.PrivKey
	path    string // empty: remember in memory only

	mu   sync.Mutex
	last signerState
}

type signed struct {
	Height int64    `json:"height"`
	Round  int32    `json:"round"`
	Digest qlm.Hash `json:"digest"` // what was signed
	Block  qlm.Hash `json:"block"`
}

type signerState struct {
	Prevote   signed `json:"prevote"`
	Precommit signed `json:"precommit"`
	Proposal  signed `json:"proposal"`
	List      signed `json:"inclusion_list"`
}

// NewKeySigner loads (or starts) the signer's record at path.
func NewKeySigner(chainID string, key qlm.PrivKey, path string) (*KeySigner, error) {
	s := &KeySigner{ChainID: chainID, key: key, path: path}
	if path != "" {
		data, err := os.ReadFile(path)
		if err == nil {
			if err := json.Unmarshal(data, &s.last); err != nil {
				return nil, fmt.Errorf("signer state %s: %w", path, err)
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
	}
	return s, nil
}

func (s *KeySigner) PubKey() qlm.PubKey { return s.key.PubKey() }

// guard allows signing at (h, r) only after everything signed before at
// that step, or a re-signing of exactly the same thing.
func guard(prev *signed, h int64, r int32, block, digest qlm.Hash) error {
	if h < prev.Height || (h == prev.Height && r < prev.Round) {
		return fmt.Errorf("already signed at height %d round %d", prev.Height, prev.Round)
	}
	if h == prev.Height && r == prev.Round && !prev.Digest.IsZero() && prev.Digest != digest {
		if prev.Block != block {
			return fmt.Errorf("would equivocate at height %d round %d", h, r)
		}
	}
	return nil
}

func (s *KeySigner) save() error {
	if s.path == "" {
		return nil
	}
	data, _ := json.Marshal(s.last)
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

// SignVote signs a prevote or precommit.
func (s *KeySigner) SignVote(v *chain.Vote) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	prev := &s.last.Prevote
	if v.Type == chain.Precommit {
		prev = &s.last.Precommit
	}
	d := v.Digest(s.ChainID)
	if err := guard(prev, v.Height, v.Round, v.Block, d); err != nil {
		return err
	}
	*prev = signed{v.Height, v.Round, d, v.Block}
	if err := s.save(); err != nil {
		return err
	}
	v.Key = s.key.PubKey()
	v.Sig = s.key.Sign(d)
	return nil
}

// SignProposal signs a proposal.
func (s *KeySigner) SignProposal(p *Proposal) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := p.Digest()
	h := p.Block.Header.Hash()
	if err := guard(&s.last.Proposal, p.Block.Header.Height, p.Round, h, d); err != nil {
		return err
	}
	s.last.Proposal = signed{p.Block.Header.Height, p.Round, d, h}
	if err := s.save(); err != nil {
		return err
	}
	p.Sig = s.key.Sign(d)
	return nil
}

// SignInclusionList signs an inclusion list.
func (s *KeySigner) SignInclusionList(l *InclusionList) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := l.Digest()
	if err := guard(&s.last.List, l.Height, 0, d, d); err != nil {
		return err
	}
	s.last.List = signed{l.Height, 0, d, d}
	if err := s.save(); err != nil {
		return err
	}
	l.Sig = s.key.Sign(d)
	return nil
}

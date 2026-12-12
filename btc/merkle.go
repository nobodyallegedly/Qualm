package btc

import (
	"bytes"
	"errors"
	"fmt"

	"github.com/btcsuite/btcd/chaincfg/chainhash"
	"github.com/btcsuite/btcd/wire"

	"github.com/nobodyallegedly/qualm/qlm"
)

// Branch is a Merkle path from a transaction to a block's Merkle root.
type Branch []chainhash.Hash

// MerkleBranch returns the path for the transaction at index in txids.
func MerkleBranch(txids []chainhash.Hash, index int) Branch {
	level := append([]chainhash.Hash(nil), txids...)
	var br Branch
	for len(level) > 1 {
		if len(level)%2 == 1 {
			level = append(level, level[len(level)-1])
		}
		br = append(br, level[index^1])
		next := make([]chainhash.Hash, len(level)/2)
		for i := range next {
			next[i] = hashPair(level[2*i], level[2*i+1])
		}
		level, index = next, index/2
	}
	return br
}

// MerkleRootFromBranch folds a branch back up to the root.
func MerkleRootFromBranch(leaf chainhash.Hash, index uint32, br Branch) chainhash.Hash {
	h := leaf
	for _, s := range br {
		if index&1 == 1 {
			h = hashPair(s, h)
		} else {
			h = hashPair(h, s)
		}
		index >>= 1
	}
	return h
}

func hashPair(a, b chainhash.Hash) chainhash.Hash {
	var buf [64]byte
	copy(buf[:32], a[:])
	copy(buf[32:], b[:])
	return chainhash.DoubleHashH(buf[:])
}

// ProvenTx is a raw transaction with a Merkle path into a Bitcoin block.
type ProvenTx struct {
	Height int64        `json:"height"`
	Raw    qlm.HexBytes `json:"raw"`
	Index  uint32       `json:"index"`
	Branch Branch       `json:"branch"`
}

// Prove builds a ProvenTx for the transaction at index in b.
func Prove(b *Block, index int) ProvenTx {
	txids := make([]chainhash.Hash, len(b.Txs))
	for i, tx := range b.Txs {
		txids[i] = tx.TxHash()
	}
	var raw bytes.Buffer
	if err := b.Txs[index].Serialize(&raw); err != nil {
		panic(err)
	}
	return ProvenTx{Height: b.Height, Raw: raw.Bytes(), Index: uint32(index), Branch: MerkleBranch(txids, index)}
}

// Tx decodes the raw transaction.
func (p ProvenTx) Tx() (*wire.MsgTx, error) {
	tx := new(wire.MsgTx)
	if err := tx.Deserialize(bytes.NewReader(p.Raw)); err != nil {
		return nil, fmt.Errorf("decode transaction: %w", err)
	}
	return tx, nil
}

// HeaderSource gives Bitcoin block headers by height.
type HeaderSource interface {
	HeaderAt(height int64) (wire.BlockHeader, error)
}

// Verify checks that the transaction is in the block at p.Height. coinbase
// must be a proof of that block's coinbase: its path length fixes the tree
// depth, which defeats 64-byte transactions posing as inner nodes
// (CVE-2017-12842). Transactions of 64 bytes are refused outright.
func (p ProvenTx) Verify(hs HeaderSource, coinbase ProvenTx) (*wire.MsgTx, error) {
	tx, err := p.Tx()
	if err != nil {
		return nil, err
	}
	if StrippedSize(tx) == 64 {
		return nil, errors.New("64-byte transactions cannot be proven")
	}
	hdr, err := hs.HeaderAt(p.Height)
	if err != nil {
		return nil, err
	}
	if coinbase.Height != p.Height || coinbase.Index != 0 {
		return nil, errors.New("coinbase proof is for a different block or position")
	}
	cb, err := coinbase.Tx()
	if err != nil {
		return nil, err
	}
	if !isCoinbase(cb) {
		return nil, errors.New("coinbase proof does not prove a coinbase")
	}
	if MerkleRootFromBranch(cb.TxHash(), 0, coinbase.Branch) != hdr.MerkleRoot {
		return nil, errors.New("coinbase proof does not match the block's Merkle root")
	}
	if len(p.Branch) != len(coinbase.Branch) {
		return nil, errors.New("proof depth differs from the block's tree depth")
	}
	if p.Index >= 1<<uint(len(p.Branch)) {
		return nil, errors.New("index out of range for tree depth")
	}
	if MerkleRootFromBranch(tx.TxHash(), p.Index, p.Branch) != hdr.MerkleRoot {
		return nil, errors.New("Merkle proof does not match the block's Merkle root")
	}
	return tx, nil
}

func isCoinbase(tx *wire.MsgTx) bool {
	return len(tx.TxIn) == 1 && tx.TxIn[0].PreviousOutPoint.Hash == (chainhash.Hash{}) &&
		tx.TxIn[0].PreviousOutPoint.Index == wire.MaxPrevOutIndex
}

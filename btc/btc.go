// Package btc reads Bitcoin for Qualm: it computes transaction fees, block
// median fee rates and the claim cap's reference rate, finds in-transaction
// claims (OP_RETURN "QLM" <key>), and builds and checks Merkle proofs.
package btc

import (
	"bytes"
	"errors"
	"fmt"
	"sort"

	"github.com/btcsuite/btcd/blockchain"
	"github.com/btcsuite/btcd/btcutil"
	"github.com/btcsuite/btcd/chaincfg/chainhash"
	"github.com/btcsuite/btcd/txscript"
	"github.com/btcsuite/btcd/wire"

	"github.com/nobodyallegedly/qualm/qlm"
)

// ClaimMagic prefixes the OP_RETURN payload of an in-transaction claim.
var ClaimMagic = []byte("QLM")

// ReferenceWindow is the number of preceding Bitcoin blocks whose median fee
// rates set the claim cap.
const ReferenceWindow = 2016

// Block is a Bitcoin block together with the value of every input it spends,
// which a pruned node can supply from its undo data while the block is recent.
type Block struct {
	Height int64
	Header wire.BlockHeader
	Txs    []*wire.MsgTx
	// PrevOutValues[i][j] is the value in sats of input j of Txs[i].
	// It is nil for the coinbase.
	PrevOutValues [][]int64
}

// Hash returns the block hash.
func (b *Block) Hash() chainhash.Hash { return b.Header.BlockHash() }

// VSize returns a transaction's virtual size in vbytes.
func VSize(tx *wire.MsgTx) int64 {
	return (blockchain.GetTransactionWeight(btcutil.NewTx(tx)) + 3) / 4
}

// Fee returns inputs minus outputs, given the value of each input.
func Fee(tx *wire.MsgTx, prevOuts []int64) (int64, error) {
	if len(prevOuts) != len(tx.TxIn) {
		return 0, errors.New("prevout values do not match inputs")
	}
	var in, out int64
	for _, v := range prevOuts {
		in += v
	}
	for _, o := range tx.TxOut {
		out += o.Value
	}
	if in < out {
		return 0, fmt.Errorf("outputs exceed inputs by %d sats", out-in)
	}
	return in - out, nil
}

// FeeRate is in sats per 1,000 vbytes, rounded down.
func FeeRate(fee, vsize int64) int64 { return fee * 1000 / vsize }

// MedianFeeRate is the fee rate at which half of the block's non-coinbase
// virtual bytes paid less and half paid more: sort transactions by fee rate,
// and return the rate of the transaction holding the middle vbyte (the first
// whose cumulative vsize reaches half the total). ok is false for a block
// with no transactions besides the coinbase; such blocks are skipped.
func MedianFeeRate(b *Block) (rate int64, ok bool, err error) {
	type tr struct{ rate, vsize int64 }
	var txs []tr
	var total int64
	for i, tx := range b.Txs {
		if i == 0 {
			continue
		}
		fee, err := Fee(tx, b.PrevOutValues[i])
		if err != nil {
			return 0, false, fmt.Errorf("tx %d: %w", i, err)
		}
		vs := VSize(tx)
		txs = append(txs, tr{FeeRate(fee, vs), vs})
		total += vs
	}
	if len(txs) == 0 {
		return 0, false, nil
	}
	sort.SliceStable(txs, func(i, j int) bool { return txs[i].rate < txs[j].rate })
	var cum int64
	for _, t := range txs {
		cum += t.vsize
		if cum*2 >= total {
			return t.rate, true, nil
		}
	}
	panic("unreachable")
}

// ReferenceRate is the lower median of the given block median fee rates
// (empty blocks already excluded). It is 0 when there are none.
func ReferenceRate(medians []int64) int64 {
	if len(medians) == 0 {
		return 0
	}
	s := append([]int64(nil), medians...)
	sort.Slice(s, func(i, j int) bool { return s[i] < s[j] })
	return s[(len(s)-1)/2]
}

// Cap is the most a claim on a transaction of this vsize can mint, in pangs.
func Cap(vsize, referenceRate int64) int64 { return vsize * referenceRate / 1000 }

// ClaimKey returns the Qualm key named by a transaction's first output of the
// form OP_RETURN "QLM" <32-byte key>, if it has one.
func ClaimKey(tx *wire.MsgTx) (qlm.PubKey, bool) {
	for _, o := range tx.TxOut {
		pushes, err := txscript.PushedData(o.PkScript)
		if err != nil || len(o.PkScript) == 0 || o.PkScript[0] != txscript.OP_RETURN {
			continue
		}
		data := bytes.Join(pushes, nil)
		if len(data) == len(ClaimMagic)+32 && bytes.HasPrefix(data, ClaimMagic) {
			var k qlm.PubKey
			copy(k[:], data[len(ClaimMagic):])
			return k, true
		}
	}
	return qlm.PubKey{}, false
}

// ClaimScript builds the OP_RETURN output script for an in-transaction claim.
func ClaimScript(k qlm.PubKey) []byte {
	s, err := txscript.NullDataScript(append(append([]byte{}, ClaimMagic...), k[:]...))
	if err != nil {
		panic(err)
	}
	return s
}

// StrippedSize is the size of the transaction without witness data, which is
// what Bitcoin's Merkle tree hashes.
func StrippedSize(tx *wire.MsgTx) int { return tx.SerializeSizeStripped() }

// MaxBlockWeight is Bitcoin's block weight limit.
const MaxBlockWeight = 4_000_000

// BlockWeight is a block's weight in weight units.
func BlockWeight(b *Block) int64 {
	return blockchain.GetBlockWeight(btcutil.NewBlock(&wire.MsgBlock{Header: b.Header, Transactions: b.Txs}))
}

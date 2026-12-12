package btc

import (
	"bytes"

	"github.com/btcsuite/btcd/chaincfg/chainhash"

	"github.com/nobodyallegedly/qualm/qlm"
)

// These types are shared with the web wallet; the Index that stores them
// (index.go) needs a database and is not built for WebAssembly.

// Found is an in-transaction claim discovered in a scanned Bitcoin block.
// Qualm blocks must mint every one of them: a validator that skips one
// produces an invalid block.
type Found struct {
	Txid      chainhash.Hash `json:"txid"`
	BTCHeight int64          `json:"btc_height"`
	Fee       int64          `json:"fee"`
	VSize     int64          `json:"vsize"`
	Key       qlm.PubKey     `json:"key"`
	// BlockWeight is the weight of the Bitcoin block the claim is in. The
	// cap is weakest in blocks less than half full.
	BlockWeight int64    `json:"block_weight"`
	Proof       ProvenTx `json:"proof"`
	Coinbase    ProvenTx `json:"coinbase"`
}

// Scanned is what the index keeps for each Bitcoin block once it is buried
// deep enough to be final for Qualm's purposes.
type Scanned struct {
	Height    int64        `json:"height"`
	Header    qlm.HexBytes `json:"header"`
	Weight    int64        `json:"weight"`
	Median    int64        `json:"median"` // sat/kvB
	HasMedian bool         `json:"has_median"`
	Claims    []Found      `json:"claims,omitempty"`
}

// Scan extracts what Qualm needs from one block.
func Scan(b *Block) (*Scanned, error) {
	var hdr bytes.Buffer
	if err := b.Header.Serialize(&hdr); err != nil {
		return nil, err
	}
	s := &Scanned{Height: b.Height, Header: hdr.Bytes(), Weight: BlockWeight(b)}
	var err error
	s.Median, s.HasMedian, err = MedianFeeRate(b)
	if err != nil {
		return nil, err
	}
	weight := s.Weight
	var coinbase *ProvenTx
	for i, tx := range b.Txs {
		if i == 0 {
			continue
		}
		key, ok := ClaimKey(tx)
		if !ok || StrippedSize(tx) == 64 {
			continue
		}
		fee, err := Fee(tx, b.PrevOutValues[i])
		if err != nil {
			return nil, err
		}
		if coinbase == nil {
			cb := Prove(b, 0)
			coinbase = &cb
		}
		s.Claims = append(s.Claims, Found{
			Txid: tx.TxHash(), BTCHeight: b.Height, Fee: fee, VSize: VSize(tx), Key: key, BlockWeight: weight,
			Proof: Prove(b, i), Coinbase: *coinbase,
		})
	}
	return s, nil
}

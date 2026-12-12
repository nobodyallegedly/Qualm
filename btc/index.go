package btc

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"sync"

	"github.com/btcsuite/btcd/chaincfg/chainhash"
	"github.com/btcsuite/btcd/wire"

	"github.com/nobodyallegedly/qualm/qlm"
	"github.com/nobodyallegedly/qualm/store"
)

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

// Index follows Bitcoin through a Source, scanning each block once it has
// Depth confirmations, and remembers the headers, median fee rates and
// in-transaction claims, so pruned blocks are never needed again.
type Index struct {
	src   Source
	db    *store.DB
	Depth int64 // confirmations required before a block is scanned
	Start int64 // first height to scan

	mu      sync.RWMutex
	scanned map[int64]*Scanned
	claims  map[chainhash.Hash]int64 // in-transaction claims by txid
	next    int64

	// History covers the heights before Start, for claims on old
	// transactions; nil if none was loaded.
	History *History
	headers map[int64]wire.BlockHeader // cached headers before Start
}

const bucketBTC = "btc"

// NewIndex creates an index that scans from start (which should be at least
// ReferenceWindow blocks before the first height claims are read from).
func NewIndex(src Source, db *store.DB, start, depth int64) (*Index, error) {
	ix := &Index{src: src, db: db, Depth: depth, Start: start, scanned: map[int64]*Scanned{}, claims: map[chainhash.Hash]int64{}, next: start,
		headers: map[int64]wire.BlockHeader{}}
	err := db.Each(bucketBTC, func(_, v []byte) bool {
		s := new(Scanned)
		if json.Unmarshal(v, s) == nil {
			ix.add(s)
			if s.Height >= ix.next {
				ix.next = s.Height + 1
			}
		}
		return true
	})
	return ix, err
}

// Final is the highest scanned height.
func (ix *Index) Final() int64 {
	ix.mu.RLock()
	defer ix.mu.RUnlock()
	return ix.next - 1
}

// Sync scans every block that has reached Depth confirmations.
func (ix *Index) Sync(ctx context.Context) error {
	tip, err := ix.src.TipHeight(ctx)
	if err != nil {
		return err
	}
	for h := ix.Final() + 1; h <= tip-ix.Depth+1; h++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		b, err := ix.src.Block(ctx, h)
		if err != nil {
			return err
		}
		s, err := Scan(b)
		if err != nil {
			return fmt.Errorf("scan bitcoin block %d: %w", h, err)
		}
		if err := ix.db.Put(bucketBTC, store.HeightKey(h), s); err != nil {
			return err
		}
		ix.mu.Lock()
		ix.add(s)
		ix.next = h + 1
		ix.mu.Unlock()
	}
	return nil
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

// Get returns the scanned record for a height.
func (ix *Index) Get(h int64) (*Scanned, bool) {
	ix.mu.RLock()
	defer ix.mu.RUnlock()
	s, ok := ix.scanned[h]
	return s, ok
}

// HeaderAt implements HeaderSource for final heights: scanned ones from the
// index, and older ones from the source, which keeps every header.
func (ix *Index) HeaderAt(h int64) (wire.BlockHeader, error) {
	var hdr wire.BlockHeader
	if h < ix.Start && h >= 0 {
		ix.mu.RLock()
		hdr, ok := ix.headers[h]
		ix.mu.RUnlock()
		if ok {
			return hdr, nil
		}
		hdr, err := ix.src.Header(context.Background(), h)
		if err != nil {
			return hdr, err
		}
		ix.mu.Lock()
		ix.headers[h] = hdr
		ix.mu.Unlock()
		return hdr, nil
	}
	s, ok := ix.Get(h)
	if !ok {
		return hdr, fmt.Errorf("bitcoin block %d is not final yet", h)
	}
	err := hdr.Deserialize(bytes.NewReader(s.Header))
	return hdr, err
}

// WeightAt returns a final block's weight, if known.
func (ix *Index) WeightAt(h int64) (int64, bool) {
	if h < ix.Start {
		if ix.History == nil || h < 0 || h >= int64(len(ix.History.Weight)) {
			return 0, false
		}
		return ix.History.Weight[h], true
	}
	s, ok := ix.Get(h)
	if !ok {
		return 0, false
	}
	return s.Weight, true
}

// ReferenceRate returns the reference fee rate (sat/kvB) for a transaction
// confirmed at height h: the lower median of the median fee rates of the
// ReferenceWindow blocks before h, skipping empty blocks. Heights before the
// index's start come from its History; without one they are absent.
func (ix *Index) ReferenceRate(h int64) int64 {
	ix.mu.RLock()
	defer ix.mu.RUnlock()
	var meds []int64
	for x := h - ReferenceWindow; x < h; x++ {
		if x < ix.Start {
			if ix.History != nil && x >= 0 && x < int64(len(ix.History.Median)) && ix.History.Median[x] >= 0 {
				meds = append(meds, ix.History.Median[x])
			}
			continue
		}
		if s, ok := ix.scanned[x]; ok && s.HasMedian {
			meds = append(meds, s.Median)
		}
	}
	return ReferenceRate(meds)
}

func (ix *Index) add(s *Scanned) {
	ix.scanned[s.Height] = s
	for _, c := range s.Claims {
		ix.claims[c.Txid] = s.Height
	}
}

// FindClaim returns an in-transaction claim found in a final block.
func (ix *Index) FindClaim(txid chainhash.Hash) (Found, bool) {
	ix.mu.RLock()
	defer ix.mu.RUnlock()
	h, ok := ix.claims[txid]
	if !ok {
		return Found{}, false
	}
	for _, c := range ix.scanned[h].Claims {
		if c.Txid == txid {
			return c, true
		}
	}
	return Found{}, false
}

//go:build !(js && wasm)

package btc

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"sync"

	"github.com/btcsuite/btcd/chaincfg/chainhash"
	"github.com/btcsuite/btcd/wire"

	"github.com/nobodyallegedly/qualm/store"
)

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

// Get returns the scanned record for a height.
func (ix *Index) Get(h int64) (*Scanned, bool) {
	ix.mu.RLock()
	defer ix.mu.RUnlock()
	s, ok := ix.scanned[h]
	return s, ok
}

// HeaderAt implements HeaderSource: scanned heights from the index, older
// ones from the source (cached; a pruned node keeps every header), and
// heights not final yet from the source, uncached.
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
		// Not final yet: ask the source, uncached, since a recent block can
		// still be reorganised away. Genesis may anchor to such a block; no
		// claim can reach one, because claims wait for 100 confirmations.
		return ix.src.Header(context.Background(), h)
	}
	err := hdr.Deserialize(bytes.NewReader(s.Header))
	return hdr, err
}

// WeightAt returns a final block's weight, if known.
func (ix *Index) WeightAt(h int64) (int64, bool) {
	s, ok := ix.Get(h)
	if !ok {
		return 0, false
	}
	return s.Weight, true
}

// ReferenceRate returns the reference fee rate (sat/kvB) for a transaction
// confirmed at height h: the lower median of the median fee rates of the
// ReferenceWindow blocks before h, skipping empty blocks. The index starts
// a full window before the anchor, so every claimable height has one.
func (ix *Index) ReferenceRate(h int64) int64 {
	ix.mu.RLock()
	defer ix.mu.RUnlock()
	var meds []int64
	for x := h - ReferenceWindow; x < h; x++ {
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

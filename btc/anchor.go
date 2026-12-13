package btc

import (
	"context"
	"errors"
	"fmt"
	"sort"

	"github.com/btcsuite/btcd/wire"
)

// HeaderAt reads one header by height. Both a Source (through a context)
// and a validator's index can supply one.
type HeaderAt func(height int64) (wire.BlockHeader, error)

// MedianTimePast is the median of the timestamps of block h and the ten
// before it, as Bitcoin's consensus rules define it. It never decreases from
// one block to the next, and no single miner can move it.
func MedianTimePast(header HeaderAt, h int64) (int64, error) {
	if h < 10 {
		return 0, errors.New("median time past needs eleven blocks")
	}
	ts := make([]int64, 0, 11)
	for x := h - 10; x <= h; x++ {
		hdr, err := header(x)
		if err != nil {
			return 0, err
		}
		ts = append(ts, hdr.Timestamp.Unix())
	}
	sort.Slice(ts, func(i, j int) bool { return ts[i] < ts[j] })
	return ts[5], nil
}

// IsAnchor reports whether block h is the anchor the rule picks for after:
// the first block whose median time past is at or after it.
func IsAnchor(header HeaderAt, h, after int64) (bool, error) {
	m, err := MedianTimePast(header, h)
	if err != nil || m < after {
		return false, err
	}
	prev, err := MedianTimePast(header, h-1)
	if err != nil {
		return false, err
	}
	return prev < after, nil
}

// FindAnchor returns the height of the first block at or below tip whose
// median time past is at or after after, and that median time past.
func FindAnchor(ctx context.Context, src Source, tip, after int64) (int64, int64, error) {
	header := func(h int64) (wire.BlockHeader, error) { return src.Header(ctx, h) }
	if m, err := MedianTimePast(header, tip); err != nil {
		return 0, 0, err
	} else if m < after {
		return 0, 0, fmt.Errorf("no bitcoin block yet has a median time past at or after %d", after)
	}
	lo, hi := int64(11), tip // MTP(lo−1) may be ≥ after only if the answer is ≤ 11
	for lo < hi {
		mid := lo + (hi-lo)/2
		m, err := MedianTimePast(header, mid)
		if err != nil {
			return 0, 0, err
		}
		if m >= after {
			hi = mid
		} else {
			lo = mid + 1
		}
	}
	m, err := MedianTimePast(header, lo)
	return lo, m, err
}

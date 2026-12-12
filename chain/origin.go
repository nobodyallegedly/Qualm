package chain

import (
	"fmt"
	"slices"
	"sort"

	"github.com/nobodyallegedly/qualm/decay"
	"github.com/nobodyallegedly/qualm/qlm"
)

// A fee claimed from Bitcoin decays from its origin: QLM minted against it
// arrives worth what it would be had it existed since the Bitcoin block that
// paid the fee. Waiting to claim saves nothing. Before Qualm's genesis there
// was no index, and the ceiling rate (the "nobody is using it" rate the
// chain starts at) applies from the block's median time past to genesis;
// from genesis on, the index the chain actually had.

// RateSegment records a decay rate in force: from block Height on, the index
// grew by Lambda per block, starting from D at Time (the time of the block
// that set the rate, or genesis).
type RateSegment struct {
	Height int64       `json:"height"`
	Time   int64       `json:"time"`
	D      decay.Index `json:"d"`
	Lambda uint64      `json:"lambda"`
}

// originBlockSeconds is the nominal block interval the origin rule counts in.
const originBlockSeconds = 60

// OriginIndex returns the decay index a fee paid at Bitcoin median time t
// had reached by index d (the claiming block's): pre counts whole 60-second
// intervals before genesis, decayed at the ceiling λ, and post is the index
// at t after genesis. The decay owed is (d − post) + pre·λ_ceiling.
//
// After genesis, the index at t is read from the rate segment in force at t,
// as D + λ·⌊(t − Time)/60⌋, but never past the next segment's start or d.
func OriginIndex(segments []RateSegment, genesisTime, t int64, d decay.Index) (pre uint64, post decay.Index) {
	if t < genesisTime {
		return uint64(genesisTime-t) / originBlockSeconds, decay.Index{}
	}
	i := sort.Search(len(segments), func(i int) bool { return segments[i].Time > t }) - 1
	if i < 0 {
		return 0, decay.Index{}
	}
	sg := segments[i]
	limit := d
	if i+1 < len(segments) && segments[i+1].D.Less(limit) {
		limit = segments[i+1].D
	}
	// t is a Bitcoin timestamp (32 bits), so λ·n stays far inside the index.
	n := uint64(t-sg.Time) / originBlockSeconds
	post = sg.D.AddN(sg.Lambda, n)
	if limit.Less(post) {
		post = limit
	}
	return 0, post
}

// OriginValue is what nominal pangs, paid as a Bitcoin fee at median time
// t, are worth when minted at index d.
func OriginValue(nominal qlm.Amount, segments []RateSegment, genesisTime int64, ceilingLambda uint64, t int64, d decay.Index) qlm.Amount {
	pre, post := OriginIndex(segments, genesisTime, t, d)
	owed := d.Sub(post).AddN(ceilingLambda, pre)
	return decay.Value(nominal, decay.Index{}, owed)
}

// MedianTimePast is a Bitcoin block's median time past as bitcoind reports
// it (`mediantime`): the median timestamp of the block and the ten before it.
func MedianTimePast(claims Claims, h int64) (int64, error) {
	var ts []int64
	for i := max(0, h-10); i <= h; i++ {
		hdr, err := claims.HeaderAt(i)
		if err != nil {
			return 0, fmt.Errorf("bitcoin header %d: %w", i, err)
		}
		ts = append(ts, hdr.Timestamp.Unix())
	}
	slices.Sort(ts)
	return ts[len(ts)/2], nil
}

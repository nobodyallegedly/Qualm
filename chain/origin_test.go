package chain

import (
	"encoding/json"
	"flag"
	"os"
	"testing"

	"github.com/nobodyallegedly/qualm/btc"
	"github.com/nobodyallegedly/qualm/decay"
	"github.com/nobodyallegedly/qualm/qlm"
)

var updateOrigin = flag.Bool("update-origin", false, "rewrite testdata/origin_vectors.json")

type originVector struct {
	Label       string     `json:"label"`
	GenesisTime int64      `json:"genesis_time"`
	CeilingPPM  uint32     `json:"ceiling_ppm"`
	LambdaQ64   uint64     `json:"lambda_q64"`
	MTP         int64      `json:"mtp"`
	ClaimHeight int64      `json:"claim_height"` // blocks after genesis, all at the ceiling
	Nominal     qlm.Amount `json:"nominal"`
	PreBlocks   uint64     `json:"pre_blocks"`
	OwedQ64     string     `json:"owed_q64"` // decay owed, in 2^-64 nats
	Value       qlm.Amount `json:"value"`
}

// TestOriginVectors: 0.1 BTC of fee paid in 2010, 2017 and 2024, claimed in
// the first block after a genesis on 26 December 2026. Checked independently
// by testdata/check_origin.py.
func TestOriginVectors(t *testing.T) {
	const genesis = 1798243200 // 2026-12-26T00:00:00Z
	lc := decay.Lambda(2300)
	segs := []RateSegment{{Height: 1, Time: genesis, Lambda: lc}}
	cases := []struct {
		label string
		mtp   int64
	}{
		{"2010-07-17", 1279324800},
		{"2017-12-22", 1513900800},
		{"2024-04-20", 1713571200},
		{"genesis day", genesis},
		{"one minute before genesis", genesis - 60},
	}
	var got []originVector
	for _, c := range cases {
		d := decay.Index{}.Add(lc) // index after block 1
		pre, post := OriginIndex(segs, genesis, c.mtp, d)
		owed := d.Sub(post).AddN(lc, pre)
		v := OriginValue(10_000_000, segs, genesis, lc, c.mtp, d)
		got = append(got, originVector{c.label, genesis, 2300, lc, c.mtp, 1, 10_000_000, pre, owed.Big().String(), v})
	}
	path := "testdata/origin_vectors.json"
	if *updateOrigin {
		data, _ := json.MarshalIndent(got, "", "  ")
		if err := os.WriteFile(path, append(data, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var want []originVector
	if err := json.Unmarshal(data, &want); err != nil {
		t.Fatal(err)
	}
	if len(want) != len(got) {
		t.Fatalf("%d vectors on file, %d computed", len(want), len(got))
	}
	for i := range want {
		if want[i] != got[i] {
			t.Errorf("%s: got %+v, want %+v", want[i].Label, got[i], want[i])
		}
	}
	// Sanity: older fees arrive with less, and nothing arrives with more.
	for i := 1; i < 3; i++ {
		if got[i-1].Value >= got[i].Value {
			t.Errorf("%s arrives with %d, not less than %s's %d", got[i-1].Label, got[i-1].Value, got[i].Label, got[i].Value)
		}
	}
	if got[3].Value >= 10_000_000 || got[3].Value < 9_999_000 {
		t.Errorf("a fee from genesis day decays one block's worth, got %d", got[3].Value)
	}
}

// TestOriginAfterGenesis: a fee paid after genesis decays by the index the
// chain had since then, so claiming late saves nothing.
func TestOriginAfterGenesis(t *testing.T) {
	const g = 1_000_000_000
	l1, l2 := decay.Lambda(2300), decay.Lambda(500)
	// Rate 2300 from genesis; at block 10080 (time g+10080*60) it drops to 500.
	dWeek := decay.Index{}.AddN(l1, 10080)
	segs := []RateSegment{{1, g, decay.Index{}, l1}, {10081, g + 10080*60, dWeek, l2}}
	now := dWeek.AddN(l2, 20160) // two weeks later
	cases := []struct {
		t    int64
		want decay.Index
	}{
		{g, decay.Index{}},
		{g + 600, decay.Index{}.AddN(l1, 10)},
		{g + 10080*60 - 1, decay.Index{}.AddN(l1, 10079)},
		{g + 10080*60, dWeek},
		{g + 10080*60 + 60*100, dWeek.AddN(l2, 100)},
		{g + 10080*60 + 60*100 + 59, dWeek.AddN(l2, 100)},
		{g + 10_000_000, now}, // past the claiming block: capped, nothing owed
	}
	for _, c := range cases {
		pre, post := OriginIndex(segs, g, c.t, now)
		if pre != 0 || post != c.want {
			t.Errorf("t=g+%d: pre %d post %v, want %v", c.t-g, pre, post, c.want)
		}
	}
	// Blocks slower than a minute: the first segment's time-based index
	// stops at the next segment's start rather than overrunning it.
	slow := []RateSegment{{1, g, decay.Index{}, l1}, {10081, g + 20160*60, dWeek, l2}}
	if _, post := OriginIndex(slow, g, g+15000*60, now); post != dWeek {
		t.Errorf("overran the segment: %v", post)
	}
	// What arrives equals what a coin held since origin is worth.
	held := decay.Value(1_000_000, decay.Index{}.AddN(l1, 10), now)
	if v := OriginValue(1_000_000, segs, g, l1, g+600, now); v != held {
		t.Errorf("late claim got %d, holding since origin gives %d", v, held)
	}
}

// TestClaimsBeforeGenesisArriveDecayed runs both claim paths, an OP_RETURN
// claim and an after-the-fact claim, on Bitcoin blocks mined a year before
// Qualm's genesis.
func TestClaimsBeforeGenesisArriveDecayed(t *testing.T) {
	h := newHarnessRule(t, 0, qlm.PubKey{}, decay.DefaultRule())
	tip, _ := h.btc.TipHeight(t.Context())
	hdr, _ := h.btc.Header(t.Context(), tip)
	p := h.s.Params
	p.GenesisTime = hdr.Timestamp.Unix() + 52*decay.BlocksPerWeek*60 + 3600 // a year and an hour after the tip
	h.s, _ = Genesis(p)

	alice, bob := qlm.NewPrivKey(), qlm.NewPrivKey()
	ak := alice.PubKey()
	if _, err := h.btc.Pay(50_000, &ak); err != nil {
		t.Fatal(err)
	}
	k := newP2WPKH()
	tx := h.spend(40_000, []btcKey{k}, []int64{1_000_000})
	for i := 0; i < 4; i++ {
		h.next(h.boot)
	}
	c := h.inputClaim(tx.TxHash(), 0, k, bob.PubKey())
	b := h.nextWith(h.boot, nil, []btc.InputClaim{c})
	if len(b.InputMints) != 1 {
		t.Fatal("after-the-fact claim not minted")
	}
	var mints []struct {
		label           string
		nominal, amount qlm.Amount
		origin          int64
	}
	for _, blk := range h.blocks {
		for _, m := range blk.Mints {
			if m.Claim.Key == ak {
				mints = append(mints, struct {
					label           string
					nominal, amount qlm.Amount
					origin          int64
				}{"op_return", m.Nominal, m.Amount, m.Origin})
			}
		}
	}
	m := b.InputMints[0]
	mints = append(mints, struct {
		label           string
		nominal, amount qlm.Amount
		origin          int64
	}{"input", m.Nominal, m.Amount, m.Origin})
	if len(mints) != 2 {
		t.Fatalf("%d mints", len(mints))
	}
	for _, x := range mints {
		if x.origin >= p.GenesisTime || x.nominal == 0 {
			t.Fatalf("%s: origin %d, nominal %d", x.label, x.origin, x.nominal)
		}
		years := float64(p.GenesisTime-x.origin) / (365.25 * 86400)
		ratio := float64(x.amount) / float64(x.nominal)
		// At the ceiling, 0.23% a week, a year leaves about 88.7%.
		if years < 0.99 || years > 1.02 || ratio < 0.885 || ratio > 0.889 {
			t.Errorf("%s: %.3f years before genesis, %d of %d arrived (%.4f)", x.label, years, x.amount, x.nominal, ratio)
		}
	}
	if h.s.Totals.MintedNominal <= h.s.Totals.Minted || h.s.Totals.Minted == 0 {
		t.Errorf("totals: nominal %d, minted %d", h.s.Totals.MintedNominal, h.s.Totals.Minted)
	}
	if b.Header.MintedNominal != m.Nominal || b.Header.Minted != m.Amount {
		t.Errorf("header: nominal %d minted %d", b.Header.MintedNominal, b.Header.Minted)
	}
	// Claiming it again, or at another block, cannot change what arrives:
	// the amount depends only on the origin and the claiming block's index.
	if got := OriginValue(m.Nominal, h.s.Segments, p.GenesisTime, decay.Lambda(p.Decay.CeilingPPM), m.Origin, b.Header.D); got != m.Amount {
		t.Errorf("recomputed %d, minted %d", got, m.Amount)
	}
}

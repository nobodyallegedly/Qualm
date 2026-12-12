package btc

import (
	"context"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/nobodyallegedly/qualm/qlm"
)

func TestMockServesRPC(t *testing.T) {
	m := NewMock(5, 7)
	k := qlm.NewPrivKey().PubKey()
	if _, err := m.Pay(12_345, &k); err != nil {
		t.Fatal(err)
	}
	m.Mine(2)
	srv := httptest.NewServer(m)
	defer srv.Close()
	r := &RPCSource{URL: srv.URL}
	ctx := context.Background()
	tip, err := r.TipHeight(ctx)
	if err != nil || tip != 7 {
		t.Fatalf("tip %d, %v", tip, err)
	}
	for h := int64(0); h <= tip; h++ {
		got, err := r.Block(ctx, h)
		if err != nil {
			t.Fatal(err)
		}
		want, _ := m.Block(ctx, h)
		if got.Hash() != want.Hash() || !reflect.DeepEqual(got.PrevOutValues[1:], want.PrevOutValues[1:]) || len(got.Txs) != len(want.Txs) {
			t.Fatalf("block %d differs over RPC: %v %v %v %v", h, got.Hash() == want.Hash(), got.PrevOutValues, want.PrevOutValues, len(got.Txs) == len(want.Txs))
		}
		hdr, err := r.Header(ctx, h)
		if err != nil || hdr.BlockHash() != want.Hash() {
			t.Fatalf("header %d: %v", h, err)
		}
	}
}

func TestParseBTCLeadingZeros(t *testing.T) {
	for in, want := range map[string]int64{"0.00000770": 770, "50.00000770": 5_000_000_770, "1": 100_000_000, "0.1": 10_000_000,
		"21000000.00000000": 2_100_000_000_000_000, "0.00000008": 8, "0.00000009": 9, "0.00000010": 10} {
		if got, err := ParseBTC(in); err != nil || got != want {
			t.Errorf("ParseBTC(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
	for _, bad := range []string{"", ".5", "-1", "1.123456789", "abc", "1.-5", "0x10"} {
		if _, err := ParseBTC(bad); err == nil {
			t.Errorf("ParseBTC(%q) accepted", bad)
		}
	}
}

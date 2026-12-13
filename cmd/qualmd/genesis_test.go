package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/nobodyallegedly/qualm/btc"
	"github.com/nobodyallegedly/qualm/chain"
)

// The mock's block h is stamped 1,700,000,000 + 600·h, so its median time
// past is the stamp of block h − 5.
func mockMTP(h int64) int64 { return 1_700_000_000 + 600*(h-5) }

func TestInitGenesisFollowsTheAnchorRule(t *testing.T) {
	dir := t.TempDir()
	mock := btc.NewMock(btc.ReferenceWindow+150, 12)
	out := filepath.Join(dir, "genesis.json")
	ctx := context.Background()
	want := int64(btc.ReferenceWindow + 100)
	// A time between two medians picks the later block.
	if err := initGenesis(ctx, mock, out, mockMTP(want)-300); err != nil {
		t.Fatal(err)
	}
	var p chain.Params
	if err := readJSON(out, &p); err != nil {
		t.Fatal(err)
	}
	hdr, _ := mock.Header(ctx, want)
	if p.BTCStartHeight != want || p.BTCAnchor != hdr.BlockHash() || p.GenesisTime != mockMTP(want) || p.ChainID != "qualm" {
		t.Fatalf("bad genesis %+v", p)
	}
	if err := initGenesis(ctx, mock, out, mockMTP(want)); err == nil {
		t.Fatal("overwrote an existing genesis")
	}
	os.Remove(out)
	// Exactly on a median picks that block too.
	if err := initGenesis(ctx, mock, out, mockMTP(want)); err != nil {
		t.Fatal(err)
	}
	if err := readJSON(out, &p); err != nil || p.BTCStartHeight != want {
		t.Fatalf("anchor %d, want %d (%v)", p.BTCStartHeight, want, err)
	}
	os.Remove(out)
	tip, _ := mock.TipHeight(ctx)
	if err := initGenesis(ctx, mock, out, mockMTP(tip)); err == nil {
		t.Fatal("anchored to a block that is not deep enough")
	}
	if err := initGenesis(ctx, mock, out, mockMTP(tip)+600); err == nil {
		t.Fatal("anchored before the rule's time")
	}
}

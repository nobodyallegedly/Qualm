package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/nobodyallegedly/qualm/btc"
	"github.com/nobodyallegedly/qualm/chain"
	"github.com/nobodyallegedly/qualm/qlm"
)

func TestInitGenesis(t *testing.T) {
	dir := t.TempDir()
	k := qlm.NewPrivKey()
	keyFile := filepath.Join(dir, "validator.key")
	if err := os.WriteFile(keyFile, []byte(k.Hex()+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	mock := btc.NewMock(btc.ReferenceWindow+150, 12)
	out := filepath.Join(dir, "genesis.json")
	ctx := context.Background()
	if err := initGenesis(ctx, mock, out, "", 0, time.Unix(1_800_000_000, 0)); err == nil {
		t.Fatal("no key accepted")
	}
	if err := initGenesis(ctx, mock, out, keyFile, 0, time.Unix(1_800_000_000, 0)); err != nil {
		t.Fatal(err)
	}
	var p chain.Params
	if err := readJSON(out, &p); err != nil {
		t.Fatal(err)
	}
	tip, _ := mock.TipHeight(ctx)
	if want := tip - anchorConfirmations + 1; p.BTCStartHeight != want {
		t.Fatalf("anchor height %d, want %d", p.BTCStartHeight, want)
	}
	hdr, _ := mock.Header(ctx, p.BTCStartHeight)
	if p.BTCAnchor != hdr.BlockHash() || p.Bootstrap != k.PubKey() || p.ChainID != "qualm" || p.GenesisTime != 1_800_000_000 {
		t.Fatalf("bad genesis %+v", p)
	}
	if err := initGenesis(ctx, mock, out, keyFile, 0, time.Now()); err == nil {
		t.Fatal("overwrote an existing genesis")
	}
	os.Remove(out)
	if err := initGenesis(ctx, mock, out, keyFile, tip, time.Now()); err == nil {
		t.Fatal("anchored to a block that is not final")
	}
}

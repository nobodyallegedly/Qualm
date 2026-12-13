package main

import (
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"

	"github.com/btcsuite/btcd/txscript"
	"github.com/btcsuite/btcd/wire"

	"github.com/nobodyallegedly/qualm/btc"
	"github.com/nobodyallegedly/qualm/chain"
	"github.com/nobodyallegedly/qualm/qlm"
	"github.com/nobodyallegedly/qualm/wallet"
)

func call(t *testing.T, name string, args ...string) map[string]any {
	t.Helper()
	out, err := funcs[name](args)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	b, _ := json.Marshal(out)
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestKeysAndClaimOutput(t *testing.T) {
	k := call(t, "newKey")
	again := call(t, "keyInfo", k["priv"].(string))
	if again["address"] != k["address"] || again["pub"] != k["pub"] {
		t.Fatal("keyInfo disagrees with newKey")
	}
	if _, err := funcs["keyInfo"]([]string{"nonsense"}); err == nil {
		t.Fatal("accepted a bad key")
	}
	p := call(t, "parseAddress", k["address"].(string))
	if p["pub"] != k["pub"] {
		t.Fatal("parseAddress")
	}
	out := call(t, "claimOutput", k["address"].(string))
	script, _ := hex.DecodeString(out["script"].(string))
	tx := wire.NewMsgTx(2)
	tx.AddTxOut(wire.NewTxOut(0, script))
	got, ok := btc.ClaimKey(tx)
	if !ok || hex.EncodeToString(got[:]) != k["pub"] {
		t.Fatal("claim output does not name the key")
	}
	if !strings.HasPrefix(out["data"].(string), hex.EncodeToString([]byte("QLM"))) {
		t.Fatal("data")
	}
}

func TestSendSigns(t *testing.T) {
	k := qlm.NewPrivKey()
	utxos := []wallet.UTXO{
		{OutPoint: chain.OutPoint{Tx: qlm.Hash{1}, Index: 0}, Value: 50_000_000},
		{OutPoint: chain.OutPoint{Tx: qlm.Hash{2}, Index: 1}, Value: 80_000_000},
		{OutPoint: chain.OutPoint{Tx: qlm.Hash{3}, Index: 0}, Value: 90_000_000, Kind: chain.Stake},
	}
	to := qlm.NewPrivKey().PubKey().Address()
	req, _ := json.Marshal(sendReq{Priv: k.Hex(), UTXOs: utxos, Height: 10, To: to, Amount: "1", Fee: "0.000002"})
	out, err := send([]string{string(req)})
	if err != nil {
		t.Fatal(err)
	}
	tx := out.(map[string]any)["tx"].(chain.Tx)
	if len(tx.Inputs) != 2 || tx.Expiry != 10+wallet.Window {
		t.Fatalf("inputs %d expiry %d", len(tx.Inputs), tx.Expiry)
	}
	id := tx.ID()
	for _, in := range tx.Inputs {
		if !qlm.Verify(k.PubKey(), id, in.Sig) {
			t.Fatal("input not signed")
		}
	}
	req, _ = json.Marshal(sendReq{Priv: k.Hex(), UTXOs: utxos, Height: 10, To: to, Amount: "2", Fee: "0"})
	if _, err := send([]string{string(req)}); err == nil {
		t.Fatal("spent stake")
	}
}

// TestAssembleClaim feeds proofs in the shape a public Esplora service
// returns (Merkle branches as display-order hex) and checks the result is
// the claim the mock chain would assemble itself.
func TestAssembleClaim(t *testing.T) {
	m := btc.NewMock(btc.ReferenceWindow+10, 12)
	k := qlm.NewPrivKey()
	script, _ := txscript.NewScriptBuilder().AddOp(txscript.OP_TRUE).Script()
	op, err := m.Fund(script, 100_000)
	if err != nil {
		t.Fatal(err)
	}
	m.Mine(1)
	txid, err := m.SpendFrom([]wire.OutPoint{op}, 2_000)
	if err != nil {
		t.Fatal(err)
	}
	m.Mine(1)
	want, _, err := m.ProveInput(txid, 0, k.PubKey())
	if err != nil {
		t.Fatal(err)
	}
	esplora := func(p btc.ProvenTx) map[string]any {
		br := make([]string, len(p.Branch))
		for i, h := range p.Branch {
			br[i] = h.String()
		}
		return map[string]any{"height": p.Height, "raw": hex.EncodeToString(p.Raw), "index": p.Index, "branch": br}
	}
	var parents []map[string]any
	for _, p := range want.Parents {
		parents = append(parents, map[string]any{"tx": esplora(p.Tx), "coinbase": esplora(p.Coinbase)})
	}
	req := map[string]any{"tx": esplora(want.Tx), "coinbase": esplora(want.Coinbase), "parents": parents,
		"input": 0, "address": k.PubKey().Address(), "signature": "AUD="}
	b, _ := json.Marshal(req)
	got, err := assembleClaim([]string{string(b)})
	if err != nil {
		t.Fatal(err)
	}
	want.Signature = "AUD="
	gj, _ := json.Marshal(got)
	wj, _ := json.Marshal(want)
	if string(gj) != string(wj) {
		t.Fatalf("got %s\nwant %s", gj, wj)
	}
	ins := call(t, "txInputs", hex.EncodeToString(want.Tx.Raw))
	if ins["txid"] != txid.String() || ins["inputs"].([]any)[0].(map[string]any)["txid"] != op.Hash.String() {
		t.Fatalf("txInputs %v", ins)
	}
	// A branch in the wrong order no longer reaches the coinbase's root.
	if len(want.Tx.Branch) > 1 {
		br := req["tx"].(map[string]any)["branch"].([]string)
		br[0], br[1] = br[1], br[0]
		b, _ = json.Marshal(req)
		if _, err := assembleClaim([]string{string(b)}); err == nil {
			t.Fatal("accepted a reordered branch")
		}
	}
}

func TestSimulate(t *testing.T) {
	out, err := simulate([]string{`{"days":14,"btc_fees_per_day":500000000,"claimed_ppm":100000,"stake_ppm":300000}`})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(out)
	if !strings.Contains(string(b), `"days":[{`) {
		t.Fatalf("%s", b)
	}
}

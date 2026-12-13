package api

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/btcsuite/btcd/btcec/v2"
	"github.com/btcsuite/btcd/btcutil"
	"github.com/btcsuite/btcd/txscript"

	"github.com/nobodyallegedly/qualm/btc"
	"github.com/nobodyallegedly/qualm/chain"
	"github.com/nobodyallegedly/qualm/node"
	"github.com/nobodyallegedly/qualm/qlm"
	"github.com/nobodyallegedly/qualm/store"
)

// TestDevnetEndToEnd runs a validator against a mock Bitcoin chain through
// the HTTP API: claim, wait for depth, mint, send, restart and replay.
func TestDevnetEndToEnd(t *testing.T) {
	dir := t.TempDir()
	mock := btc.NewMock(btc.ReferenceWindow+10, 12)
	val := qlm.NewPrivKey()
	p := chain.DefaultParams()
	p.ChainID = "qualm-apitest"
	p.ClaimDepth = 100
	tip, _ := mock.TipHeight(t.Context())
	p.BTCStartHeight = tip - p.ClaimDepth + 1
	p.AnchorAfter = 0
	vk := val.PubKey()
	if _, err := mock.Pay(1, &vk); err != nil { // val is the first claimant
		t.Fatal(err)
	}
	mock.Mine(int(p.ClaimDepth))

	db, _ := store.Open(dir + "/chain.db")
	n, err := node.New(node.Config{DB: db, Params: p, BTC: mock, Key: &val, Interval: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(New(n, mock))
	defer srv.Close()
	now := time.Unix(p.GenesisTime, 0)
	step := func(k int) {
		for i := 0; i < k; i++ {
			if err := n.Index().Sync(t.Context()); err != nil {
				t.Fatal(err)
			}
			now = now.Add(time.Minute)
			if _, err := n.Produce(now); err != nil {
				t.Fatal(err)
			}
		}
	}
	call := func(method, path string, body, out any) int {
		var r *http.Response
		var err error
		if method == "GET" {
			r, err = http.Get(srv.URL + path)
		} else {
			data, _ := json.Marshal(body)
			r, err = http.Post(srv.URL+path, "application/json", bytes.NewReader(data))
		}
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		if out != nil {
			_ = json.NewDecoder(r.Body).Decode(out)
		}
		return r.StatusCode
	}

	alice, bob := qlm.NewPrivKey(), qlm.NewPrivKey()
	var paid struct{ Txid string }
	if c := call("POST", "/dev/bitcoin/pay", map[string]any{"key": alice.PubKey().Address(), "fee_sats": 1500, "mine": 100}, &paid); c != 200 {
		t.Fatalf("pay: %d", c)
	}
	step(40) // the first claimant's 100 confirmations came first
	var claim struct {
		Status string
		Mint   chain.Mint
	}
	call("GET", "/v1/claims/"+paid.Txid, nil, &claim)
	if claim.Status != "minted" || claim.Mint.Amount != 1500 {
		t.Fatalf("claim: %+v", claim)
	}

	var addr struct {
		Balance qlm.Amount
		UTXOs   []struct{ OutPoint chain.OutPoint }
	}
	step(10)
	call("GET", "/v1/addresses/"+alice.PubKey().Address(), nil, &addr)
	if addr.Balance <= 1490 || addr.Balance > 1500 || len(addr.UTXOs) != 1 {
		t.Fatalf("alice: %+v", addr)
	}
	tx := chain.Tx{RebateTo: alice.PubKey(), Inputs: []chain.Input{{Prev: addr.UTXOs[0].OutPoint}},
		Outputs: []chain.Output{{Value: 1000, Key: bob.PubKey()}}}
	tx.Sign(alice, func(chain.OutPoint) (qlm.PubKey, bool) { return alice.PubKey(), true })
	if c := call("POST", "/v1/txs", tx, nil); c != 202 {
		t.Fatalf("submit: %d", c)
	}
	step(1)
	var got struct {
		Status string
		Fee    qlm.Amount
		Rebate qlm.Amount
	}
	call("GET", "/v1/txs/"+tx.ID().String(), nil, &got)
	if got.Status != "included" || got.Fee < 490 || got.Rebate > got.Fee/2 {
		t.Fatalf("tx: %+v", got)
	}
	var supply struct {
		InExistence    qlm.Amount `json:"in_existence"`
		Minted         qlm.Amount `json:"minted"`
		FeesDestroyed  qlm.Amount `json:"fees_destroyed"`
		PotDestroyed   qlm.Amount `json:"pot_destroyed"`
		HalfEmptyShare float64    `json:"minted_half_empty_share"`
	}
	call("GET", "/v1/supply", nil, &supply)
	if supply.InExistence != supply.Minted-supply.FeesDestroyed-supply.PotDestroyed {
		t.Fatalf("supply: %+v", supply)
	}
	// Every mock Bitcoin block is nearly empty.
	if supply.HalfEmptyShare != 1 {
		t.Fatalf("half-empty share %v", supply.HalfEmptyShare)
	}
	var dec struct {
		Rate uint32 `json:"rate_ppm"`
		Next int64  `json:"next_update"`
	}
	call("GET", "/v1/decay", nil, &dec)
	if dec.Rate != 2300 || dec.Next != 10_080 {
		t.Fatalf("decay: %+v", dec)
	}

	// An after-the-fact claim, end to end: fund a P2WPKH key on the mock
	// chain, spend it, prove it, sign the claim message with BIP-322, submit.
	bk, _ := btcec.NewPrivateKey()
	wpkh, _ := txscript.NewScriptBuilder().AddOp(txscript.OP_0).AddData(btcutil.Hash160(bk.PubKey().SerializeCompressed())).Script()
	var funded struct {
		Txid string
		Vout uint32
	}
	if c := call("POST", "/dev/bitcoin/fund", map[string]any{"script": hex.EncodeToString(wpkh), "value_sats": 80_000}, &funded); c != 200 {
		t.Fatalf("fund: %d", c)
	}
	var spent struct{ Txid string }
	call("POST", "/dev/bitcoin/spend", map[string]any{"inputs": []any{map[string]any{"txid": funded.Txid, "vout": funded.Vout}}, "fee_sats": 1200, "mine": 100}, &spent)
	step(20)
	var proved struct {
		Claim   btc.InputClaim
		Script  qlm.HexBytes
		Message string
	}
	if c := call("POST", "/dev/bitcoin/prove", map[string]any{"txid": spent.Txid, "input": 0, "to": bob.PubKey().Address()}, &proved); c != 200 {
		t.Fatalf("prove: %d", c)
	}
	var msg struct{ Message string }
	call("GET", "/v1/claim-message?txid="+spent.Txid+"&input=0&to="+bob.PubKey().Address(), nil, &msg)
	if msg.Message != proved.Message || !strings.HasPrefix(msg.Message, "Qualm claim\n") {
		t.Fatalf("claim message: %q", msg.Message)
	}
	sig, err := btc.SignBIP322(bk, proved.Script, []byte(msg.Message))
	if err != nil {
		t.Fatal(err)
	}
	proved.Claim.Signature = sig
	var sub struct {
		Status string
		Mint   chain.InputMint
	}
	if c := call("POST", "/v1/claims", proved.Claim, &sub); c != 202 || sub.Mint.Amount != min(1200, sub.Mint.Cap) || sub.Mint.Amount == 0 {
		t.Fatalf("submit claim: %d %+v", c, sub)
	}
	step(1)
	var st struct {
		Status string
		Inputs []map[string]any
	}
	call("GET", "/v1/claims/"+spent.Txid, nil, &st)
	if len(st.Inputs) != 1 || st.Inputs[0]["status"] != "minted" {
		t.Fatalf("claim status: %+v", st)
	}
	if c := call("POST", "/v1/claims", proved.Claim, nil); c != 422 {
		t.Fatalf("second claim on the same input: %d", c)
	}

	// Restart: the ledger replays to the same tip.
	tipBefore := n.State().Tip
	db.Close()
	db, _ = store.Open(dir + "/chain.db")
	defer db.Close()
	n2, err := node.New(node.Config{DB: db, Params: p, BTC: mock, Key: &val, Interval: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	if n2.State().Tip != tipBefore {
		t.Fatal("replay reached a different tip")
	}
}

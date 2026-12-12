package btc

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/btcsuite/btcd/btcutil"
	"github.com/btcsuite/btcd/chaincfg"
	"github.com/btcsuite/btcd/txscript"
)

// The vectors are copied unchanged from the BIP repository
// (bip-0322/basic-test-vectors.json and generated-test-vectors.json).

type bip322Case struct {
	Description string   `json:"description"`
	Message     string   `json:"message"`
	Address     string   `json:"address"`
	Type        string   `json:"type"`
	Signatures  []string `json:"bip322_signatures"`
	Signature   string   `json:"signature"`
	PrivateKeys []string `json:"private_keys"`
}

func loadBIP322(t *testing.T, path string) map[string]json.RawMessage {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func script(t *testing.T, addr string) []byte {
	a, err := btcutil.DecodeAddress(addr, &chaincfg.MainNetParams)
	if err != nil {
		t.Fatal(err)
	}
	s, err := txscript.PayToAddrScript(a)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestBIP322MessageHash(t *testing.T) {
	m := loadBIP322(t, "testdata/bip322/basic-test-vectors.json")
	var cases []struct {
		Message, MessageHash, ToSpend, ToSign, Address string
	}
	var raw []map[string]string
	_ = json.Unmarshal(m["tx_hashes"], &raw)
	for _, r := range raw {
		cases = append(cases, struct{ Message, MessageHash, ToSpend, ToSign, Address string }{
			r["message"], r["message_hash"], r["to_spend_tx_hash"], r["to_sign_tx_hash"], r["address"]})
	}
	if len(cases) == 0 {
		t.Fatal("no vectors")
	}
	for _, c := range cases {
		h := BIP322MessageHash([]byte(c.Message))
		if hex := h.String(); reverseHex(hex) != c.MessageHash {
			t.Errorf("message hash of %q: %s", c.Message, reverseHex(hex))
		}
		ts := bip322ToSpend([]byte(c.Message), script(t, c.Address))
		if got := ts.TxHash().String(); got != c.ToSpend {
			t.Errorf("to_spend of %q: %s want %s", c.Message, got, c.ToSpend)
		}
		if got := bip322ToSign(ts).TxHash().String(); got != c.ToSign {
			t.Errorf("to_sign of %q: %s want %s", c.Message, got, c.ToSign)
		}
	}
}

func reverseHex(s string) string {
	b := []byte(s)
	out := make([]byte, 0, len(b))
	for i := len(b) - 2; i >= 0; i -= 2 {
		out = append(out, b[i], b[i+1])
	}
	return string(out)
}

func TestBIP322Vectors(t *testing.T) {
	valid, invalid := 0, 0
	for _, f := range []string{"testdata/bip322/basic-test-vectors.json", "testdata/bip322/generated-test-vectors.json"} {
		m := loadBIP322(t, f)
		for _, group := range []string{"simple", "full"} {
			var cs []bip322Case
			_ = json.Unmarshal(m[group], &cs)
			for _, c := range cs {
				for _, sig := range c.Signatures {
					if err := VerifyBIP322(script(t, c.Address), []byte(c.Message), sig); err != nil {
						t.Errorf("%s %s %s %q: %v", f, group, c.Type, c.Message, err)
					}
					valid++
				}
			}
		}
		var cs []bip322Case
		_ = json.Unmarshal(m["error"], &cs)
		for _, c := range cs {
			if err := VerifyBIP322(script(t, c.Address), []byte(c.Message), c.Signature); err == nil {
				t.Errorf("%s: accepted %q", f, c.Description)
			}
			invalid++
		}
	}
	t.Logf("%d valid and %d invalid vectors", valid, invalid)
}

func TestBIP322SignRoundTrip(t *testing.T) {
	m := loadBIP322(t, "testdata/bip322/basic-test-vectors.json")
	var cs []bip322Case
	_ = json.Unmarshal(m["simple"], &cs)
	wif, err := btcutil.DecodeWIF(cs[0].PrivateKeys[0])
	if err != nil {
		t.Fatal(err)
	}
	key := wif.PrivKey
	pk := btcutil.Hash160(key.PubKey().SerializeCompressed())
	wpkh, _ := txscript.NewScriptBuilder().AddOp(txscript.OP_0).AddData(pk).Script()
	tr, _ := txscript.PayToTaprootScript(txscript.ComputeTaprootKeyNoScript(key.PubKey()))
	for _, s := range [][]byte{wpkh, tr} {
		sig, err := SignBIP322(key, s, []byte("Qualm"))
		if err != nil {
			t.Fatal(err)
		}
		if err := VerifyBIP322(s, []byte("Qualm"), sig); err != nil {
			t.Fatal(err)
		}
		if VerifyBIP322(s, []byte("Scruple"), sig) == nil {
			t.Fatal("signature verified for another message")
		}
	}
}

// Command qlm is a small command-line wallet for a Qualm node.
package main

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"sort"
	"strings"

	"github.com/nobodyallegedly/qualm/btc"
	"github.com/nobodyallegedly/qualm/chain"
	"github.com/nobodyallegedly/qualm/qlm"
)

const usage = `qlm: a command-line wallet for Qualm

  qlm keygen [-o file]                  create a key; prints its address
  qlm address -key file                 print a key's address
  qlm opreturn <address>                the Bitcoin output script that claims a tx's fee for <address>
  qlm balance <address> | -key file     balance now and in a year
  qlm send -key file -to addr -amount QLM [-fee QLM] [-stake]
  qlm stake -key file -amount QLM       lock QLM as validator stake
  qlm claim <bitcoin txid>              status of a proof-of-fee claim
  qlm claim-message -txid t -input n -to addr   the text to sign (BIP-322) to claim an input's share
  qlm submit-claim <claim.json>         submit a signed after-the-fact claim
  qlm status | supply | validators      node information
  qlm dev-claim -to addr -fee sats [-vbytes n]  devnet: pay a mock Bitcoin fee naming addr, and bury it

Global: -node URL (default $QUALM_NODE or http://127.0.0.1:7368)
`

var nodeURL = "http://127.0.0.1:7368"

func main() {
	if v := os.Getenv("QUALM_NODE"); v != "" {
		nodeURL = v
	}
	if len(os.Args) < 2 {
		fmt.Print(usage)
		os.Exit(2)
	}
	cmd, args := os.Args[1], os.Args[2:]
	var err error
	switch cmd {
	case "keygen":
		err = keygen(args)
	case "address":
		err = address(args)
	case "opreturn":
		err = opreturn(args)
	case "balance":
		err = balance(args)
	case "send":
		err = send(args, false)
	case "stake":
		err = send(args, true)
	case "claim":
		err = getPrint(args, "/v1/claims/")
	case "claim-message":
		err = claimMessage(args)
	case "submit-claim":
		err = submitClaim(args)
	case "status", "supply", "validators":
		err = getPrint(nil, "/v1/"+cmd)
	case "dev-claim":
		err = devClaim(args)
	default:
		fmt.Print(usage)
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "qlm:", err)
		os.Exit(1)
	}
}

func flags(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ExitOnError)
	fs.StringVar(&nodeURL, "node", nodeURL, "node API URL")
	return fs
}

func readKey(path string) (qlm.PrivKey, error) {
	if path == "" {
		return qlm.PrivKey{}, errors.New("-key is required")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return qlm.PrivKey{}, err
	}
	return qlm.PrivKeyFromHex(strings.TrimSpace(string(data)))
}

func keygen(args []string) error {
	fs := flags("keygen")
	out := fs.String("o", "", "write the key to this file (default: print it)")
	fs.Parse(args)
	k := qlm.NewPrivKey()
	if *out != "" {
		if _, err := os.Stat(*out); err == nil {
			return fmt.Errorf("%s exists; not overwriting", *out)
		}
		if err := os.WriteFile(*out, []byte(k.Hex()+"\n"), 0o600); err != nil {
			return err
		}
	} else {
		fmt.Println("secret: ", k.Hex())
	}
	fmt.Println("address:", k.PubKey().Address())
	return nil
}

func address(args []string) error {
	fs := flags("address")
	key := fs.String("key", "", "key file")
	fs.Parse(args)
	k, err := readKey(*key)
	if err != nil {
		return err
	}
	fmt.Println(k.PubKey().Address())
	return nil
}

func opreturn(args []string) error {
	if len(args) != 1 {
		return errors.New("usage: qlm opreturn <address>")
	}
	k, err := qlm.ParsePubKey(args[0])
	if err != nil {
		return err
	}
	fmt.Println("output script:", hex.EncodeToString(btc.ClaimScript(k)))
	fmt.Println("data (for bitcoin-cli createrawtransaction):", hex.EncodeToString(append([]byte("QLM"), k[:]...)))
	return nil
}

type addrView struct {
	Address        string     `json:"address"`
	Height         int64      `json:"height"`
	Balance        qlm.Amount `json:"balance"`
	BalanceInAYear qlm.Amount `json:"balance_in_a_year"`
	Staked         qlm.Amount `json:"staked"`
	UTXOs          []struct {
		OutPoint chain.OutPoint `json:"outpoint"`
		Kind     chain.OutKind  `json:"kind"`
		Value    qlm.Amount     `json:"value"`
	} `json:"utxos"`
}

func fetchAddr(a string) (*addrView, error) {
	var v addrView
	return &v, get("/v1/addresses/"+a, &v)
}

func balance(args []string) error {
	fs := flags("balance")
	key := fs.String("key", "", "key file")
	fs.Parse(args)
	var a string
	if *key != "" {
		k, err := readKey(*key)
		if err != nil {
			return err
		}
		a = k.PubKey().Address()
	} else if fs.NArg() == 1 {
		a = fs.Arg(0)
	} else {
		return errors.New("usage: qlm balance <address> | -key file")
	}
	v, err := fetchAddr(a)
	if err != nil {
		return err
	}
	fmt.Printf("%s at height %d\n  balance:       %s QLM\n  in a year:     %s QLM (at the current decay rate; spending it changes nothing)\n  of which stake: %s QLM\n",
		v.Address, v.Height, v.Balance, v.BalanceInAYear, v.Staked)
	return nil
}

func send(args []string, stake bool) error {
	fs := flags("send")
	key := fs.String("key", "", "key file")
	to := fs.String("to", "", "recipient address (default: yourself)")
	amt := fs.String("amount", "", "amount in QLM")
	feeS := fs.String("fee", "0.000002", "fee in QLM; it is destroyed, and up to half may be rebated")
	asStake := fs.Bool("stake", stake, "lock the amount as validator stake")
	fs.Parse(args)
	k, err := readKey(*key)
	if err != nil {
		return err
	}
	amount, err := qlm.ParseQLM(*amt)
	if err != nil {
		return err
	}
	fee, err := qlm.ParseQLM(*feeS)
	if err != nil {
		return err
	}
	dest := k.PubKey()
	if *to != "" {
		if dest, err = qlm.ParsePubKey(*to); err != nil {
			return err
		}
	}
	v, err := fetchAddr(k.PubKey().Address())
	if err != nil {
		return err
	}
	// Spend plain outputs, largest first, until amount + fee + a margin for
	// decay before inclusion is covered.
	sort.Slice(v.UTXOs, func(i, j int) bool { return v.UTXOs[i].Value > v.UTXOs[j].Value })
	const window = 60 // blocks the transaction stays valid
	tx := chain.Tx{RebateTo: k.PubKey(), Expiry: v.Height + window}
	owners := map[chain.OutPoint]bool{}
	var in qlm.Amount
	need := func() qlm.Amount { return amount + fee + in*window/10_000_000 + 1 }
	for _, u := range v.UTXOs {
		if in >= need() {
			break
		}
		if u.Kind != chain.Plain {
			continue
		}
		tx.Inputs = append(tx.Inputs, chain.Input{Prev: u.OutPoint})
		owners[u.OutPoint] = true
		in += u.Value
	}
	if in < need() {
		return fmt.Errorf("balance %s QLM is not enough for %s QLM plus a %s QLM fee", in, amount, fee)
	}
	kind := chain.Plain
	if *asStake {
		kind = chain.Stake
	}
	tx.Outputs = append(tx.Outputs, chain.Output{Value: amount, Key: dest, Kind: kind})
	// The decay margin returns as fee if unused; it is a few millionths.
	if change := in - need() + 1; change > 0 {
		tx.Outputs = append(tx.Outputs, chain.Output{Value: change, Key: k.PubKey()})
	}
	tx.Sign(k, func(op chain.OutPoint) (qlm.PubKey, bool) { return k.PubKey(), owners[op] })
	var res struct {
		ID  qlm.Hash   `json:"id"`
		Fee qlm.Amount `json:"fee_if_next"`
	}
	if err := post("/v1/txs", tx, &res); err != nil {
		return err
	}
	fmt.Printf("submitted %s\nfee if included next block: %s QLM (destroyed; up to half comes back as a rebate)\n", res.ID, res.Fee)
	return nil
}

func devClaim(args []string) error {
	fs := flags("dev-claim")
	to := fs.String("to", "", "address to mint to")
	fee := fs.Int64("fee", 2000, "Bitcoin fee in sats")
	vbytes := fs.Int64("vbytes", 0, "pad the transaction to about this many vbytes (the cap is size × the going rate)")
	fs.Parse(args)
	k, err := qlm.ParsePubKey(*to)
	if err != nil {
		return err
	}
	var st struct {
		Depth int64 `json:"claim_depth"`
	}
	if err := get("/v1/bitcoin", &st); err != nil {
		return err
	}
	var res struct {
		Txid string `json:"txid"`
	}
	if err := post("/dev/bitcoin/pay", map[string]any{"key": k.Address(), "fee_sats": *fee, "mine": st.Depth, "pad_outputs": max(0, (*vbytes-156)/31)}, &res); err != nil {
		return err
	}
	fmt.Printf("mock bitcoin tx %s paid %d sats and is %d blocks deep\ncheck with: qlm claim %s\n", res.Txid, *fee, st.Depth, res.Txid)
	return nil
}

func getPrint(args []string, path string) error {
	if strings.HasSuffix(path, "/") {
		if len(args) != 1 {
			return errors.New("missing argument")
		}
		path += args[0]
	}
	var v json.RawMessage
	if err := get(path, &v); err != nil && v == nil {
		return err
	}
	var buf bytes.Buffer
	_ = json.Indent(&buf, v, "", "  ")
	fmt.Println(buf.String())
	return nil
}

func get(path string, out any) error {
	resp, err := http.Get(nodeURL + path)
	if err != nil {
		return err
	}
	return decode(resp, out)
}

func post(path string, body, out any) error {
	data, _ := json.Marshal(body)
	resp, err := http.Post(nodeURL+path, "application/json", bytes.NewReader(data))
	if err != nil {
		return err
	}
	return decode(resp, out)
}

func decode(resp *http.Response, out any) error {
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode >= 300 {
		var e struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(data, &e) == nil && e.Error != "" {
			return errors.New(e.Error)
		}
		if raw, ok := out.(*json.RawMessage); ok {
			*raw = data
		}
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return json.Unmarshal(data, out)
}

func claimMessage(args []string) error {
	fs := flags("claim-message")
	txid := fs.String("txid", "", "bitcoin txid")
	input := fs.Uint("input", 0, "input index")
	to := fs.String("to", "", "address to mint to")
	fs.Parse(args)
	var res struct {
		Message string `json:"message"`
	}
	if err := get(fmt.Sprintf("/v1/claim-message?txid=%s&input=%d&to=%s", *txid, *input, *to), &res); err != nil {
		return err
	}
	fmt.Println(res.Message)
	return nil
}

func submitClaim(args []string) error {
	if len(args) != 1 {
		return errors.New("usage: qlm submit-claim <claim.json>")
	}
	data, err := os.ReadFile(args[0])
	if err != nil {
		return err
	}
	var v json.RawMessage
	if err := post("/v1/claims", json.RawMessage(data), &v); err != nil {
		return err
	}
	var buf bytes.Buffer
	_ = json.Indent(&buf, v, "", "  ")
	fmt.Println(buf.String())
	return nil
}

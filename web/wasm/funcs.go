package main

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/btcsuite/btcd/wire"

	"github.com/nobodyallegedly/qualm/btc"
	"github.com/nobodyallegedly/qualm/qlm"
	"github.com/nobodyallegedly/qualm/sim"
	"github.com/nobodyallegedly/qualm/wallet"
)

// funcs are the wallet's operations, kept free of syscall/js so they can be
// tested natively.
var funcs = map[string]func(args []string) (any, error){
	"newKey":        newKey,
	"keyInfo":       keyInfo,
	"parseAddress":  parseAddress,
	"claimOutput":   claimOutput,
	"send":          send,
	"txInputs":      txInputs,
	"assembleClaim": assembleClaim,
	"simulate":      simulate,
}

// simulate runs sim.Run on JSON sim.Params.
func simulate(args []string) (any, error) {
	s, err := arg(args, 0)
	if err != nil {
		return nil, err
	}
	var p sim.Params
	if err := json.Unmarshal([]byte(s), &p); err != nil {
		return nil, err
	}
	return sim.Run(p)
}

func arg(args []string, n int) (string, error) {
	if len(args) <= n {
		return "", fmt.Errorf("missing argument %d", n+1)
	}
	return strings.TrimSpace(args[n]), nil
}

type keyView struct {
	Priv    string `json:"priv,omitempty"`
	Pub     string `json:"pub"`
	Address string `json:"address"`
}

func view(k qlm.PrivKey) keyView {
	p := k.PubKey()
	return keyView{Priv: k.Hex(), Pub: hex.EncodeToString(p[:]), Address: p.Address()}
}

func newKey([]string) (any, error) { return view(qlm.NewPrivKey()), nil }

func keyInfo(args []string) (any, error) {
	s, err := arg(args, 0)
	if err != nil {
		return nil, err
	}
	k, err := qlm.PrivKeyFromHex(s)
	if err != nil {
		return nil, errors.New("that is not a Qualm key: a key is 64 hexadecimal characters")
	}
	return view(k), nil
}

func parseAddress(args []string) (any, error) {
	s, err := arg(args, 0)
	if err != nil {
		return nil, err
	}
	p, err := qlm.ParsePubKey(s)
	if err != nil {
		return nil, err
	}
	return keyView{Pub: hex.EncodeToString(p[:]), Address: p.Address()}, nil
}

func claimOutput(args []string) (any, error) {
	s, err := arg(args, 0)
	if err != nil {
		return nil, err
	}
	p, err := qlm.ParsePubKey(s)
	if err != nil {
		return nil, err
	}
	return map[string]string{
		"script": hex.EncodeToString(btc.ClaimScript(p)),
		"data":   hex.EncodeToString(append(append([]byte{}, btc.ClaimMagic...), p[:]...)),
	}, nil
}

type sendReq struct {
	Priv   string        `json:"priv"`
	UTXOs  []wallet.UTXO `json:"utxos"`
	Height int64         `json:"height"`
	To     string        `json:"to"`
	Amount string        `json:"amount"` // QLM, decimal
	Fee    string        `json:"fee"`    // QLM, decimal
	Stake  bool          `json:"stake"`
}

func send(args []string) (any, error) {
	s, err := arg(args, 0)
	if err != nil {
		return nil, err
	}
	var r sendReq
	if err := json.Unmarshal([]byte(s), &r); err != nil {
		return nil, err
	}
	k, err := qlm.PrivKeyFromHex(r.Priv)
	if err != nil {
		return nil, err
	}
	dest := k.PubKey()
	if r.To != "" {
		if dest, err = qlm.ParsePubKey(r.To); err != nil {
			return nil, fmt.Errorf("recipient: %w", err)
		}
	}
	amount, err := qlm.ParseQLM(r.Amount)
	if err != nil {
		return nil, fmt.Errorf("amount: %w", err)
	}
	fee, err := qlm.ParseQLM(r.Fee)
	if err != nil {
		return nil, fmt.Errorf("fee: %w", err)
	}
	tx, err := wallet.Send(k, r.UTXOs, r.Height, dest, amount, fee, r.Stake)
	if err != nil {
		return nil, err
	}
	return map[string]any{"id": tx.ID(), "tx": tx}, nil
}

func decodeTx(raw []byte) (*wire.MsgTx, error) {
	tx := new(wire.MsgTx)
	if err := tx.Deserialize(bytes.NewReader(raw)); err != nil {
		return nil, fmt.Errorf("not a Bitcoin transaction: %w", err)
	}
	return tx, nil
}

// txInputs lists what a raw Bitcoin transaction spends, so the page can
// fetch its parents.
func txInputs(args []string) (any, error) {
	s, err := arg(args, 0)
	if err != nil {
		return nil, err
	}
	raw, err := hex.DecodeString(s)
	if err != nil {
		return nil, err
	}
	tx, err := decodeTx(raw)
	if err != nil {
		return nil, err
	}
	type in struct {
		Txid string `json:"txid"`
		Vout uint32 `json:"vout"`
	}
	ins := make([]in, len(tx.TxIn))
	for i, x := range tx.TxIn {
		ins[i] = in{x.PreviousOutPoint.Hash.String(), x.PreviousOutPoint.Index}
	}
	_, named := btc.ClaimKey(tx)
	return map[string]any{"txid": tx.TxHash().String(), "inputs": ins, "names_claimant": named}, nil
}

type claimReq struct {
	Tx        btc.ProvenTx      `json:"tx"`
	Coinbase  btc.ProvenTx      `json:"coinbase"`
	Parents   []btc.ParentProof `json:"parents"`
	Input     uint32            `json:"input"`
	Address   string            `json:"address"`
	Signature string            `json:"signature"`
}

// assembleClaim builds a btc.InputClaim from proofs gathered from a public
// Bitcoin data service, and checks that each transaction and its coinbase
// fold to the same Merkle root, which catches a proof in the wrong order.
// The node checks the rest against Bitcoin's headers.
func assembleClaim(args []string) (any, error) {
	s, err := arg(args, 0)
	if err != nil {
		return nil, err
	}
	var r claimReq
	if err := json.Unmarshal([]byte(s), &r); err != nil {
		return nil, err
	}
	key, err := qlm.ParsePubKey(r.Address)
	if err != nil {
		return nil, fmt.Errorf("address: %w", err)
	}
	if r.Signature == "" {
		return nil, errors.New("the signature is missing")
	}
	if err := sameBlock(r.Tx, r.Coinbase); err != nil {
		return nil, fmt.Errorf("transaction: %w", err)
	}
	for i, p := range r.Parents {
		if err := sameBlock(p.Tx, p.Coinbase); err != nil {
			return nil, fmt.Errorf("parent %d: %w", i, err)
		}
	}
	return btc.InputClaim{Tx: r.Tx, Coinbase: r.Coinbase, Parents: r.Parents, Input: r.Input, Key: key,
		Signature: r.Signature}, nil
}

func sameBlock(tx, cb btc.ProvenTx) error {
	if tx.Height != cb.Height {
		return errors.New("its coinbase is from another block")
	}
	a, err := decodeTx(tx.Raw)
	if err != nil {
		return err
	}
	c, err := decodeTx(cb.Raw)
	if err != nil {
		return err
	}
	if cb.Index != 0 {
		return errors.New("the coinbase must be the block's first transaction")
	}
	if btc.MerkleRootFromBranch(a.TxHash(), tx.Index, tx.Branch) != btc.MerkleRootFromBranch(c.TxHash(), 0, cb.Branch) {
		return errors.New("its Merkle proof does not reach the same root as the coinbase's")
	}
	return nil
}

// Package wallet builds and signs Qualm transactions. The command-line
// wallet and the web wallet (compiled to WebAssembly) share it, so both
// encode transactions exactly as the node does.
package wallet

import (
	"fmt"
	"sort"

	"github.com/nobodyallegedly/qualm/chain"
	"github.com/nobodyallegedly/qualm/qlm"
)

// UTXO is an output the wallet may spend, as GET /v1/addresses lists it.
type UTXO struct {
	OutPoint chain.OutPoint `json:"outpoint"`
	Kind     chain.OutKind  `json:"kind"`
	Value    qlm.Amount     `json:"value"`
}

// Window is how many blocks a transaction stays valid.
const Window = 60

// Send builds and signs a transaction paying amount to dest (as stake if
// stake is set), with fee, from key's plain outputs at height. It spends the
// largest outputs first, until amount + fee + a margin for decay before
// inclusion is covered. The margin returns as fee if unused; it is a few
// millionths of the inputs.
func Send(key qlm.PrivKey, utxos []UTXO, height int64, dest qlm.PubKey, amount, fee qlm.Amount, stake bool) (chain.Tx, error) {
	if amount <= 0 {
		return chain.Tx{}, fmt.Errorf("amount must be positive")
	}
	if fee < 0 {
		return chain.Tx{}, fmt.Errorf("fee must not be negative")
	}
	us := append([]UTXO(nil), utxos...)
	sort.Slice(us, func(i, j int) bool { return us[i].Value > us[j].Value })
	tx := chain.Tx{RebateTo: key.PubKey(), Expiry: height + Window}
	owners := map[chain.OutPoint]bool{}
	var in qlm.Amount
	need := func() qlm.Amount { return amount + fee + in*Window/10_000_000 + 1 }
	for _, u := range us {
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
		return chain.Tx{}, fmt.Errorf("balance %s QLM is not enough for %s QLM plus a %s QLM fee", in, amount, fee)
	}
	kind := chain.Plain
	if stake {
		kind = chain.Stake
	}
	tx.Outputs = append(tx.Outputs, chain.Output{Value: amount, Key: dest, Kind: kind})
	if change := in - need() + 1; change > 0 {
		tx.Outputs = append(tx.Outputs, chain.Output{Value: change, Key: key.PubKey()})
	}
	tx.Sign(key, func(op chain.OutPoint) (qlm.PubKey, bool) { return key.PubKey(), owners[op] })
	return tx, nil
}

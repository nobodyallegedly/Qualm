package btc

import (
	"errors"
	"fmt"

	"github.com/btcsuite/btcd/chaincfg/chainhash"
	"github.com/btcsuite/btcd/wire"

	"github.com/nobodyallegedly/qualm/qlm"
)

// An InputClaim claims, after the fact, one input's share of a confirmed
// Bitcoin transaction's fee. The fee is divided among the inputs in
// proportion to their value. Whoever can spend the output an input spent
// proves it with a BIP-322 signature of ClaimMessage.
//
// The claim carries everything a light client needs: the transaction and
// its Merkle proof, every parent transaction with its Merkle proof (so that
// every input's value, and therefore the fee, is proven), and a coinbase
// proof for each block involved, which fixes that block's tree depth.
type InputClaim struct {
	Tx        ProvenTx      `json:"tx"`
	Coinbase  ProvenTx      `json:"coinbase"`
	Parents   []ParentProof `json:"parents"`
	Input     uint32        `json:"input"`
	Key       qlm.PubKey    `json:"key"`
	Signature string        `json:"signature"` // BIP-322, "smp…" or "ful…"
}

// ParentProof proves a transaction one of the claimed transaction's inputs spends.
type ParentProof struct {
	Tx       ProvenTx `json:"tx"`
	Coinbase ProvenTx `json:"coinbase"`
}

// InputRef names one input of a Bitcoin transaction.
type InputRef struct {
	Txid  chainhash.Hash `json:"txid"`
	Input uint32         `json:"input"`
}

// MaxClaimBytes bounds the raw transactions a claim may carry.
const MaxClaimBytes = 1 << 20

// ClaimMessage is the exact text an input's owner signs. It names the Qualm
// network by its genesis block hash, so a signature made for one Qualm chain
// is worthless on any other: a testnet, a devnet or a fork.
func ClaimMessage(genesis qlm.Hash, txid chainhash.Hash, input uint32, key qlm.PubKey) []byte {
	return fmt.Appendf(nil, "Qualm claim\nqualm genesis: %s\nbitcoin tx: %s\ninput: %d\nto: %s", genesis, txid, input, key.Address())
}

// VerifiedClaim is what a valid InputClaim proves.
type VerifiedClaim struct {
	Ref        InputRef
	Height     int64
	Fee        int64
	VSize      int64
	InputValue int64
	TotalIn    int64
}

// Verify checks a claim against Bitcoin headers and the Qualm network named
// by genesis. It does not check depth, uniqueness or the cap, which depend on
// the chain.
func (c *InputClaim) Verify(hs HeaderSource, genesis qlm.Hash) (*VerifiedClaim, error) {
	size := len(c.Tx.Raw) + len(c.Coinbase.Raw)
	for _, p := range c.Parents {
		size += len(p.Tx.Raw) + len(p.Coinbase.Raw)
	}
	if size > MaxClaimBytes {
		return nil, errors.New("claim too large")
	}
	tx, err := c.Tx.Verify(hs, c.Coinbase)
	if err != nil {
		return nil, fmt.Errorf("transaction: %w", err)
	}
	if isCoinbase(tx) {
		return nil, errors.New("a coinbase pays no fee")
	}
	if _, ok := ClaimKey(tx); ok {
		return nil, errors.New("the transaction names its claimant in an OP_RETURN, which takes precedence")
	}
	if int(c.Input) >= len(tx.TxIn) {
		return nil, errors.New("no such input")
	}
	parents := map[chainhash.Hash]*wire.MsgTx{}
	for i, p := range c.Parents {
		ptx, err := p.Tx.Verify(hs, p.Coinbase)
		if err != nil {
			return nil, fmt.Errorf("parent %d: %w", i, err)
		}
		if p.Tx.Height > c.Tx.Height {
			return nil, fmt.Errorf("parent %d is in a later block", i)
		}
		parents[ptx.TxHash()] = ptx
	}
	values := make([]int64, len(tx.TxIn))
	var claimed []byte
	used := map[chainhash.Hash]bool{}
	for i, in := range tx.TxIn {
		used[in.PreviousOutPoint.Hash] = true
		p, ok := parents[in.PreviousOutPoint.Hash]
		if !ok {
			return nil, fmt.Errorf("missing parent for input %d", i)
		}
		if int(in.PreviousOutPoint.Index) >= len(p.TxOut) {
			return nil, fmt.Errorf("input %d spends a missing output", i)
		}
		out := p.TxOut[in.PreviousOutPoint.Index]
		values[i] = out.Value
		if i == int(c.Input) {
			claimed = out.PkScript
		}
	}
	if len(c.Parents) != len(used) || len(parents) != len(used) {
		return nil, errors.New("claim must carry each parent exactly once, and nothing else")
	}
	fee, err := Fee(tx, values)
	if err != nil {
		return nil, err
	}
	var total int64
	for _, v := range values {
		total += v
	}
	txid := tx.TxHash()
	if err := VerifyBIP322(claimed, ClaimMessage(genesis, txid, c.Input, c.Key), c.Signature); err != nil {
		return nil, err
	}
	return &VerifiedClaim{
		Ref: InputRef{txid, c.Input}, Height: c.Tx.Height, Fee: fee, VSize: VSize(tx),
		InputValue: values[c.Input], TotalIn: total,
	}, nil
}

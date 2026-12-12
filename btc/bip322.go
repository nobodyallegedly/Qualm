package btc

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

	"github.com/btcsuite/btcd/btcec/v2"
	"github.com/btcsuite/btcd/chaincfg/chainhash"
	"github.com/btcsuite/btcd/txscript"
	"github.com/btcsuite/btcd/wire"
)

// BIP-322 generic signed messages: proof that the signer can spend a given
// output script, checked by running Bitcoin's own script interpreter over two
// virtual transactions. Qualm accepts the "simple" (smp) and "full" (ful)
// variants. Legacy signmessage signatures and proof-of-funds (pof) are not
// accepted; a P2PKH key signs in the full variant instead.

// BIP322MessageHash is the BIP-340 tagged hash of a message.
func BIP322MessageHash(msg []byte) chainhash.Hash {
	return *chainhash.TaggedHash([]byte("BIP0322-signed-message"), msg)
}

// bip322ToSpend builds the virtual transaction whose only output is the
// script being proven.
func bip322ToSpend(msg, challenge []byte) *wire.MsgTx {
	h := BIP322MessageHash(msg)
	tx := wire.NewMsgTx(0)
	in := wire.NewTxIn(wire.NewOutPoint(&chainhash.Hash{}, wire.MaxPrevOutIndex), nil, nil)
	in.Sequence = 0
	in.SignatureScript = append([]byte{txscript.OP_0, txscript.OP_DATA_32}, h[:]...)
	tx.AddTxIn(in)
	tx.AddTxOut(wire.NewTxOut(0, challenge))
	return tx
}

// bip322ToSign builds the unsigned spending transaction for the simple variant.
func bip322ToSign(toSpend *wire.MsgTx) *wire.MsgTx {
	id := toSpend.TxHash()
	tx := wire.NewMsgTx(0)
	in := wire.NewTxIn(wire.NewOutPoint(&id, 0), nil, nil)
	in.Sequence = 0
	tx.AddTxIn(in)
	tx.AddTxOut(wire.NewTxOut(0, []byte{txscript.OP_RETURN}))
	return tx
}

// bip322Flags are the BIP's required and upgradeable rules, as btcd's
// standard script verification flags enforce them.
const bip322Flags = txscript.StandardVerifyFlags

// VerifyBIP322 checks sig, a BIP-322 signature of msg by whoever can spend
// challenge (an output script).
func VerifyBIP322(challenge, msg []byte, sig string) error {
	toSpend := bip322ToSpend(msg, challenge)
	var toSign *wire.MsgTx
	switch {
	case strings.HasPrefix(sig, "ful"):
		raw, err := base64.StdEncoding.DecodeString(sig[3:])
		if err != nil {
			return fmt.Errorf("bip322: invalid base64: %w", err)
		}
		toSign = new(wire.MsgTx)
		if err := toSign.Deserialize(bytes.NewReader(raw)); err != nil {
			return fmt.Errorf("bip322: decode to_sign: %w", err)
		}
		if len(toSign.TxIn) != 1 {
			return errors.New("bip322: to_sign must have exactly one input (proof of funds is not accepted)")
		}
		if toSign.TxIn[0].PreviousOutPoint != *wire.NewOutPoint(ptr(toSpend.TxHash()), 0) {
			return errors.New("bip322: to_sign does not spend to_spend")
		}
		if len(toSign.TxOut) != 1 || toSign.TxOut[0].Value != 0 || !bytes.Equal(toSign.TxOut[0].PkScript, []byte{txscript.OP_RETURN}) {
			return errors.New("bip322: to_sign must have one zero-value OP_RETURN output")
		}
		if toSign.Version != 0 && toSign.Version != 2 {
			return errors.New("bip322: to_sign version must be 0 or 2")
		}
	case strings.HasPrefix(sig, "pof"):
		return errors.New("bip322: proof-of-funds signatures are not accepted")
	default:
		// The simple variant; an unprefixed signature is read as simple, as
		// the BIP allows for signatures made before it was finalised.
		s := strings.TrimPrefix(sig, "smp")
		raw, err := base64.StdEncoding.DecodeString(s)
		if err != nil {
			return fmt.Errorf("bip322: invalid base64: %w", err)
		}
		wit, err := decodeWitness(raw)
		if err != nil {
			return err
		}
		toSign = bip322ToSign(toSpend)
		toSign.TxIn[0].Witness = wit
	}
	fetch := txscript.NewCannedPrevOutputFetcher(challenge, 0)
	hashes := txscript.NewTxSigHashes(toSign, fetch)
	vm, err := txscript.NewEngine(challenge, toSign, 0, bip322Flags, nil, hashes, 0, fetch)
	if err != nil {
		return fmt.Errorf("bip322: %w", err)
	}
	if err := vm.Execute(); err != nil {
		return fmt.Errorf("bip322: invalid signature: %w", err)
	}
	return nil
}

func ptr[T any](v T) *T { return &v }

func decodeWitness(raw []byte) (wire.TxWitness, error) {
	r := bytes.NewReader(raw)
	n, err := wire.ReadVarInt(r, 0)
	if err != nil || n == 0 {
		return nil, errors.New("bip322: signature too short")
	}
	if n > 1000 {
		return nil, errors.New("bip322: witness has too many items")
	}
	wit := make(wire.TxWitness, n)
	for i := range wit {
		if wit[i], err = wire.ReadVarBytes(r, 0, 4_000_000, "witness item"); err != nil {
			return nil, fmt.Errorf("bip322: decode witness: %w", err)
		}
	}
	if r.Len() != 0 {
		return nil, errors.New("bip322: trailing bytes after witness")
	}
	return wit, nil
}

func encodeWitness(w wire.TxWitness) []byte {
	var b bytes.Buffer
	_ = wire.WriteVarInt(&b, 0, uint64(len(w)))
	for _, item := range w {
		_ = wire.WriteVarBytes(&b, 0, item)
	}
	return b.Bytes()
}

// SignBIP322 makes a simple BIP-322 signature for a P2WPKH or key-path
// P2TR (BIP-86) output script controlled by key.
func SignBIP322(key *btcec.PrivateKey, challenge, msg []byte) (string, error) {
	toSign := bip322ToSign(bip322ToSpend(msg, challenge))
	fetch := txscript.NewCannedPrevOutputFetcher(challenge, 0)
	hashes := txscript.NewTxSigHashes(toSign, fetch)
	var wit wire.TxWitness
	var err error
	switch txscript.GetScriptClass(challenge) {
	case txscript.WitnessV0PubKeyHashTy:
		wit, err = txscript.WitnessSignature(toSign, hashes, 0, 0, challenge, txscript.SigHashAll, key, true)
	case txscript.WitnessV1TaprootTy:
		wit, err = txscript.TaprootWitnessSignature(toSign, hashes, 0, 0, challenge, txscript.SigHashDefault, key)
	default:
		return "", errors.New("bip322: can only sign for P2WPKH and P2TR here")
	}
	if err != nil {
		return "", err
	}
	return "smp" + base64.StdEncoding.EncodeToString(encodeWitness(wit)), nil
}

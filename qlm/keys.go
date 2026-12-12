package qlm

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"

	"github.com/btcsuite/btcd/btcec/v2"
	"github.com/btcsuite/btcd/btcec/v2/schnorr"
	"github.com/btcsuite/btcd/btcutil/bech32"
)

// PubKey is a BIP-340 x-only public key.
type PubKey [32]byte

// Signature is a BIP-340 Schnorr signature.
type Signature [64]byte

// AddressHRP is the bech32m human-readable part of a Qualm address.
const AddressHRP = "qlm"

func (k PubKey) IsZero() bool { return k == PubKey{} }

// Address encodes the key as a bech32m string, e.g. qlm1....
func (k PubKey) Address() string {
	conv, err := bech32.ConvertBits(k[:], 8, 5, true)
	if err != nil {
		panic(err)
	}
	s, err := bech32.EncodeM(AddressHRP, conv)
	if err != nil {
		panic(err)
	}
	return s
}

func (k PubKey) String() string { return k.Address() }

func (k PubKey) Hex() string { return hex.EncodeToString(k[:]) }

// MarshalText encodes the zero key (no key) as an empty string.
func (k PubKey) MarshalText() ([]byte, error) {
	if k.IsZero() {
		return []byte{}, nil
	}
	return []byte(k.Address()), nil
}

func (k *PubKey) UnmarshalText(b []byte) error {
	if len(b) == 0 {
		*k = PubKey{}
		return nil
	}
	v, err := ParsePubKey(string(b))
	if err != nil {
		return err
	}
	*k = v
	return nil
}

// ParsePubKey accepts a qlm1... address or 64 hex characters.
func ParsePubKey(s string) (PubKey, error) {
	var k PubKey
	if len(s) == 64 {
		b, err := hex.DecodeString(s)
		if err == nil {
			copy(k[:], b)
			return k, k.validate()
		}
	}
	hrp, data, version, err := bech32.DecodeGeneric(s)
	if err != nil {
		return k, fmt.Errorf("invalid address %q: %w", s, err)
	}
	if hrp != AddressHRP || version != bech32.VersionM {
		return k, fmt.Errorf("invalid address %q: not a bech32m qlm address", s)
	}
	b, err := bech32.ConvertBits(data, 5, 8, false)
	if err != nil || len(b) != 32 {
		return k, fmt.Errorf("invalid address %q", s)
	}
	copy(k[:], b)
	return k, k.validate()
}

func (k PubKey) validate() error {
	if _, err := schnorr.ParsePubKey(k[:]); err != nil {
		return errors.New("not a valid BIP-340 public key")
	}
	return nil
}

func (s Signature) MarshalText() ([]byte, error) { return []byte(hex.EncodeToString(s[:])), nil }

func (s *Signature) UnmarshalText(b []byte) error {
	v, err := hex.DecodeString(string(b))
	if err != nil || len(v) != 64 {
		return errors.New("invalid signature")
	}
	copy(s[:], v)
	return nil
}

// PrivKey wraps a secp256k1 private key.
type PrivKey struct{ k *btcec.PrivateKey }

// NewPrivKey generates a random key.
func NewPrivKey() PrivKey {
	var b [32]byte
	for {
		if _, err := rand.Read(b[:]); err != nil {
			panic(err)
		}
		if k, err := PrivKeyFromBytes(b[:]); err == nil {
			return k
		}
	}
}

// PrivKeyFromBytes loads a 32-byte secret.
func PrivKeyFromBytes(b []byte) (PrivKey, error) {
	if len(b) != 32 {
		return PrivKey{}, errors.New("private key must be 32 bytes")
	}
	k, _ := btcec.PrivKeyFromBytes(b)
	if k.Key.IsZero() {
		return PrivKey{}, errors.New("invalid private key")
	}
	return PrivKey{k}, nil
}

// PrivKeyFromHex loads a hex-encoded secret.
func PrivKeyFromHex(s string) (PrivKey, error) {
	b, err := hex.DecodeString(s)
	if err != nil {
		return PrivKey{}, err
	}
	return PrivKeyFromBytes(b)
}

func (p PrivKey) Hex() string { return hex.EncodeToString(p.k.Serialize()) }

// PubKey returns the x-only public key.
func (p PrivKey) PubKey() PubKey {
	var k PubKey
	copy(k[:], schnorr.SerializePubKey(p.k.PubKey()))
	return k
}

// Sign produces a BIP-340 signature over a 32-byte digest.
func (p PrivKey) Sign(h Hash) Signature {
	sig, err := schnorr.Sign(p.k, h[:])
	if err != nil {
		panic(err)
	}
	var s Signature
	copy(s[:], sig.Serialize())
	return s
}

// Verify checks a BIP-340 signature.
func Verify(k PubKey, h Hash, s Signature) bool {
	pk, err := schnorr.ParsePubKey(k[:])
	if err != nil {
		return false
	}
	sig, err := schnorr.ParseSignature(s[:])
	if err != nil {
		return false
	}
	return sig.Verify(h[:], pk)
}

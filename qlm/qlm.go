// Package qlm holds Qualm's primitive types: amounts, keys, hashes and the
// canonical binary encoding every consensus hash is computed over.
package qlm

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Amount is a quantity of pangs. 1 QLM = 100,000,000 pangs.
type Amount int64

// PangsPerQLM is the number of pangs in one QLM.
const PangsPerQLM Amount = 100_000_000

// String renders an amount in QLM with eight decimals.
func (a Amount) String() string {
	neg := a < 0
	if neg {
		a = -a
	}
	s := fmt.Sprintf("%d.%08d", a/PangsPerQLM, a%PangsPerQLM)
	if neg {
		s = "-" + s
	}
	return s
}

// ParseQLM parses a decimal QLM amount ("1.5") into pangs.
func ParseQLM(s string) (Amount, error) {
	s = strings.TrimSpace(s)
	whole, frac, _ := strings.Cut(s, ".")
	if len(frac) > 8 {
		return 0, errors.New("more than 8 decimal places: the smallest unit is the pang")
	}
	frac += strings.Repeat("0", 8-len(frac))
	w, err := strconv.ParseInt(whole, 10, 64)
	if err != nil || w < 0 {
		return 0, fmt.Errorf("invalid amount %q", s)
	}
	f, err := strconv.ParseInt(frac, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("invalid amount %q", s)
	}
	if w > (1<<62)/int64(PangsPerQLM) {
		return 0, errors.New("amount too large")
	}
	return Amount(w)*PangsPerQLM + Amount(f), nil
}

// Hash is a 32-byte SHA-256 digest.
type Hash [32]byte

func (h Hash) String() string { return hex.EncodeToString(h[:]) }

func (h Hash) IsZero() bool { return h == Hash{} }

func (h Hash) MarshalText() ([]byte, error) { return []byte(h.String()), nil }

func (h *Hash) UnmarshalText(b []byte) error {
	v, err := ParseHash(string(b))
	if err != nil {
		return err
	}
	*h = v
	return nil
}

// ParseHash parses a 64-character hex hash.
func ParseHash(s string) (Hash, error) {
	var h Hash
	b, err := hex.DecodeString(s)
	if err != nil || len(b) != 32 {
		return h, fmt.Errorf("invalid hash %q", s)
	}
	copy(h[:], b)
	return h, nil
}

// TaggedHash is BIP-340's tagged hash: SHA256(SHA256(tag)||SHA256(tag)||msg).
// Every Qualm consensus hash is domain-separated with a "QLM/..." tag.
func TaggedHash(tag string, msg ...[]byte) Hash {
	t := sha256.Sum256([]byte(tag))
	h := sha256.New()
	h.Write(t[:])
	h.Write(t[:])
	for _, m := range msg {
		h.Write(m)
	}
	var out Hash
	copy(out[:], h.Sum(nil))
	return out
}

// Writer builds the canonical binary encoding used for hashing.
// Integers are fixed-width little-endian; byte strings are length-prefixed.
type Writer struct{ B []byte }

func (w *Writer) U8(v uint8)     { w.B = append(w.B, v) }
func (w *Writer) U32(v uint32)   { w.B = binary.LittleEndian.AppendUint32(w.B, v) }
func (w *Writer) U64(v uint64)   { w.B = binary.LittleEndian.AppendUint64(w.B, v) }
func (w *Writer) I64(v int64)    { w.U64(uint64(v)) }
func (w *Writer) Fixed(b []byte) { w.B = append(w.B, b...) }
func (w *Writer) Bytes(b []byte) {
	w.U32(uint32(len(b)))
	w.B = append(w.B, b...)
}

// HexBytes is a byte slice that encodes as hex in JSON.
type HexBytes []byte

func (b HexBytes) MarshalText() ([]byte, error) { return []byte(hex.EncodeToString(b)), nil }

func (b *HexBytes) UnmarshalText(t []byte) error {
	v, err := hex.DecodeString(string(t))
	if err != nil {
		return err
	}
	*b = v
	return nil
}

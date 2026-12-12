package btc

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/nobodyallegedly/qualm/qlm"
)

// History is the median fee rate and weight of every Bitcoin block before
// the chain's start, so claims on transactions confirmed before Qualm
// existed can be capped. A pruned node cannot compute it, so it is built
// once from an unpruned node (BuildHistory), and its SHA-256 is fixed in
// the genesis parameters. Anyone with an unpruned node can rebuild it and
// compare.
type History struct {
	Median []int64 // sat/kvB; -1 for a block with no transactions but the coinbase
	Weight []int64
}

var historyMagic = []byte("QLMHIST1")

// BuildHistory scans heights [0, to) from src and writes the history file.
func BuildHistory(ctx context.Context, src Source, to int64, w io.Writer, progress func(int64)) error {
	bw := bufio.NewWriter(w)
	bw.Write(historyMagic)
	_ = binary.Write(bw, binary.LittleEndian, uint64(to))
	for h := int64(0); h < to; h++ {
		b, err := src.Block(ctx, h)
		if err != nil {
			return fmt.Errorf("block %d: %w", h, err)
		}
		med, ok, err := MedianFeeRate(b)
		if err != nil {
			return fmt.Errorf("block %d: %w", h, err)
		}
		if !ok {
			med = -1
		}
		_ = binary.Write(bw, binary.LittleEndian, med)
		_ = binary.Write(bw, binary.LittleEndian, BlockWeight(b))
		if progress != nil && h%1000 == 0 {
			progress(h)
		}
	}
	return bw.Flush()
}

// LoadHistory reads a history file and checks it against the genesis hash.
func LoadHistory(path string, want qlm.Hash) (*History, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if got := sha256.Sum256(data); qlm.Hash(got) != want {
		return nil, fmt.Errorf("history file %s has SHA-256 %x, genesis requires %s", path, got, want)
	}
	if !bytes.HasPrefix(data, historyMagic) || len(data) < 16 {
		return nil, errors.New("not a Qualm history file")
	}
	n := binary.LittleEndian.Uint64(data[8:16])
	if uint64(len(data)) != 16+16*n {
		return nil, errors.New("history file has the wrong length")
	}
	h := &History{Median: make([]int64, n), Weight: make([]int64, n)}
	for i := uint64(0); i < n; i++ {
		off := 16 + 16*i
		h.Median[i] = int64(binary.LittleEndian.Uint64(data[off:]))
		h.Weight[i] = int64(binary.LittleEndian.Uint64(data[off+8:]))
	}
	return h, nil
}

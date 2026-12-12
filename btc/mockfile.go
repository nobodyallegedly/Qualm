package btc

import (
	"bytes"
	"encoding/json"
	"os"

	"github.com/btcsuite/btcd/wire"

	"github.com/nobodyallegedly/qualm/qlm"
)

type mockFile struct {
	Background int64          `json:"background"`
	Nonce      uint32         `json:"nonce"`
	Blocks     []qlm.HexBytes `json:"blocks"`
	Prev       [][][]int64    `json:"prev"`
	Mempool    []qlm.HexBytes `json:"mempool"`
	MempoolPrv [][]int64      `json:"mempool_prev"`
}

// Save writes the mock chain to a file, so a devnet survives restarts.
func (m *Mock) Save(path string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	f := mockFile{Background: m.BackgroundRate, Nonce: m.nonce}
	for _, b := range m.blocks {
		mb := wire.MsgBlock{Header: b.Header, Transactions: b.Txs}
		var buf bytes.Buffer
		if err := mb.Serialize(&buf); err != nil {
			return err
		}
		f.Blocks = append(f.Blocks, buf.Bytes())
		f.Prev = append(f.Prev, b.PrevOutValues)
	}
	for _, t := range m.mempool {
		var buf bytes.Buffer
		if err := t.tx.Serialize(&buf); err != nil {
			return err
		}
		f.Mempool = append(f.Mempool, buf.Bytes())
		f.MempoolPrv = append(f.MempoolPrv, t.prev)
	}
	data, err := json.Marshal(f)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// LoadMock reads a chain written by Save.
func LoadMock(path string) (*Mock, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var f mockFile
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, err
	}
	m := &Mock{BackgroundRate: f.Background, nonce: f.Nonce}
	spent := map[wire.OutPoint]bool{}
	for i, raw := range f.Blocks {
		var mb wire.MsgBlock
		if err := mb.Deserialize(bytes.NewReader(raw)); err != nil {
			return nil, err
		}
		m.blocks = append(m.blocks, &Block{Height: int64(i), Header: mb.Header, Txs: mb.Transactions, PrevOutValues: f.Prev[i]})
	}
	for i, raw := range f.Mempool {
		tx := new(wire.MsgTx)
		if err := tx.Deserialize(bytes.NewReader(raw)); err != nil {
			return nil, err
		}
		m.mempool = append(m.mempool, mockTx{tx, f.MempoolPrv[i]})
	}
	// Rebuild the spendable coins.
	for _, b := range m.blocks {
		for _, tx := range b.Txs[1:] {
			for _, in := range tx.TxIn {
				spent[in.PreviousOutPoint] = true
			}
		}
	}
	for _, t := range m.mempool {
		for _, in := range t.tx.TxIn {
			spent[in.PreviousOutPoint] = true
		}
	}
	for _, b := range m.blocks {
		for _, tx := range b.Txs {
			h := tx.TxHash()
			for i, o := range tx.TxOut {
				op := *wire.NewOutPoint(&h, uint32(i))
				if o.Value > 0 && len(o.PkScript) > 0 && o.PkScript[0] != 0x6a && !spent[op] {
					m.coins = append(m.coins, mockCoin{op, o.Value})
				}
			}
		}
	}
	return m, nil
}

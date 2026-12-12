package btc

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
)

// ServeHTTP answers the subset of bitcoind's JSON-RPC that RPCSource uses
// (getblockcount, getblockhash, getblock at verbosity 0 and 3, and
// getblockheader), so that several devnet nodes can follow one mock chain.
func (m *Mock) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID     any               `json:"id"`
		Method string            `json:"method"`
		Params []json.RawMessage `json:"params"`
	}
	reply := func(result any, err error) {
		w.Header().Set("Content-Type", "application/json")
		env := map[string]any{"id": req.ID, "result": result, "error": nil}
		if err != nil {
			env["result"] = nil
			env["error"] = map[string]any{"code": -1, "message": err.Error()}
		}
		_ = json.NewEncoder(w).Encode(env)
	}
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
		reply(nil, err)
		return
	}
	reply(m.rpc(r.Context(), req.Method, req.Params))
}

func (m *Mock) rpc(ctx context.Context, method string, params []json.RawMessage) (any, error) {
	param := func(i int, v any) error {
		if i >= len(params) {
			return fmt.Errorf("%s: missing parameter %d", method, i)
		}
		return json.Unmarshal(params[i], v)
	}
	byHash := func() (*Block, error) {
		var s string
		if err := param(0, &s); err != nil {
			return nil, err
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		for _, b := range m.blocks {
			if b.Hash().String() == s {
				return b, nil
			}
		}
		return nil, fmt.Errorf("block %s not found", s)
	}
	switch method {
	case "getblockcount":
		return m.TipHeight(ctx)
	case "getblockhash":
		var h int64
		if err := param(0, &h); err != nil {
			return nil, err
		}
		b, err := m.Block(ctx, h)
		if err != nil {
			return nil, err
		}
		return b.Hash().String(), nil
	case "getblockheader":
		b, err := byHash()
		if err != nil {
			return nil, err
		}
		var buf bytes.Buffer
		_ = b.Header.Serialize(&buf)
		return hex.EncodeToString(buf.Bytes()), nil
	case "getblock":
		b, err := byHash()
		if err != nil {
			return nil, err
		}
		var verbosity int
		if len(params) > 1 {
			if err := param(1, &verbosity); err != nil {
				return nil, err
			}
		}
		switch verbosity {
		case 0:
			var buf bytes.Buffer
			_ = b.Header.Serialize(&buf)
			buf.Write(wireVarInt(uint64(len(b.Txs))))
			for _, tx := range b.Txs {
				_ = tx.Serialize(&buf)
			}
			return hex.EncodeToString(buf.Bytes()), nil
		case 3:
			type prevout struct {
				Value json.Number `json:"value"`
			}
			type vin struct {
				Coinbase string   `json:"coinbase,omitempty"`
				Prevout  *prevout `json:"prevout,omitempty"`
			}
			type vtx struct {
				Txid string `json:"txid"`
				Vin  []vin  `json:"vin"`
			}
			out := struct {
				Tx []vtx `json:"tx"`
			}{}
			for i, tx := range b.Txs {
				t := vtx{Txid: tx.TxHash().String()}
				for j, in := range tx.TxIn {
					if i == 0 {
						t.Vin = append(t.Vin, vin{Coinbase: hex.EncodeToString(in.SignatureScript)})
						continue
					}
					v := b.PrevOutValues[i][j]
					t.Vin = append(t.Vin, vin{Prevout: &prevout{json.Number(fmt.Sprintf("%d.%08d", v/1e8, v%1e8))}})
				}
				out.Tx = append(out.Tx, t)
			}
			return out, nil
		}
		return nil, fmt.Errorf("getblock: verbosity %d not supported by the mock", verbosity)
	}
	return nil, fmt.Errorf("method %s not supported by the mock", method)
}

func wireVarInt(n uint64) []byte {
	switch {
	case n < 0xfd:
		return []byte{byte(n)}
	case n <= 0xffff:
		return []byte{0xfd, byte(n), byte(n >> 8)}
	case n <= 0xffffffff:
		return []byte{0xfe, byte(n), byte(n >> 8), byte(n >> 16), byte(n >> 24)}
	}
	b := []byte{0xff}
	for i := 0; i < 8; i++ {
		b = append(b, byte(n>>(8*i)))
	}
	return b
}

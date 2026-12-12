package btc

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/btcsuite/btcd/wire"
)

// RPCSource reads blocks from a bitcoind (v25 or later) over JSON-RPC. The
// node may be pruned: Qualm reads each block once, while bitcoind still has
// it and its undo data, and keeps what it needs in its own index. Set the
// prune target high enough that blocks survive until they are 100 deep and
// for the initial 2,016-block reference window (prune=8000 is ample).
type RPCSource struct {
	URL, User, Pass string
	Client          *http.Client
	id              atomic.Int64
}

func (r *RPCSource) call(ctx context.Context, method string, out any, params ...any) error {
	body, _ := json.Marshal(map[string]any{"jsonrpc": "1.0", "id": r.id.Add(1), "method": method, "params": params})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.URL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.SetBasicAuth(r.User, r.Pass)
	req.Header.Set("Content-Type", "application/json")
	c := r.Client
	if c == nil {
		c = http.DefaultClient
	}
	resp, err := c.Do(req)
	if err != nil {
		return fmt.Errorf("bitcoind %s: %w", method, err)
	}
	defer resp.Body.Close()
	var env struct {
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	dec := json.NewDecoder(resp.Body)
	dec.UseNumber()
	if err := dec.Decode(&env); err != nil {
		return fmt.Errorf("bitcoind %s: HTTP %d: %w", method, resp.StatusCode, err)
	}
	if env.Error != nil {
		return fmt.Errorf("bitcoind %s: %s (%d)", method, env.Error.Message, env.Error.Code)
	}
	d := json.NewDecoder(bytes.NewReader(env.Result))
	d.UseNumber()
	return d.Decode(out)
}

func (r *RPCSource) TipHeight(ctx context.Context) (int64, error) {
	var h int64
	err := r.call(ctx, "getblockcount", &h)
	return h, err
}

func (r *RPCSource) Block(ctx context.Context, height int64) (*Block, error) {
	var hash string
	if err := r.call(ctx, "getblockhash", &hash, height); err != nil {
		return nil, err
	}
	var rawHex string
	if err := r.call(ctx, "getblock", &rawHex, hash, 0); err != nil {
		return nil, err
	}
	raw, err := hex.DecodeString(rawHex)
	if err != nil {
		return nil, err
	}
	var mb wire.MsgBlock
	if err := mb.Deserialize(bytes.NewReader(raw)); err != nil {
		return nil, err
	}
	// Verbosity 3 adds each input's prevout, read from undo data.
	var v3 struct {
		Tx []struct {
			Txid string `json:"txid"`
			Vin  []struct {
				Coinbase string `json:"coinbase"`
				Prevout  *struct {
					Value json.Number `json:"value"`
				} `json:"prevout"`
			} `json:"vin"`
		} `json:"tx"`
	}
	if err := r.call(ctx, "getblock", &v3, hash, 3); err != nil {
		return nil, err
	}
	if len(v3.Tx) != len(mb.Transactions) {
		return nil, fmt.Errorf("block %d: verbose and raw transaction counts differ", height)
	}
	b := &Block{Height: height, Header: mb.Header, Txs: mb.Transactions, PrevOutValues: make([][]int64, len(mb.Transactions))}
	for i, t := range v3.Tx {
		if t.Txid != mb.Transactions[i].TxHash().String() {
			return nil, fmt.Errorf("block %d: transaction %d differs between verbose and raw", height, i)
		}
		if i == 0 {
			continue
		}
		vals := make([]int64, len(t.Vin))
		for j, in := range t.Vin {
			if in.Prevout == nil {
				return nil, fmt.Errorf("block %d tx %d: no prevout (is the block's undo data pruned?)", height, i)
			}
			sats, err := ParseBTC(in.Prevout.Value.String())
			if err != nil {
				return nil, err
			}
			vals[j] = sats
		}
		b.PrevOutValues[i] = vals
	}
	return b, nil
}

// Header implements Source. Pruned nodes keep every header.
func (r *RPCSource) Header(ctx context.Context, height int64) (wire.BlockHeader, error) {
	var hdr wire.BlockHeader
	var hash, raw string
	if err := r.call(ctx, "getblockhash", &hash, height); err != nil {
		return hdr, err
	}
	if err := r.call(ctx, "getblockheader", &raw, hash, false); err != nil {
		return hdr, err
	}
	b, err := hex.DecodeString(raw)
	if err != nil {
		return hdr, err
	}
	err = hdr.Deserialize(bytes.NewReader(b))
	return hdr, err
}

// ParseBTC parses a decimal BTC amount exactly into sats.
func ParseBTC(s string) (int64, error) {
	whole, frac, _ := strings.Cut(s, ".")
	if whole == "" || len(frac) > 8 || strings.HasPrefix(whole, "-") || strings.HasPrefix(whole, "+") {
		return 0, fmt.Errorf("bad BTC amount %q", s)
	}
	frac += strings.Repeat("0", 8-len(frac))
	// Base 10 explicitly: fractions such as "00000770" must not read as octal.
	w, err1 := strconv.ParseInt(whole, 10, 64)
	f, err2 := strconv.ParseInt(frac, 10, 64)
	if err1 != nil || err2 != nil || f < 0 || w > 21_000_000 {
		return 0, fmt.Errorf("bad BTC amount %q", s)
	}
	return w*100_000_000 + f, nil
}

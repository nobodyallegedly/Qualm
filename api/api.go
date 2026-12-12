// Package api serves a Qualm node over HTTP and JSON, for wallets, the claim
// tool and the explorer. Every amount is an integer number of pangs
// (1 QLM = 100,000,000 pangs). Every response may be fetched cross-origin.
package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/btcsuite/btcd/chaincfg/chainhash"
	"github.com/btcsuite/btcd/wire"

	"github.com/nobodyallegedly/qualm/btc"
	"github.com/nobodyallegedly/qualm/chain"
	"github.com/nobodyallegedly/qualm/decay"
	"github.com/nobodyallegedly/qualm/node"
	"github.com/nobodyallegedly/qualm/qlm"
)

// BlocksPerYear is 365 days of 60-second blocks.
const BlocksPerYear = 525_600

// Server is the HTTP API.
type Server struct {
	n   *node.Node
	dev *btc.Mock // non-nil on a devnet: enables /dev endpoints
	mux *http.ServeMux
}

// New creates the API. dev may be nil.
func New(n *node.Node, dev *btc.Mock) *Server {
	s := &Server{n: n, dev: dev, mux: http.NewServeMux()}
	s.mux.HandleFunc("GET /v1/status", s.status)
	s.mux.HandleFunc("GET /v1/params", s.params)
	s.mux.HandleFunc("GET /v1/supply", s.supply)
	s.mux.HandleFunc("GET /v1/decay", s.decay)
	s.mux.HandleFunc("GET /v1/blocks", s.blocks)
	s.mux.HandleFunc("GET /v1/blocks/{id}", s.block)
	s.mux.HandleFunc("GET /v1/txs/{id}", s.tx)
	s.mux.HandleFunc("POST /v1/txs", s.submit)
	s.mux.HandleFunc("GET /v1/addresses/{addr}", s.address)
	s.mux.HandleFunc("GET /v1/validators", s.validators)
	s.mux.HandleFunc("GET /v1/claims/{txid}", s.claim)
	s.mux.HandleFunc("POST /v1/claims", s.submitClaim)
	s.mux.HandleFunc("GET /v1/claim-message", s.claimMessage)
	s.mux.HandleFunc("GET /v1/bitcoin", s.bitcoin)
	s.mux.HandleFunc("GET /v1/events", s.events)
	s.mux.Handle("/p2p/", n.P2P())
	if dev != nil {
		s.mux.HandleFunc("POST /dev/bitcoin/pay", s.devPay)
		s.mux.HandleFunc("POST /dev/bitcoin/mine", s.devMine)
		s.mux.HandleFunc("POST /dev/bitcoin/fund", s.devFund)
		s.mux.HandleFunc("POST /dev/bitcoin/spend", s.devSpend)
		s.mux.HandleFunc("POST /dev/bitcoin/prove", s.devProve)
		// A bitcoind-compatible JSON-RPC view of the mock chain, so other
		// devnet nodes can follow it with -bitcoind.
		s.mux.Handle("POST /dev/bitcoind", dev)
	}
	return s
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	s.mux.ServeHTTP(w, r)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}

func writeErr(w http.ResponseWriter, code int, err error) {
	writeJSON(w, code, map[string]string{"error": err.Error()})
}

func (s *Server) status(w http.ResponseWriter, _ *http.Request) {
	st := s.n.State()
	writeJSON(w, 200, map[string]any{
		"chain_id":        st.Params.ChainID,
		"height":          st.Height,
		"tip":             st.Tip,
		"time":            st.Time,
		"next_proposer":   st.Proposer(),
		"btc_height":      st.BTCHeight,
		"btc_final":       s.n.Index().Final(),
		"supply":          st.Supply,
		"mempool":         s.n.MempoolSize(),
		"utxos":           len(st.UTXOs),
		"min_relay_fee":   node.MinRelayFee,
		"peers":           s.n.Peers(),
		"blocks_per_week": decay.BlocksPerWeek,
		"decay_ppm":       st.DecayPPM,
		"decay_percent":   decay.Percent(st.DecayPPM) + " a week",
	})
}

func (s *Server) params(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, 200, s.n.State().Params)
}

func (s *Server) supply(w http.ResponseWriter, _ *http.Request) {
	st := s.n.State()
	var staked qlm.Amount
	for _, v := range st.Validators() {
		staked += v.Stake
	}
	t := st.Totals
	writeJSON(w, 200, map[string]any{
		"height": st.Height,
		// QLM in existence: minted, less what Qualm's users have paid to use it.
		"in_existence": st.Supply,
		// QLM minted: the Bitcoin fees someone has come forward to claim,
		// as they arrived, decayed from the Bitcoin block that paid them.
		"minted": t.Minted,
		// The same fees at face value (capped), and the part that decayed
		// before anyone claimed it and so was never created.
		"minted_nominal": t.MintedNominal,
		"never_created":  t.MintedNominal - t.Minted,
		"founder":        t.Founder,
		"fees_destroyed": t.Fees,
		"decayed":        t.Decayed,
		"rebates":        t.Rebates,
		"remainder":      t.Remainder,
		"staked":         staked,
		// The share of minted QLM claimed from Bitcoin blocks less than half
		// full, where the cap is weakest.
		"minted_half_empty":       t.MintedHalfEmpty,
		"minted_half_empty_share": share(t.MintedHalfEmpty, t.Minted),
		"decay_ppm":               st.DecayPPM,
		"sources": map[string]any{
			"bitcoin": map[string]any{"fees_claimed_sats": t.BTCFees, "minted_nominal": t.MintedNominal, "minted": t.Minted},
			// Accepted at one pang per grain once Scruple specifies its fees.
			"scruple": map[string]any{"fees_claimed_grains": 0, "minted": 0},
		},
	})
}

func share(a, b qlm.Amount) float64 {
	if b == 0 {
		return 0
	}
	return float64(a) / float64(b)
}

// decay reports the adaptive decay rate and how it was set.
func (s *Server) decay(w http.ResponseWriter, _ *http.Request) {
	st := s.n.State()
	r := st.Params.Decay
	next := (st.Height/decay.BlocksPerWeek + 1) * decay.BlocksPerWeek
	yearFactor := float64(st.ValueInAYear(&chain.UTXO{Output: chain.Output{Value: qlm.PangsPerQLM}, D: st.D})) / float64(qlm.PangsPerQLM)
	writeJSON(w, 200, map[string]any{
		"height":          st.Height,
		"rate_ppm":        st.DecayPPM,
		"rate":            decay.Percent(st.DecayPPM) + " a week",
		"annual_loss":     1 - yearFactor,
		"lambda_q64":      strconv.FormatUint(st.Lambda, 10),
		"index_q64":       st.D,
		"index_nats":      st.D.Float(),
		"last_use_ppm":    st.LastUse,
		"target_rate_ppm": r.Target(st.LastUse),
		"next_update":     next,
		"rule":            r,
		"window_blocks":   decay.Window,
		"blocks_per_week": decay.BlocksPerWeek,
		"blocks_per_year": decay.BlocksPerYear,
	})
}

func (s *Server) blocks(w http.ResponseWriter, r *http.Request) {
	st := s.n.State()
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	before := st.Height + 1
	if b := r.URL.Query().Get("before"); b != "" {
		v, err := strconv.ParseInt(b, 10, 64)
		if err != nil {
			writeErr(w, 400, errors.New("before must be a height"))
			return
		}
		before = min(v, before)
	}
	var out []any
	for h := before - 1; h >= 0 && len(out) < limit; h-- {
		b, err := s.n.Block(h)
		if err != nil {
			break
		}
		out = append(out, map[string]any{"hash": b.Header.Hash(), "header": b.Header, "txs": len(b.Txs), "mints": len(b.Mints)})
	}
	writeJSON(w, 200, out)
}

func (s *Server) block(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	h, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		hash, err := qlm.ParseHash(id)
		if err != nil {
			writeErr(w, 400, errors.New("block id must be a height or a hash"))
			return
		}
		var ok bool
		if h, ok = s.n.HeightOf(hash); !ok {
			writeErr(w, 404, errors.New("no such block"))
			return
		}
	}
	b, err := s.n.Block(h)
	if err != nil {
		writeErr(w, 404, errors.New("no such block"))
		return
	}
	txids := make([]qlm.Hash, len(b.Txs))
	for i := range b.Txs {
		txids[i] = b.Txs[i].ID()
	}
	writeJSON(w, 200, map[string]any{"hash": b.Header.Hash(), "block": b, "txids": txids, "settlement_id": chain.SettlementID(h)})
}

func (s *Server) tx(w http.ResponseWriter, r *http.Request) {
	id, err := qlm.ParseHash(r.PathValue("id"))
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	if loc, ok := s.n.TxLocation(id); ok {
		b, err := s.n.Block(loc.Height)
		if err != nil {
			writeErr(w, 500, err)
			return
		}
		writeJSON(w, 200, map[string]any{"status": "included", "height": loc.Height, "tx": b.Txs[loc.Index],
			"fee": b.TxFees[loc.Index], "rebate": b.TxRebates[loc.Index]})
		return
	}
	if tx, fee, ok := s.n.Pending(id); ok {
		writeJSON(w, 200, map[string]any{"status": "pending", "tx": tx, "fee_if_next": fee})
		return
	}
	writeErr(w, 404, errors.New("unknown transaction"))
}

func (s *Server) submit(w http.ResponseWriter, r *http.Request) {
	var tx chain.Tx
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&tx); err != nil {
		writeErr(w, 400, fmt.Errorf("decode transaction: %w", err))
		return
	}
	id, fee, err := s.n.Submit(tx)
	if err != nil {
		writeErr(w, 422, err)
		return
	}
	writeJSON(w, 202, map[string]any{"id": id, "fee_if_next": fee})
}

type utxoView struct {
	OutPoint chain.OutPoint `json:"outpoint"`
	Kind     chain.OutKind  `json:"kind"`
	Nominal  qlm.Amount     `json:"nominal"`
	Created  int64          `json:"created"`
	Value    qlm.Amount     `json:"value"`
}

func (s *Server) address(w http.ResponseWriter, r *http.Request) {
	k, err := qlm.ParsePubKey(r.PathValue("addr"))
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	st := s.n.State()
	var bal, year, staked qlm.Amount
	utxos := []utxoView{}
	for op, u := range st.UTXOs {
		if u.Key != k {
			continue
		}
		v := st.Value(u)
		bal += v
		year += st.ValueInAYear(u)
		if u.Kind == chain.Stake {
			staked += v
		}
		utxos = append(utxos, utxoView{op, u.Kind, u.Value, u.Height, v})
	}
	writeJSON(w, 200, map[string]any{
		"address": k.Address(), "pubkey": k.Hex(), "height": st.Height,
		"balance": bal, "balance_in_a_year": year, "staked": staked, "utxos": utxos,
	})
}

func (s *Server) validators(w http.ResponseWriter, _ *http.Request) {
	st := s.n.State()
	vs := st.Validators()
	var total qlm.Amount
	for _, v := range vs {
		total += v.Stake
	}
	type view struct {
		chain.Validator
		Share float64 `json:"share"`
	}
	out := []view{}
	for _, v := range vs {
		out = append(out, view{v, float64(v.Stake) / float64(total)})
	}
	writeJSON(w, 200, map[string]any{"height": st.Height, "total_stake": total, "validators": out,
		"bootstrap": st.Params.Bootstrap, "next_proposer": st.Proposer()})
}

func (s *Server) claim(w http.ResponseWriter, r *http.Request) {
	txid, err := chainhash.NewHashFromStr(r.PathValue("txid"))
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	st := s.n.State()
	if rec, ok := s.n.Claim(*txid); ok {
		b, err := s.n.Block(rec.Height)
		if err != nil {
			writeErr(w, 500, err)
			return
		}
		for _, m := range b.Mints {
			if m.Claim.Txid == *txid {
				writeJSON(w, 200, map[string]any{"status": "minted", "height": rec.Height, "mint_id": rec.Mint, "mint": m})
				return
			}
		}
	}
	inputs := s.n.InputClaims(*txid)
	if len(inputs) > 0 {
		writeJSON(w, 200, map[string]any{"status": "inputs", "inputs": inputs})
		return
	}
	if f, ok := s.n.Index().FindClaim(*txid); ok {
		writeJSON(w, 200, map[string]any{"status": "queued", "claim": f,
			"note": "found in a final Bitcoin block; it will be minted when Qualm passes that height"})
		return
	}
	tip := s.n.Index().Final()
	writeJSON(w, 404, map[string]any{"status": "unknown", "btc_final": tip, "btc_processed": st.BTCHeight,
		"note": fmt.Sprintf("no in-transaction claim with this txid in Bitcoin blocks up to %d; claims mint after %d confirmations", tip, st.Params.ClaimDepth)})
}

// submitClaim queues an after-the-fact claim on one input.
func (s *Server) submitClaim(w http.ResponseWriter, r *http.Request) {
	var c btc.InputClaim
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4*btc.MaxClaimBytes)).Decode(&c); err != nil {
		writeErr(w, 400, fmt.Errorf("decode claim: %w", err))
		return
	}
	m, err := s.n.SubmitClaim(c)
	if err != nil {
		writeErr(w, 422, err)
		return
	}
	writeJSON(w, 202, map[string]any{"status": "pending", "mint": m})
}

// claimMessage returns the exact text an input's owner signs with BIP-322.
func (s *Server) claimMessage(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	txid, err := chainhash.NewHashFromStr(q.Get("txid"))
	if err != nil {
		writeErr(w, 400, errors.New("txid is required"))
		return
	}
	in, err := strconv.ParseUint(q.Get("input"), 10, 32)
	if err != nil {
		writeErr(w, 400, errors.New("input must be an input index"))
		return
	}
	k, err := qlm.ParsePubKey(q.Get("to"))
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	writeJSON(w, 200, map[string]any{"message": string(btc.ClaimMessage(*txid, uint32(in), k))})
}

func (s *Server) bitcoin(w http.ResponseWriter, _ *http.Request) {
	st := s.n.State()
	final := s.n.Index().Final()
	writeJSON(w, 200, map[string]any{
		"final":                   final,
		"processed":               st.BTCHeight,
		"claim_depth":             st.Params.ClaimDepth,
		"reference_rate_sat_kvb":  s.n.Index().ReferenceRate(final + 1),
		"reference_window_blocks": btc.ReferenceWindow,
	})
}

// events streams each new block header as a server-sent event.
func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	fl, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, 500, errors.New("streaming unsupported"))
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	c := s.n.Subscribe()
	ping := time.NewTicker(30 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-ping.C:
			fmt.Fprint(w, ": ping\n\n")
		case b := <-c:
			data, _ := json.Marshal(map[string]any{"hash": b.Header.Hash(), "header": b.Header})
			fmt.Fprintf(w, "event: block\ndata: %s\n\n", data)
		}
		fl.Flush()
	}
}

func (s *Server) devPay(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Key  string `json:"key"`
		Fee  int64  `json:"fee_sats"`
		Mine int    `json:"mine"`
		// Pad adds this many extra outputs (about 31 vB each), so the
		// transaction is larger and its cap higher.
		Pad int `json:"pad_outputs"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, 400, err)
		return
	}
	k, err := qlm.ParsePubKey(req.Key)
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	if req.Pad < 0 || req.Pad > 3000 {
		writeErr(w, 400, errors.New("pad_outputs must be 0 to 3,000"))
		return
	}
	txid, err := s.dev.PayPadded(req.Fee, &k, req.Pad)
	if err != nil {
		writeErr(w, 422, err)
		return
	}
	if req.Mine > 0 {
		s.dev.Mine(req.Mine)
	}
	writeJSON(w, 200, map[string]any{"txid": txid})
}

func (s *Server) devMine(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Blocks int `json:"blocks"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Blocks <= 0 || req.Blocks > 10_000 {
		writeErr(w, 400, errors.New("blocks must be 1 to 10,000"))
		return
	}
	s.dev.Mine(req.Blocks)
	writeJSON(w, 200, map[string]any{"mined": req.Blocks})
}

// devFund pays a mock Bitcoin output to a script, so a devnet can fund keys
// that later sign BIP-322 claims.
func (s *Server) devFund(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Script qlm.HexBytes `json:"script"`
		Value  int64        `json:"value_sats"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Script) == 0 || req.Value <= 0 {
		writeErr(w, 400, errors.New("script and value_sats are required"))
		return
	}
	op, err := s.dev.Fund(req.Script, req.Value)
	if err != nil {
		writeErr(w, 422, err)
		return
	}
	s.dev.Mine(1)
	writeJSON(w, 200, map[string]any{"txid": op.Hash.String(), "vout": op.Index})
}

// devSpend spends mock outputs in one transaction paying fee_sats, and buries it.
func (s *Server) devSpend(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Inputs []struct {
			Txid string `json:"txid"`
			Vout uint32 `json:"vout"`
		} `json:"inputs"`
		Fee  int64 `json:"fee_sats"`
		Mine int   `json:"mine"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Inputs) == 0 {
		writeErr(w, 400, errors.New("inputs are required"))
		return
	}
	var ops []wire.OutPoint
	for _, in := range req.Inputs {
		h, err := chainhash.NewHashFromStr(in.Txid)
		if err != nil {
			writeErr(w, 400, err)
			return
		}
		ops = append(ops, *wire.NewOutPoint(h, in.Vout))
	}
	id, err := s.dev.SpendFrom(ops, req.Fee)
	if err != nil {
		writeErr(w, 422, err)
		return
	}
	if req.Mine > 0 {
		s.dev.Mine(min(req.Mine, 10_000))
	}
	writeJSON(w, 200, map[string]any{"txid": id.String()})
}

// devProve assembles an unsigned after-the-fact claim from the mock chain,
// with the output script the signer must prove, as a claim tool would from
// a Bitcoin data service.
func (s *Server) devProve(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Txid  string `json:"txid"`
		Input uint32 `json:"input"`
		To    string `json:"to"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, 400, err)
		return
	}
	h, err := chainhash.NewHashFromStr(req.Txid)
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	k, err := qlm.ParsePubKey(req.To)
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	c, challenge, err := s.dev.ProveInput(*h, req.Input, k)
	if err != nil {
		writeErr(w, 422, err)
		return
	}
	writeJSON(w, 200, map[string]any{"claim": c, "script": qlm.HexBytes(challenge), "message": string(btc.ClaimMessage(*h, req.Input, k))})
}

// Package p2p gossips messages between Qualm nodes over plain HTTP: each
// node POSTs every new message to its configured peers, and relays what it
// accepts. Duplicates are dropped by content hash, so a message crosses each
// link at most once in each direction.
package p2p

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/nobodyallegedly/qualm/btc"
	"github.com/nobodyallegedly/qualm/chain"
	"github.com/nobodyallegedly/qualm/consensus"
)

// MaxMessageBytes bounds one gossiped message. A block proposal is the
// largest.
const MaxMessageBytes = 8 << 20

// Envelope is one gossiped message. Exactly one field is set.
type Envelope struct {
	Consensus *consensus.Message `json:"consensus,omitempty"`
	Tx        *chain.Tx          `json:"tx,omitempty"`
	Claim     *btc.InputClaim    `json:"claim,omitempty"`
	Join      *chain.Join        `json:"join,omitempty"`
}

// Handler receives envelopes from peers. It returns true if the envelope was
// new and valid, so that the transport relays it.
type Handler func(Envelope) (relay bool)

// Net is the transport.
type Net struct {
	peers  []string
	client *http.Client
	log    *slog.Logger
	handle Handler

	mu   sync.Mutex
	seen map[[32]byte]*seenEntry
	out  chan []byte
}

// New creates a transport. peers are base URLs such as http://10.0.0.2:7368.
func New(peers []string, handle Handler, log *slog.Logger) *Net {
	if log == nil {
		log = slog.Default()
	}
	var ps []string
	for _, p := range peers {
		if p = strings.TrimRight(strings.TrimSpace(p), "/"); p != "" {
			ps = append(ps, p)
		}
	}
	n := &Net{peers: ps, client: &http.Client{Timeout: 10 * time.Second}, log: log, handle: handle,
		seen: map[[32]byte]*seenEntry{}, out: make(chan []byte, 4096)}
	return n
}

// Peers lists the configured peers.
func (n *Net) Peers() []string { return append([]string(nil), n.peers...) }

// Run sends queued messages until ctx ends.
func (n *Net) Run(ctx context.Context) {
	queues := make([]chan []byte, len(n.peers))
	for i, p := range n.peers {
		q := make(chan []byte, 4096)
		queues[i] = q
		go n.sender(ctx, p, q)
	}
	prune := time.NewTicker(time.Minute)
	defer prune.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-prune.C:
			n.mu.Lock()
			for k, e := range n.seen {
				if time.Since(e.at) > 10*time.Minute {
					delete(n.seen, k)
				}
			}
			n.mu.Unlock()
		case b := <-n.out:
			for _, q := range queues {
				select {
				case q <- b:
				default: // a slow peer loses messages rather than stalling the rest
				}
			}
		}
	}
}

// sender delivers to one peer in order, so that a proposal reaches it before
// the votes for it.
func (n *Net) sender(ctx context.Context, peer string, q chan []byte) {
	for {
		select {
		case <-ctx.Done():
			return
		case b := <-q:
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, peer+"/p2p/msg", bytes.NewReader(b))
			if err != nil {
				continue
			}
			req.Header.Set("Content-Type", "application/json")
			resp, err := n.client.Do(req)
			if err != nil {
				n.log.Debug("peer unreachable", "peer", peer, "err", err)
				continue
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
		}
	}
}

type seenEntry struct {
	at   time.Time
	sent bool
}

// received records data from a peer and reports whether it is new.
func (n *Net) received(data []byte) bool {
	h := sha256.Sum256(data)
	n.mu.Lock()
	defer n.mu.Unlock()
	if _, ok := n.seen[h]; ok {
		return false
	}
	n.seen[h] = &seenEntry{at: time.Now()}
	return true
}

// send queues data for every peer unless it was sent before.
func (n *Net) send(data []byte) {
	h := sha256.Sum256(data)
	n.mu.Lock()
	e, ok := n.seen[h]
	if ok && e.sent {
		n.mu.Unlock()
		return
	}
	if !ok {
		e = &seenEntry{at: time.Now()}
		n.seen[h] = e
	}
	e.sent = true
	n.mu.Unlock()
	select {
	case n.out <- data:
	default:
		n.log.Warn("gossip queue full; message dropped")
	}
}

// Broadcast sends an envelope to every peer, unless it was sent before. A
// message received from a peer is relayed by broadcasting it once accepted.
func (n *Net) Broadcast(e Envelope) {
	data, err := json.Marshal(e)
	if err != nil || len(data) > MaxMessageBytes {
		return
	}
	n.send(data)
}

// ServeHTTP accepts POST /p2p/msg.
func (n *Net) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, MaxMessageBytes))
	if err != nil {
		http.Error(w, err.Error(), http.StatusRequestEntityTooLarge)
		return
	}
	if !n.received(data) {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	var e Envelope
	if err := json.Unmarshal(data, &e); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.WriteHeader(http.StatusAccepted)
	if n.handle(e) {
		n.send(data)
	}
}

// Command qualmd runs a Qualm validator node.
//
// A devnet, with a mock Bitcoin chain and one validator:
//
//	qualmd -dev -datadir ./devnet -interval 5s
//
// A second devnet node following the first one's mock Bitcoin:
//
//	qualmd -datadir ./devnet2 -listen 127.0.0.1:7369 -genesis ./devnet/genesis.json \
//	    -key ./v2.key -bitcoind http://127.0.0.1:7368/dev/bitcoind -peers http://127.0.0.1:7368 -interval 5s
//
// (start the first one with -peers http://127.0.0.1:7369 too).
//
// Against a real (pruned) bitcoind:
//
//	qualmd -datadir ./qualm -genesis genesis.json -key validator.key \
//	    -bitcoind http://127.0.0.1:8332 -bitcoind-user u -bitcoind-pass p
package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/nobodyallegedly/qualm/api"
	"github.com/nobodyallegedly/qualm/btc"
	"github.com/nobodyallegedly/qualm/chain"
	"github.com/nobodyallegedly/qualm/node"
	"github.com/nobodyallegedly/qualm/qlm"
	"github.com/nobodyallegedly/qualm/store"
)

func main() {
	var (
		datadir   = flag.String("datadir", "qualm-data", "data directory")
		listen    = flag.String("listen", "127.0.0.1:7368", "HTTP API address")
		dev       = flag.Bool("dev", false, "run a single-validator devnet against a mock Bitcoin chain")
		interval  = flag.Duration("interval", 0, "block interval (default: the genesis value, 60s)")
		genesis   = flag.String("genesis", "", "genesis parameters file (JSON)")
		keyFile   = flag.String("key", "", "validator key file (hex); omit to follow without producing")
		btcURL    = flag.String("bitcoind", "http://127.0.0.1:8332", "bitcoind JSON-RPC URL")
		btcUser   = flag.String("bitcoind-user", "", "bitcoind RPC user")
		btcPass   = flag.String("bitcoind-pass", "", "bitcoind RPC password (or env QUALM_BITCOIND_PASS)")
		founderK  = flag.String("dev-founder-key", "", "devnet only: founder key")
		founderPP = flag.Uint("dev-founder-ppm", 0, "devnet only: founder share φ in millionths")
		history   = flag.String("history", "", "bitcoin history file named by the genesis (default: <datadir>/btc-history.bin)")
		buildHist = flag.String("build-history", "", "write a bitcoin history file for heights [0, -build-history-to) from an unpruned bitcoind, print its SHA-256, and exit")
		histTo    = flag.Int64("build-history-to", 0, "end height (exclusive) for -build-history: the genesis BTCStartHeight minus 2,016")
		peersFlag = flag.String("peers", "", "comma-separated base URLs of other nodes, e.g. http://10.0.0.2:7368")
	)
	flag.Parse()
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	if *buildHist != "" {
		if err := buildHistory(log, *buildHist, *histTo, *btcURL, *btcUser, *btcPass); err != nil {
			log.Error("build history", "err", err)
			os.Exit(1)
		}
		return
	}
	if *history == "" {
		*history = filepath.Join(*datadir, "btc-history.bin")
	}
	historyFile = *history
	for _, p := range strings.Split(*peersFlag, ",") {
		if p = strings.TrimSpace(p); p != "" {
			peers = append(peers, p)
		}
	}
	if err := run(log, *datadir, *listen, *dev, *interval, *genesis, *keyFile, *btcURL, *btcUser, *btcPass, *founderK, uint32(*founderPP)); err != nil {
		log.Error("qualmd stopped", "err", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger, datadir, listen string, dev bool, interval time.Duration, genesisFile, keyFile, btcURL, btcUser, btcPass, founderKey string, founderPPM uint32) error {
	if err := os.MkdirAll(datadir, 0o700); err != nil {
		return err
	}
	var (
		params chain.Params
		src    btc.Source
		mock   *btc.Mock
		key    *qlm.PrivKey
		err    error
	)
	if dev {
		if keyFile == "" {
			keyFile = filepath.Join(datadir, "validator.key")
		}
		k, err := loadOrCreateKey(keyFile)
		if err != nil {
			return err
		}
		key = &k
		mockPath := filepath.Join(datadir, "mock-bitcoin.json")
		mock, err = btc.LoadMock(mockPath)
		if errors.Is(err, os.ErrNotExist) {
			log.Info("creating mock bitcoin chain", "blocks", btc.ReferenceWindow+100)
			mock = btc.NewMock(btc.ReferenceWindow+100, 12) // 12 sat/vB background traffic
			err = nil
		}
		if err != nil {
			return fmt.Errorf("load mock bitcoin: %w", err)
		}
		src = mock
		gpath := filepath.Join(datadir, "genesis.json")
		if err := readJSON(gpath, &params); errors.Is(err, os.ErrNotExist) {
			tip, _ := mock.TipHeight(context.Background())
			params = chain.DefaultParams()
			params.ChainID = "qualm-devnet"
			params.GenesisTime = time.Now().Unix()
			params.BTCStartHeight = tip - params.ClaimDepth + 1
			params.Bootstrap = k.PubKey()
			if founderKey != "" {
				if params.FounderKey, err = qlm.ParsePubKey(founderKey); err != nil {
					return err
				}
				params.FounderPPM = founderPPM
			}
			data, _ := node.GenesisJSON(params)
			if err := os.WriteFile(gpath, data, 0o644); err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
		if interval == 0 {
			interval = 5 * time.Second
		}
		defer func() {
			if err := mock.Save(mockPath); err != nil {
				log.Error("saving mock bitcoin", "err", err)
			}
		}()
	} else {
		if genesisFile == "" {
			return errors.New("-genesis is required outside -dev")
		}
		if err := readJSON(genesisFile, &params); err != nil {
			return fmt.Errorf("read genesis: %w", err)
		}
		if btcPass == "" {
			btcPass = os.Getenv("QUALM_BITCOIND_PASS")
		}
		src = &btc.RPCSource{URL: btcURL, User: btcUser, Pass: btcPass}
		if keyFile != "" {
			data, err := os.ReadFile(keyFile)
			if err != nil {
				return err
			}
			k, err := qlm.PrivKeyFromHex(strings.TrimSpace(string(data)))
			if err != nil {
				return fmt.Errorf("read key: %w", err)
			}
			key = &k
		}
	}

	db, err := store.Open(filepath.Join(datadir, "chain.db"))
	if err != nil {
		return err
	}
	defer db.Close()
	n, err := node.New(node.Config{DB: db, HistoryFile: historyFile, Params: params, BTC: src, Key: key, Interval: interval, Log: log,
		Peers: peers, SignerState: filepath.Join(datadir, "signer-state.json")})
	if err != nil {
		return err
	}
	if key != nil {
		log.Info("validator", "address", key.PubKey().Address())
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	srv := &http.Server{Addr: listen, Handler: api.New(n, mock), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		log.Info("api listening", "addr", listen, "dev", dev)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("api", "err", err)
			stop()
		}
	}()
	if mock != nil {
		// Persist the mock chain now and then, not only on exit.
		go func() {
			t := time.NewTicker(30 * time.Second)
			defer t.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-t.C:
					_ = mock.Save(filepath.Join(datadir, "mock-bitcoin.json"))
				}
			}
		}()
	}
	err = n.Run(ctx)
	shut, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = srv.Shutdown(shut)
	if errors.Is(err, context.Canceled) {
		return nil
	}
	return err
}

var (
	historyFile string
	peers       []string
)

func buildHistory(log *slog.Logger, out string, to int64, url, user, pass string) error {
	if to <= 0 {
		return errors.New("-build-history-to is required")
	}
	if pass == "" {
		pass = os.Getenv("QUALM_BITCOIND_PASS")
	}
	f, err := os.Create(out)
	if err != nil {
		return err
	}
	defer f.Close()
	src := &btc.RPCSource{URL: url, User: user, Pass: pass}
	h := sha256.New()
	err = btc.BuildHistory(context.Background(), src, to, io.MultiWriter(f, h), func(x int64) {
		log.Info("history", "height", x, "of", to)
	})
	if err != nil {
		return err
	}
	fmt.Printf("%x\n", h.Sum(nil))
	return f.Close()
}

func loadOrCreateKey(path string) (qlm.PrivKey, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		k := qlm.NewPrivKey()
		return k, os.WriteFile(path, []byte(k.Hex()+"\n"), 0o600)
	}
	if err != nil {
		return qlm.PrivKey{}, err
	}
	return qlm.PrivKeyFromHex(strings.TrimSpace(string(data)))
}

func readJSON(path string, v any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, v)
}

# qualm.money

The site is static: `site/` holds the page, its styles and scripts, and the
fonts (Source Serif 4 and IBM Plex Mono, under the SIL Open Font License).
It reads everything from the node's API at `/v1/`, which the web server
proxies to `qualmd`.

* `site/app.js`: the register. Supply, the pot of each block divided among
  its queues, the decay rate, the share minted from half-empty Bitcoin
  blocks, blocks, transactions, addresses and Bitcoin claims. It redraws on
  each block, from `/v1/events`.
* `site/wallet.js`: the wallet and the claim tool. They load `qualm.wasm`,
  which is `wasm/` compiled from the node's own packages (`wallet`, `chain`,
  `btc`, `qlm`), so keys, transactions and claims are encoded exactly as
  validators check them. The key stays in the browser's local storage.
  After-the-fact claims fetch the Bitcoin transaction, its parents and their
  Merkle proofs from mempool.space (set `localStorage["qualm.esplora"]` to use
  another Esplora service).

To build it as the server does:

```sh
cp -r web/site out
GOOS=js GOARCH=wasm go build -ldflags="-s -w" -o out/qualm.wasm ./web/wasm
cp "$(go env GOROOT)/lib/wasm/wasm_exec.js" out/
```

Serve `out/` with `/v1/` proxied to a node (see `deploy/Caddyfile`). For a
local devnet, `qualmd -dev` and any static server with a proxy will do; or
set `localStorage["qualm.node"]` to a node's URL, since its API allows any
origin.

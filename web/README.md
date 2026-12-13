# qualm.money

The site is static and needs no server and no node. It has three pages:
the landing page (`index.html`), the whitepaper (`whitepaper.html`) and
the simulator (`simulator.html`), which runs a year of Qualm in the
browser under the rules a validator enforces:

* **The network.** Sliders set Bitcoin's daily fees (or the past year's
  actual fees, read from mempool.space), the share of them that is claimed,
  how much Qualm users pay in fees, and how much is staked. The page shows
  supply, decay, each week's pot divided among the three queues, the
  validators' weekly net and the weekly decay rate, and can play the year.
* **Your bitcoin.** For one Bitcoin address, the page reads the past year's
  transactions from mempool.space, takes the fee share its inputs paid (pro
  rata by input value, capped at an estimate of the going rate), claims them
  in the simulated network, and shows them held against spent.

The arithmetic is not reimplemented in JavaScript. `qualm.wasm` is `wasm/`
compiled from the node's own packages: `sim` runs the year and calls
`decay` (λ, the index, the weekly rate update) and `chain.Divide` (the same
function every block's pot goes through). A day is computed as one block
carrying the day's traffic and decay; see `sim/sim.go`.

* `site/sim.js`: the simulator page. `site/chart.js`: its SVG charts.
* `site/bitcoin.js`: reads mempool.space in the browser (set
  `localStorage["qualm.esplora"]` to use another Esplora service). Nothing
  is stored and nothing is sent anywhere else.
* `wasm/`: the engine. It also still exports the wallet functions (keys,
  claim outputs, transactions, BIP-322 claims) that an earlier,
  node-backed version of the site used.

The fonts are Source Serif 4 and IBM Plex Mono, under the SIL Open Font
License.

## The whitepaper

`whitepaper/whitepaper.md` is the paper as exported from its Claude Doc,
without the byline and the editor's notes. `tools/whitepaper.py` renders it
into `site/whitepaper.html` with pandoc (formulas as MathML). Re-export and
re-run it when the paper changes; the rendered page is committed, so the
build itself needs no pandoc.

## Build

```sh
web/build.sh            # writes web/out: the page, qualm.wasm, wasm_exec.js
python3 -m http.server -d web/out
```

Any static host will serve `web/out` as it is.

# Qualm

*Make greed legible.*

Reference validator node for Qualm (QLM), as specified in the whitepaper. It is a
working node: it follows Bitcoin, mints QLM against Bitcoin fees, decays every
output by age, pays each block's pot back as fee rebates and producer
remainder, destroys fees, and serves a JSON API for wallets and the explorer.

## Quick start: a devnet

```sh
go build ./cmd/...
./qualmd -dev -datadir devnet -interval 5s        # one validator, mock Bitcoin
./qlm keygen -o alice.key
./qlm dev-claim -to $(./qlm address -key alice.key) -fee 2000000 -vbytes 50000
./qlm balance -key alice.key                      # after ~20 blocks of catch-up
./qlm send -key alice.key -to <address> -amount 0.001
./qlm supply
```

`-dev` creates a mock Bitcoin chain of real, serialised transactions (2,116
blocks of background traffic at 12 sat/vB, so the reference rate is defined),
a validator key, and a genesis file in the data directory. Everything persists
across restarts; delete the directory to start over. `dev-claim` pays a mock
Bitcoin fee with an `OP_RETURN "QLM" <key>` output and buries it 100 blocks
deep. The mint is capped at the transaction's size times the going rate, so a
small, overpaying transaction mints little; `-vbytes` makes it bigger.

## Against Bitcoin

```sh
./qualmd -datadir qualm -genesis genesis.json -key validator.key \
  -bitcoind http://127.0.0.1:8332 -bitcoind-user qualm   # password in QUALM_BITCOIND_PASS
```

Validators need their own bitcoind, v25 or later (for `getblock` verbosity 3,
which reads input values from undo data). It may be pruned. Qualm reads each
block once, when it is 100 blocks deep, and keeps what it needs in its own
index: the header, the block's median fee rate and any in-transaction claims.
Pruning must leave blocks in place until they are 100 deep, and at first start
the 2,016 blocks before the genesis height must still be there; `prune=8000`
is ample. Claimants, wallets and light clients never need a Bitcoin node.

To claim a real transaction's fee, add the output printed by
`qlm opreturn <address>` to it.

## Layout

| Package | What it does |
|---|---|
| `qlm` | Amounts (pangs), BIP-340 keys, `qlm1…` bech32m addresses, tagged hashes |
| `decay` | The decay rule in exact integer arithmetic |
| `btc` | Fees, median fee rates, the reference rate and cap, claim outputs, Merkle proofs, the Bitcoin index, the bitcoind adapter and the mock chain |
| `chain` | Transactions, blocks, the UTXO set, the pot, rebates, remainder, mints, proposer selection and votes |
| `node` | Ledger replay, mempool, block production |
| `api` | HTTP JSON API |
| `cmd/qualmd`, `cmd/qlm` | The node and a command-line wallet |

## Consensus rules as implemented

* **Decay.** The weekly rate d is adaptive, in integer ppm: floor 500
  (0.05%), ceiling 2,300 (0.23%), starting at the ceiling. At every height
  that is a multiple of 10,080, nodes take B, the fees destroyed net of
  rebates over the last min(40,320, h) blocks, and A, the supply after the
  block, and compute u = floor(B × 525,960 × 10⁶ / (A × min(40,320, h))),
  or 0 if A is 0. The target is 2,300 − floor(1,800 × min(u, 100,000) /
  100,000); the new rate is the target clamped to the old rate ± 100, then to
  [500, 2,300], and applies from the next block. Each block adds
  λ = −ln(1 − d/10⁶) / 10,080 (Q64 nats) to the decay index D. An output
  stores v₀ and D at creation and is worth floor(v₀ · e^−(D − D₀)). The
  logarithm and exponential are integer procedures specified in
  `decay/decay.go`; `decay/testdata/vectors.json` pins them, and
  `decay/testdata/check_vectors.py` checks those vectors against 80-digit
  decimal arithmetic. A rule with floor = ceiling is the fixed-rate special
  case; the original 0.1%-a-week tests run on it. Spending resets nothing,
  and outputs worth 0 pangs are removed. Headers print the rate applied, D,
  the measured use at weekly updates, and the next rate.
* **Pot.** The pot of block h is the total value of all outputs at h − 1 minus
  their total at h. Rounding residue and removed dust are in it by
  construction.
* **Rebates.** Transaction i receives `min(floor(fᵢ/2), floor(P·fᵢ/F))`,
  paid to its `rebate_to` key in the block's settlement. The producer receives
  the rest of the pot. Fees are destroyed.
* **Ledger check.** Every block asserts that the outputs' value equals
  supply, and supply always equals minted + founder share − fees destroyed.
  Both are printed in the header with the pot, rebates, remainder and stake.
* **Mints.** Each block names the Bitcoin height it has processed claims
  through, advancing at most 6 Bitcoin blocks per Qualm block. It must mint
  every `OP_RETURN "QLM" <32-byte key>` claim in the Bitcoin blocks it passes,
  in order. A validator recomputes these from its own index, so a block that
  skips one is invalid. The amount is `min(fee, vsize × reference rate)`,
  where the reference rate is the lower median of the median fee rates (in
  sat/kvB, rounded down, weighted by vbytes) of the 2,016 preceding non-empty
  Bitcoin blocks. Each Bitcoin txid mints once. A key that is not a valid
  BIP-340 point uses up the claim and mints nothing.
* **After-the-fact claims.** For a Bitcoin transaction with no `OP_RETURN`
  claim, whoever can spend the output an input spent may claim that input's
  share: floor(min(fee, cap) × input value / total input value). The claim
  carries the transaction, every parent, and a coinbase proof for each block
  involved (see `btc.InputClaim`), so the fee is proven without trusting
  anyone. The owner signs `btc.ClaimMessage` (`GET /v1/claim-message`) with
  BIP-322, in the simple (`smp`) or full (`ful`) variant. That covers P2WPKH,
  P2TR, P2WSH, and P2PKH and P2SH through `ful`. The verifier runs btcd's
  script interpreter and passes every vector in the BIP. Each input mints
  once. The transaction must be in a Bitcoin block at or below the Qualm
  block's Bitcoin height, so it is 100 deep. An `OP_RETURN` claim takes
  precedence over all of them.
* **Before Qualm's start.** A pruned node cannot compute median fee rates
  for old blocks, so the genesis names the SHA-256 of a history file of every
  earlier block's median fee rate and weight (`btc.History`). It is built
  once from an unpruned node with `qualmd -build-history`. Anyone can
  rebuild it and compare. Headers for old blocks come from the validator's
  own bitcoind, which keeps every header even when pruned.
* **Founder share φ.** `founder_ppm` and `founder_key` are genesis
  parameters printed in every header. The default is zero.
* **Validation.** A validator rebuilds each block from its proposal (time,
  producer, Bitcoin height, transactions) and requires an identical header
  and body, then requires votes from more than two thirds of stake.
* **Proposers.** Stake-weighted, seeded by the parent hash. While nothing is
  staked, the genesis `bootstrap` key produces. Stake is an output of kind
  `stake`, and it decays like any other.

## API

All amounts are integer pangs (1 QLM = 100,000,000 pangs). CORS is open.

| Endpoint | |
|---|---|
| `GET /v1/status` | Height, tip, next proposer, Bitcoin heights, supply |
| `GET /v1/params` | Genesis parameters |
| `GET /v1/supply` | In existence, minted, founder, fees destroyed, decayed, rebates, remainder, staked, the share minted from Bitcoin blocks less than half full, the decay rate; Bitcoin and Scruple columns |
| `GET /v1/decay` | Current weekly rate, annual loss at that rate, λ, D, last measured use, target, next update |
| `GET /v1/blocks?before=&limit=` | Recent headers |
| `GET /v1/blocks/{height or hash}` | A block with its txids, per-tx fees and rebates |
| `GET /v1/txs/{id}` | Included (with fee and rebate) or pending |
| `POST /v1/txs` | Submit a signed transaction |
| `GET /v1/addresses/{address}` | Balance now and in a year, stake, UTXOs |
| `GET /v1/validators` | Stake and share per validator |
| `GET /v1/claims/{bitcoin txid}` | `minted`, `queued`, `inputs` (after-the-fact claims, minted or pending) or `unknown` |
| `POST /v1/claims` | Submit a signed after-the-fact claim (`btc.InputClaim`) |
| `GET /v1/claim-message?txid=&input=&to=` | The exact text to sign with BIP-322 |
| `GET /v1/bitcoin` | Final and processed Bitcoin heights, current reference rate |
| `GET /v1/events` | Server-sent events, one per block |
| `POST /dev/bitcoin/pay`, `/mine`, `/fund`, `/spend`, `/prove` | Devnet only: pay fees, mine, fund a script, spend it, and assemble an unsigned claim |

A transaction's id is the BIP-340 tagged hash `QLM/tx` of its canonical
encoding without signatures (see `chain.Tx.ID`), and each input signs that id
with the key of the output it spends. The fee is implicit: the inputs'
decayed value at inclusion minus the outputs. It shrinks by about 10⁻⁷ of the
inputs per block of delay, so wallets leave a margin and may set `expiry`.

## Not built yet

* **A claim tool that gathers proofs** from a public Bitcoin data service,
  such as a transaction's hex and Merkle proof, for any transaction. That is
  next week's web wallet. On a devnet, `POST /dev/bitcoin/prove` does it.
* **Light-client proofs of compelled claims.** In-transaction claims in a
  block carry the Bitcoin transaction and its Merkle and coinbase proofs, so
  a light client can check that the transaction exists and names the key. It
  cannot check the fee without the parents, which a pruned node may no longer
  have. Validators check fees from their own Bitcoin index.
* **Several validators.** Block gossip, vote collection, inclusion lists
  (after EIP-7805), unbonding and slashing. The rules for votes and
  stake-weighted proposers are in place; the networking is not.
* **Scruple.** Its column reads zero until Scruple specifies its fees.

## Tests

```sh
go test ./...
```

They cover the decay vectors, the fixed-rate case against floating point over decades, weekly rate updates (idle, busy, step limit, bounds), the cap, the founder
share, rebates and destroyed fees, wash trading losing at least half its fee,
dust removal, stake taking over from the bootstrap key, forged signatures,
double spends, tampered blocks (skipped claims, inflated settlement, missing
or foreign votes), Merkle proofs and the 64-byte-transaction defence, BIP-322 against the BIP's own vectors, after-the-fact claims (pro-rata shares, wrong signer, changed key, missing or repeated parents, depth, OP_RETURN precedence, each input once), the history file, median
fee rates by vbytes, and an end-to-end devnet through the API with a restart.

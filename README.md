# Qualm

*Make greed legible.*

Qualm (QLM) is a currency in which holding money costs something and using it
earns part of the cost back. Every balance decays by age. Each block's decay,
together with new coins minted only against fees paid on Bitcoin, is paid out
to the people who paid for something: Bitcoin claimants, Qualm spenders and,
with whatever they leave, the validators. There is no premine, no emission and
no founder.

* Site and simulator: [qualm.money](https://qualm.money)
* Whitepaper: [qualm.money/whitepaper.html](https://qualm.money/whitepaper.html)

**No Qualm network is running.** This repository is the reference node and
the site. It is specified in full. Nothing here is for sale.

This is a working node: it follows Bitcoin, mints QLM against Bitcoin fees,
decays every output by age, pays each block's pot out through three queues,
destroys fees, and serves a JSON API. It runs on a devnet against a mock
Bitcoin chain, and its tests run in a few minutes:

```sh
go test ./...
```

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

## A devnet with several validators

A second node can follow the first one's mock Bitcoin through a
bitcoind-compatible endpoint the devnet serves at `/dev/bitcoind`:

```sh
./qualmd -dev -datadir devA -interval 2s -peers http://127.0.0.1:7369
./qlm keygen -o v2.key
./qualmd -datadir devB -listen 127.0.0.1:7369 -genesis devA/genesis.json -key v2.key \
  -bitcoind http://127.0.0.1:7368/dev/bitcoind -peers http://127.0.0.1:7368 -interval 2s
./qlm dev-claim -to $(./qlm address -key v2.key) -fee 50000
QUALM_NODE=http://127.0.0.1:7369 ./qlm stake -key v2.key -amount <its balance>
```

Once the stake is in a block, the second node joins by itself; from the
next block the first claimant stops producing alone and the
staker produces; the first node follows. Add more the same way.

## Against Bitcoin

No network is running; this is how a validator would run one.

```sh
./qualmd -datadir qualm -genesis genesis.json -key validator.key \
  -bitcoind http://127.0.0.1:8332 -bitcoind-user qualm \  # password in QUALM_BITCOIND_PASS
  -listen 0.0.0.0:7368 -peers http://peer1:7368,http://peer2:7368
```

Peers gossip over the same HTTP port (`POST /p2p/msg`) and serve committed
blocks for catch-up (`GET /p2p/blocks/{height}`). The validator remembers
what it signed in `signer-state.json` in the data directory, so a restart
cannot make it sign twice and get slashed; never copy a data directory to a
second machine with the same key.

Validators need their own bitcoind, v25 or later (for `getblock` verbosity 3,
which reads input values from undo data). It may be pruned. Qualm reads each
block once, when it is 100 blocks deep, and keeps what it needs in its own
index: the header, the block's median fee rate and any in-transaction claims.
Pruning must leave blocks in place until they are 100 deep, and at first start
the 2,016 blocks before the anchor must still be there; `prune=8000`
is ample. Claimants, wallets and light clients never need a Bitcoin node.

To claim a real transaction's fee, add the output printed by
`qlm opreturn <address>` to it.

## qualm.money

The site in `web/` is static: it runs a year of Qualm in the browser, with
this repository's own rules compiled to WebAssembly, for the network as a
whole and for any Bitcoin address's past year of fees. `web/build.sh`
builds it; see `web/README.md`. It needs no node.

## Layout

| Package | What it does |
|---|---|
| `qlm` | Amounts (pangs), BIP-340 keys, `qlm1…` bech32m addresses, tagged hashes |
| `decay` | The decay rule in exact integer arithmetic |
| `btc` | Fees, median fee rates, the reference rate and cap, claim outputs, Merkle proofs, the Bitcoin index, the bitcoind adapter and the mock chain |
| `chain` | Transactions, blocks, the UTXO set, the pot and its three queues, mints, proposer selection and votes |
| `consensus` | Tendermint-style rounds (propose, prevote, precommit, locks), inclusion lists, equivocation evidence, the double-sign guard |
| `p2p` | Gossip between nodes over HTTP |
| `node` | Ledger replay, mempool, Bitcoin and peer sync, the consensus backend |
| `api` | HTTP JSON API |
| `sim` | A year of Qualm without a chain, for the site: the node's own decay and queue functions, a day at a time |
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
* **One tap, three queues.** Block h's pot is P = D + M: D is what all
  outputs lost to decay (with rounding residue, removed dust and last
  block's carry), M the pangs claimed against Bitcoin fees in the block. With
  F the block's Qualm fees and V what staked outputs lost to decay,
  W = M + 3F + V: a pang of Qualm fee asks three times what a sat of
  Bitcoin fee does. Claimants and spenders each get their share in
  proportion to what they asked, `floor(x · min(W, P) / W)` with x = mⱼ or
  3fᵢ: claimant j keeps all of it (at most a pang per sat); spender i keeps
  at most nine tenths of its fee, `min(share, floor(9fᵢ / 10))`, to its
  `rebate_to` key, and the rest of its share is destroyed. As Qualm is
  used, a pang spent comes to earn back more than a sat claimed. Validators share what is left,
  G = P − claimants' shares − spenders' shares, by their own stake's decay,
  `floor(G · vₖ / V)`, with no ceiling. If W = 0 the pot is destroyed; if
  nothing is staked, G is. A proposer whose round passed without its block
  forfeits its share, and that and rounding dust carry into the next pot.
  Only M adds to supply; fees are destroyed. When Qualm is idle (P > W),
  claims are paid in full and validators take everyone's decay less what
  spenders asked; when it is busy (P < W), every queue gets P/W of what it
  put in, so a Bitcoin claim pays less than a pang per sat and validators
  get back less than their stake lost. More spending never pays validators
  more, at any age of the chain (`chain/queues.go`, `chain.Divide`).
* **Ledger check.** Every block asserts that the outputs' value plus the
  carry equals supply, and that supply equals minted − fees
  destroyed − slashed − pot destroyed. Headers print the pot, M, what each
  queue received, V, the carry and anything destroyed.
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
* **Forward only.** Genesis commits to an anchor Bitcoin block
  (`btc_start_height` and its hash, `btc_anchor`). Only fees in blocks after
  it can be claimed, by either path; anything at or before it is refused, so
  nothing exists at launch that was not paid for afterwards. A claim mints
  at face value (capped) in the block that includes it and decays from
  there. Every validator checks at start, and the chain checks in its first
  block, that its bitcoind has the anchor.
* **The anchor by rule.** The anchor is the first Bitcoin block whose
  median time past is at or after `anchor_after`, 00:00 UTC on 14 December
  2026 on mainnet (`chain.MainnetAnchorAfter`). Genesis time is that block's
  median time past. Nobody picks either; every validator checks both.
* **No founder.** There is no founder share, no founder key and no
  bootstrap key. Nothing is minted outside the pot and the claims.
* **Validation.** A validator rebuilds each block from its proposal (time,
  producer, Bitcoin height, transactions) and requires an identical header
  and body, then requires votes from more than two thirds of stake.
* **Proposers.** Stake-weighted, seeded by the parent hash, the height and
  the round. While no stake is live, the pioneer produces: the key in the
  first valid in-transaction (`OP_RETURN`) claim in a final Bitcoin block
  after the anchor. Until such a claim is final there is no block 1.
  Stake is an output of kind `stake`, and it decays like any other.
* **Live stake only.** Stake counts toward votes, proposing and the
  validators' queue only once its key has joined: a `join` signed by the
  key, carried in a block, which a running node sends by itself. Each block
  carries the parent's precommits (`last_commit`); a validator absent from
  them for `absent_blocks` (1,440, a day) stops counting, keeps its stake,
  and its node joins again when it returns. So staking from a wallet with no
  node behind it cannot halt the chain. A live validator with more than a
  third of stake that then goes offline still can: that is the price of
  Tendermint's finality.
* **Consensus.** Tendermint: each height runs rounds of propose, prevote and
  precommit; a block commits with precommits from more than two thirds of
  stake, and those precommits travel in the block. A validator that prevotes
  or precommits a block locks on it. Safety holds while less than a third of
  stake is faulty; the chain halts rather than forks when more is offline.
* **Inclusion lists (after EIP-7805).** At each height the 16 largest stakes
  each publish a signed list of up to 16 pending transactions. Validators
  prevote nil on a proposal that leaves out a listed transaction which would
  still be valid after it, unless the block is full. A proposer cannot
  censor a transaction that any committee member has seen.
* **Unbonding.** Stake can only become stake or an `unbonding` output with
  `until` at least 20,160 blocks (two weeks) ahead, spendable after that.
  Slashing reaches it until then.
* **Slashing.** Two signed votes from one key for different blocks at the
  same height, round and step are evidence. Any proposer includes it; the
  offender's stake and unbonding outputs are destroyed (`slashed` in the
  supply), once per offence.

## API

All amounts are integer pangs (1 QLM = 100,000,000 pangs). CORS is open.

| Endpoint | |
|---|---|
| `GET /v1/status` | Height, tip, next proposer, Bitcoin heights, supply |
| `GET /v1/params` | Genesis parameters |
| `GET /v1/supply` | In existence, minted, fees destroyed, decayed, claims paid, rebates, validators, pot destroyed, staked, the share minted from Bitcoin blocks less than half full, the decay rate; Bitcoin and Scruple columns |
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
| `POST /dev/bitcoind` | Devnet only: bitcoind JSON-RPC for the mock chain, for other nodes' `-bitcoind` |
| `POST /p2p/msg`, `GET /p2p/blocks/{height}` | Between nodes: gossip and catch-up |

A transaction's id is the BIP-340 tagged hash `QLM/tx` of its canonical
encoding without signatures (see `chain.Tx.ID`), and each input signs that id
with the key of the output it spends. The fee is implicit: the inputs'
decayed value at inclusion minus the outputs. It shrinks by about 10⁻⁷ of the
inputs per block of delay, so wallets leave a margin and may set `expiry`.

## Not built yet

* **A claim tool that gathers proofs** from a public Bitcoin data service,
  such as a transaction's hex and Merkle proof, for any transaction. On a
  devnet, `POST /dev/bitcoin/prove` does it.
* **Light-client proofs of compelled claims.** In-transaction claims in a
  block carry the Bitcoin transaction and its Merkle and coinbase proofs, so
  a light client can check that the transaction exists and names the key. It
  cannot check the fee without the parents, which a pruned node may no longer
  have. Validators check fees from their own Bitcoin index.
* **Peer discovery and authenticated transport.** Peers are a static list,
  over plain HTTP. Every consensus message is signed, so a peer can drop or
  delay messages but not forge them; put a TLS proxy in front for privacy.
* **Scruple.** Its column reads zero until Scruple specifies its fees.

## Tests

`go test ./...` covers the decay vectors, the fixed-rate case against floating point over decades, weekly rate updates (idle, busy, step limit, bounds), the cap, the pioneer making the first block, rebates and destroyed fees, wash trading losing at least a tenth of its fee (by a plain key and by a staked
producer), a Bitcoin claim paid under a pang per sat when Qualm is busy and
in full when idle, validators taking the rest when idle and less than their stake lost when busy, the spenders' nine-tenths ceiling destroying what it cuts off, a spent pang beating a claimed sat when busy, a missed proposer forfeiting,
dust removal, stake taking over from the pioneer, the anchor rule, forged signatures,
double spends, tampered blocks (skipped claims, inflated settlement, missing
or foreign votes), Merkle proofs and the 64-byte-transaction defence, BIP-322 against the BIP's own vectors, forward-only issuance (claims at or before the anchor refused by both paths, a wrong anchor refused), after-the-fact claims (pro-rata shares, wrong signer, changed key, missing or repeated parents, depth, OP_RETURN precedence, each input once), median
fee rates by vbytes, an end-to-end devnet through the API with a restart,
consensus with four in-process validators (agreement, one down, two down
halts, an equivocator slashed, inclusion lists forcing a censored
transaction in), unbonding, and five nodes over HTTP that claim, stake
through gossip, take over from the first claimant, lose one validator and
then catch it up after a restart.

## Licence

MIT, as Bitcoin. See `LICENSE`. The fonts in `web/site/fonts` are under the SIL Open Font License.

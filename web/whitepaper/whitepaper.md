# Qualm: a currency that makes greed legible

*Make greed legible.*

## Preface

This afternoon I said nobody has built that. That was a lie.

Yesterday I argued that Scruple passes every test Bitcoin uses to dismiss an altcoin. Today I argued that its deepest fault is not its own. It is the fault Scruple inherited from Bitcoin: reward the machine, forgive the hoarder, let the spender carry the network.

A fault that is inherited has to be corrected where it started. Qualm is therefore bootstrapped from Bitcoin, the original, and not from Scruple, the imitation. There is no premine, no sale and no emission. Every QLM that will ever exist is paid for by someone who paid a fee to move bitcoin.

What follows is a specification, written to be implemented.

## Abstract

Qualm (QLM) is a currency in which holding money costs something and using it earns part of that cost back. Every unspent output loses value with age, at a rate that rises when the money sits idle and falls when it is used: between 0.05% and 0.23% a week, around the 0.1% Silvio Gesell proposed in 1916. No one sets the rate; fees do. Moving coins does not reset the loss.

Each block has one pot, filled by the value lost to decay and by new money minted against Bitcoin fees. Three queues share it in proportion to what each paid: people who paid Bitcoin fees, people who paid Qualm fees, and validators, whose stake decays like everyone else's. A pang of Qualm fee counts three times a satoshi of Bitcoin fee. Qualm fees are destroyed, and no spender recovers more than nine tenths.

There is no emission. QLM is minted only against fees paid on Bitcoin's base layer after Qualm began, one pang (10⁻⁸ QLM) per satoshi, proven by the claimant and checked without an oracle, a bridge or a custodian.

Consensus is proof of stake. Its validators earn the most when the economy is idle and the least when it is busy. Qualm does not resolve this conflict of interest. It publishes it, in every block.

Qualm charges the hoarder, rebates the spender, and pays the machine when nobody is spending.

## 1. Motivation and prior art

In Bitcoin and its descendants, new money goes to whoever spends the most on computation, by the clock, whether anyone transacts or not. Once issued, money costs nothing to hold, so the rational holder holds. The network's security is then paid by the fees of those who still move. Supply tracks time, not use.

Qualm changes three things. Holding costs something. New money goes to people in proportion to what they paid to use money. And the people who run the system are paid in a way that shows, on-chain, exactly whose interest they serve.

None of the parts is new. Qualm's contribution is the arrangement.

| Work | Year | What it did | What Qualm takes from it |
| --- | --- | --- | --- |
| Silvio Gesell, *The Natural Economic Order* | 1916 | Proposed *Freigeld*, notes that lose value unless stamped, at 0.1% a week | The rate |
| Wörgl stamp scrip | 1932–1933 | An Austrian town issued notes that lost 1% a month; the national bank ended it | Evidence that a town will accept it |
| Irving Fisher, *Stamp Scrip* | 1933 | Argued for demurrage money in the United States | Nothing further |
| John Maynard Keynes, *General Theory*, ch. 23 | 1936 | Wrote that "the idea behind stamped money is sound", and that Gesell's rate "would be too high in existing conditions" | The endorsement, and the warning |
| Freicoin (Mark Friedenbach) | 2012 | A Bitcoin fork with demurrage of about 4.9% a year, paid to miners; most early issuance assigned to a foundation | Proof that demurrage works on a UTXO chain; a reason not to pay it all to the people who run the chain |
| Counterparty | 2014 | Issued its token against bitcoin provably destroyed | The idea of issuing against a cost proven on Bitcoin; Qualm proves a fee, not a burn |
| Ethereum EIP-1559 | 2021 | Destroys the base fee so producers cannot profit from fees they pay themselves | Destroying fees |
| Ethereum EIP-7805 (FOCIL, draft) | 2024 | Committees of validators publish inclusion lists that a block must satisfy | Forced inclusion |

Freicoin is the closest ancestor. Its demurrage paid the miners, and its launch paid a foundation. Qualm shares its demurrage between the people who pay to use money and its validators, whose share shrinks as use grows, and it has no foundation to pay.

## 2. Decay

Every unspent output loses value with age. The rate is not fixed. It rises when Qualm is idle and falls when Qualm is used, between a floor of 0.05% a week (about 2.6% a year) and a ceiling of 0.23% a week (about 11.3% a year). No one sets it. It is computed from fees, the one measure of use that cannot be faked at a profit.

Qualm produces a block every 60 seconds, so a week is 10,080 blocks.

**The rate.** Once a week, nodes measure u: the fees destroyed over the previous four weeks, net of rebates, annualised, as a share of supply. The weekly decay rate for the coming week is:

```latex
d = d_{\max} - (d_{\max} - d_{\min}) \cdot \min\left(1, \frac{u}{u^*}\right)
```

with d\_min = 0.05%, d\_max = 0.23% and u\* = 10% of supply a year. The rate moves by at most 0.01 percentage points a week. When Qualm's users pay a tenth of the money supply a year in fees, decay sits at the floor. When nobody pays anything, it climbs to the ceiling. At 72% of the target it equals Gesell's 0.1%.

Qualm begins at the ceiling, because at genesis nobody is using it.

**How the index moves.** The weekly rate is spread evenly over the week's blocks; nothing happens at the boundary except the change of rate. Every block adds the same λ = −ln(1 − d) / 10,080 to the index, computed once when the rate is set, in fixed point with 64 fractional bits, rounded down. A rate measured at a block whose height is a multiple of 10,080 applies from the next block. Rounding down makes the index run slow by less than 2⁻⁶⁴ of a nat per block, and every node runs slow identically.

Nodes keep a running decay index D: the sum, over every block since genesis, of that block's decay in natural-log units. An output created at height h₀ with value v₀ is worth, at height h:

```latex
v(h) = v_0 \cdot e^{-(D_h - D_{h_0})}
```

The value is computed in fixed-point arithmetic and rounded toward zero. Rounding residue goes to the pot (section 3).

When an output is spent, its inputs count at their decayed value. The new outputs start from that value and continue to decay. Moving coins therefore resets nothing: decay already taken is not returned, and decay still to come is not avoided. There is no exemption for staked coins, validators or exchanges, and there is no founder to exempt.

Three consequences follow.

- **No lost coins.** In Bitcoin, coins whose keys are lost leave circulation permanently. In Qualm they decay into the pot and return to circulation. Qualm has no lost coins, only slow ones.
- **The UTXO set cleans itself.** An output whose value has decayed below one pang (10⁻⁸ QLM) is removed by consensus.
- **Holding has a price, and it is printed.** A wallet displays what a balance is worth now and what it will be worth in a year at the current rate.

**Why these bounds.** The ceiling is Wörgl's 1% a month, expressed weekly: the highest demurrage with a working precedent. Wörgl set it in a depression, and a depression is when Qualm charges it. The floor is half of Gesell's 0.1% a week, so that holding never becomes free. Keynes thought Gesell's rate "too high in existing conditions". Qualm charges less than Gesell when its money is in use, and more when it is not.

## 3. One tap, three queues

Each block has one pot, filled from two sources: the value every output lost to decay during the block, and the new pangs minted against Bitcoin fees claimed in the block (section 4). Only the second adds to supply. The pot is divided among three queues, in proportion to what each paid in that block.

| Queue | What it paid this block | Most it can receive |
| --- | --- | --- |
| Bitcoin claimants | Bitcoin fees, claimed | 1 pang per satoshi |
| Qualm spenders | Qualm fees, which are destroyed, counted three times | Nine tenths of the fee |
| Validators | The decay of their own stake | No limit: whatever the other two queues leave |

**The formula.** For block h, let D be the decay of all outputs (with rounding residue and dust removed), M the pangs claimed against Bitcoin fees, F the Qualm fees paid, and V the decay suffered by staked outputs. Then:

```latex
P = D + M, \qquad W = M + 3F + V, \qquad r = \frac{P}{W}
```

A claimant who claimed m receives m · min(1, r). A spender who paid f is due 3f · min(1, r) and receives at most nine tenths of its fee, f · min(9/10, 3r); whatever the ceiling cuts off is destroyed. Validators share what remains once claimants and spenders have their dues, G = P − min(1, r) · (M + 3F), in proportion to the decay of their own stake. Payments go to keys named in the transactions, in a settlement output at the end of the block. If nothing is staked, G is destroyed.

**What r means.** r is what the pot pays for each pang asked of it. When Qualm is idle, r is large: claimants are paid in full, and validators take everything else, which is everyone's decay. When Qualm is busy, r falls: a Bitcoin claim returns less than a pang per satoshi, spenders recover less than nine tenths, and validators' share approaches nothing. A Bitcoin claim pays in full while three times what Qualm's users pay in fees is less than what unstaked holders lose to decay (3F ≤ D − V). Spenders recover the full nine tenths while r ≥ 0.3. Below that, what a spender is due above its ceiling is destroyed, not handed to validators, so more spending never pays validators more, at any age of the chain.

**Why a Qualm fee counts three times.** Qualm fees are destroyed, so Qualm's users can only spend what Bitcoin claims brought in. Over the years their fees approach the pangs claimed and never pass them. If a pang of fee asked the pot for no more than a satoshi of claim does, a claimant would always be paid at least what a spender gets back, however much Qualm was used. At three times, the order reverses as soon as r falls below 0.9: from then on a claimed satoshi returns r of a pang, and a spent pang returns three times that, up to nine tenths. The more Qualm is used, the less a Bitcoin fee is worth claiming and the more a qualm is worth spending.

| Stage (25% of supply staked; claims of 5% of supply a year) | Decay rate | Qualm fees, % of supply a year | A Bitcoin claim pays | A Qualm fee recovers | Validators' annual return |
| --- | --- | --- | --- | --- | --- |
| Launch: no supply, no traffic | Ceiling | None | 1 pang per satoshi | Nothing to recover | No stake yet |
| Idle | 11.3% a year | 0% | 1 pang per satoshi | Nothing to recover | +34.0% |
| Busy | 2.6% a year | 20% | 0.12 pang per satoshi | 35% | −2.3% |

**Spend bitcoin, then spend qualms.** At launch Qualm has no supply and no traffic, so the pot is almost entirely new pangs and claimants take almost all of it. Spend bitcoin, earn qualms. As supply grows and Qualm is used, spenders join the queue, and every Bitcoin claim returns less per satoshi. The incentive turns: out of bitcoin, into qualms, and keep them moving. Holding qualms costs decay. Holding bitcoin earns nothing.

**Wash trading loses money at any size.** A spender recovers at most nine tenths of its fee, so it loses at least a tenth. Adding transactions raises W and lowers r for everyone, so spending more never raises anyone's ratio. A block producer gains nothing from its own transactions: it pays the fee, recovers at most nine tenths, and as a validator its share of G falls. Bitcoin claims cannot be wash-traded on Qualm, because their cost is paid to Bitcoin's miners; the miners' own case is section 6.

**Supply.** Supply grows only by M, the pangs claimed against Bitcoin fees, and shrinks only by F, the Qualm fees destroyed. Decay never changes supply; it moves value from holders into the queues. Only Bitcoin grows the money. The queues compete for who receives it.

## 4. Issuance: proof of fee, on Bitcoin

QLM is minted only against fees paid on Bitcoin's base layer after Qualm's anchor block: one pang for each satoshi of fee, up to a cap. A pang is the smallest unit of QLM; 100,000,000 pangs make one QLM, so one QLM minted means one bitcoin paid in fees. Its sign is a zero struck through, written Ø where the sign is not available: the number of founders, the founders' share, and where a qualm left alone is heading. Minted pangs go into the block's pot (section 3). A claimant receives up to one pang per satoshi: in full while Qualm is quiet, and less as it gets busy. The genesis block contains no coins. There is no premine, no allocation and no block reward.

**What Scruple got right.** Scruple's issuance has no premine, no discretion and no insider. Nobody chose who received the first coins, nobody can change the schedule, and nobody was paid before the public could be. These are the right answers, and Scruple deserves the credit for holding to all three at launch. Proof of fee keeps them without qualification. No fee paid before Qualm's anchor block can be claimed, no QLM exists before the first claim, and no one can adjust the rule. There is no founder, no founder's share and no appointed first producer. What Scruple got wrong is what it pays for: computation, by the clock. Qualm pays for fees, by the satoshi, and mines nothing. This afternoon's essay explained why.

**Two ways to claim.**

1. **In the transaction.** The Bitcoin transaction carries an output `OP_RETURN "QLM" <32-byte public key>`. Every signer of the transaction signed that output, so the whole fee belongs to that key. This form takes precedence over any other claim on the same transaction.
2. **After the fact.** For any Bitcoin transaction after the anchor block without such an output, once it is buried deep enough (after the fact means after the transaction, never before the anchor), the fee is divided among the inputs in proportion to their value. Whoever can sign for an input's key (by a [BIP-322](https://github.com/bitcoin/bips/blob/master/bip-0322.mediawiki) signature) may claim that input's share to a Qualm key.

Each transaction, or each input, can be claimed once.

**Conflicting claims.** An in-transaction claim is processed when a Qualm block passes its Bitcoin block, before any after-the-fact claim in the same Qualm block, and it uses up the whole transaction. If the key it names is not a valid key, it mints nothing and still uses the transaction up. After-the-fact claims are processed in block order, and the first valid claim on an input wins. A block that carries a second claim on the same input, or a claim on a transaction already claimed in full, is invalid. The signed message is plain text, one item per line: "Qualm claim", the hash of Qualm's genesis block, the Bitcoin transaction id, the input number, and the receiving Qualm address. The genesis hash binds the signature to this chain; on a testnet or a fork it is worthless. BIP-322 hashes it under its own tag and signs it as a virtual transaction that can never be broadcast, so the signature cannot spend bitcoin. The opening words keep it from being read as any other BIP-322 message.

**The anchor.** Qualm's genesis block commits to the height and hash of one Bitcoin block, the anchor. The anchor is not chosen. It is the first Bitcoin block whose median time past, the middle timestamp of that block and the ten before it, is at or after 00:00 UTC on 14 December 2026, and Qualm's genesis time is that median. A miner can set its own timestamp, but not the median of eleven. Every validator checks the rule; a genesis that names another block is another chain. Only fees paid in Bitcoin blocks after the anchor can be claimed. Nothing paid before it will ever mint. At launch nobody owns a pang. There is no founder. Bitcoin's genesis block carries a headline from *The Times* of 3 January 2009, as proof that it was made no earlier. Qualm's genesis carries a Bitcoin block hash, which no one could know before that block was mined. It proves the same thing: nothing existed before.

**The fee, not the move.** Moving bitcoin is not spending it. A transfer between one's own wallets, or an exchange consolidating its deposits, spends nothing except the fee. The fee is the only part of a Bitcoin transaction that is spent beyond argument: it leaves the sender for good, for every sender but one (section 8). Qualm does not ask whether you spent your bitcoin. It asks what you paid to be allowed to. A self-transfer or a consolidation mints its fee, and nothing more.

**What a claim proves.** A Bitcoin transaction does not state its own fee; the fee is the value of its inputs minus the value of its outputs. A claim therefore carries the transaction, its Merkle proof to a Bitcoin block header, and each parent transaction with its own Merkle proof, so that every input's value is proven. The block must be buried under at least 100 Bitcoin blocks, the depth Bitcoin itself requires before a miner may spend a coinbase. Anyone holding Bitcoin's header chain can check a claim. There is no oracle, no bridge and no custody.

**The cap.** A claim mints at most the transaction's virtual size times a reference fee rate: the median, across the 2,016 Bitcoin blocks immediately before the transaction's block, of each block's median fee rate. A block's median fee rate comes from sorting its non-coinbase transactions by fee rate, ties kept in block order, and taking the rate of the transaction that holds the middle virtual byte: the first at which the running total of virtual size reaches half the block's. Blocks with no transactions besides the coinbase are skipped. When the window holds an even number of medians, the lower middle value is used. Fee rates are counted in satoshis per thousand virtual bytes, rounded down, and the cap rounds down. Paying more than the going rate is permitted. It is not rewarded. Section 6 explains why the cap is necessary.

**Validators follow Bitcoin.** Each Qualm block names the Bitcoin block it has processed claims through. Validators run a pruned Bitcoin node, and a Qualm block is invalid if it omits an in-transaction claim from a Bitcoin block it has passed. Light clients need only the proofs.

**The first block.** Genesis names no producer and no key. The first block is made by whoever first claims a Bitcoin fee after the anchor: the Qualm key in the first valid in-transaction claim, once its Bitcoin block is 100 deep. Until then there is no first block. Whoever wants Qualm to start has to pay a Bitcoin fee to start it. Nothing is minted to anyone but claimants, and nothing is paid to anyone by rule.

**Consequences.**

- Every on-chain Bitcoin transaction now creates a claim to a Keynesian currency. Its sender can leave the money on the table, or claim it and admit to wanting it. There is no dignified option.
- Qualm's supply is a public meter of Bitcoin's use. The explorer shows two figures: QLM minted, which reads what the world has paid to move bitcoin since Qualm began, as far as anyone has claimed it, and QLM in existence, which is that minus what Qualm's own users have paid to use Qualm. A third figure shows the share of QLM claimed from Bitcoin blocks less than half full, where the cap is weakest (sections 6 and 8).
- Lightning payments mint nothing, because they pay no base-layer fee. Lightning mints only at its edges, when a channel is opened or closed. The currency that rewards spending rewards only expensive spending.
- Faking a claim means paying real fees to Bitcoin's miners. Qualm cannot be mined by any processor, owned or stolen; there is nothing to hijack a stranger's computer for. Sybil resistance costs Qualm nothing; every fraudulent QLM is paid for by enriching the people Qualm was written about.
- To the extent QLM is worth anything, it subsidises everyone who pays a Bitcoin fee, and therefore Bitcoin's miners. Bitcoin's fee market, which is expected to carry its security once the subsidy ends, acquires a buyer of last resort. Qualm does not intend to help Bitcoin. It does.
- Nothing paid before the anchor mints anything. That includes every fee of Bitcoin's history before Qualm, and the first transaction between two people, from Satoshi Nakamoto to Hal Finney in block 170, which paid no fee in any case. Holding bitcoin earns nothing. Only paying for it to move does.
- Scruple's base-layer fees will be accepted on the same terms, at par, one pang per grain, once Scruple specifies them. Until then its column on the explorer reads zero, which is also accurate.

## 5. Consensus and the validator's interest

Qualm uses a conventional Byzantine-fault-tolerant proof of stake. Validators lock QLM as stake, propose blocks in proportion to it, and finalise a block when two thirds of stake sign it. Equivocation is slashed. None of this is novel, and none of it is the point.

The point is what validators are paid. Their only income is the validators' queue: whatever claimants and spenders leave in the pot. Their stake decays like every other output. Their net return therefore depends on how busy the economy is, and on what share of all QLM is staked.

| Share of supply staked | Validators' annual return, idle economy (decay at ceiling) | Validators' annual return, busy economy (decay at floor) |
| --- | --- | --- |
| 10% | +101.9% | −2.6% |
| 25% | +34.0% | −2.6% |
| 50% | +11.3% | −2.6% |
| 75% | +3.8% | −2.6% |

"Idle" means no fees: decay climbs to its ceiling, claimants take back exactly their own pangs, and validators receive the rest, which is the decay of every holder. They lose only the decay of their own stake. "Busy" means fees at or above the target: decay falls to its floor, claimants and spenders take nearly all of the pot, and in the limit validators keep only the decay of their own stake, as a loss. (Section 3's busy example, with fees of 20% of supply, gives −2.3%.)

Adaptive decay sharpens this. The rate rises when the money is not used, and the pot is that rate applied to everyone's holdings. Validators are therefore paid the most exactly when the economy is in recession. In a recession their return on stake can exceed 100% a year. In a boom they lose 2.6%. This is not a side effect we failed to remove. It is the mechanism, working.

The people who run Qualm have a direct, measurable interest in nobody using it.

Qualm does not correct this. It is the arrangement every monetary system has, made exact. Validators stand where a central bank stands: they operate the money, and they are paid out of it. In Qualm their conflict of interest is not a matter of interpretation. It is a number, in every block, next to their key.

A validator that also does business on Qualm has two incomes, and both are paid by idleness. As a customer it receives rebates, which are funded by other people's decay. As a validator it receives what the other queues leave, which is largest when other people are not transacting. Its best position is to be the economy's largest customer and its largest rentier at once.

**What the protocol prevents.** A producer would profit from leaving fee-paying transactions out of its block. Qualm therefore enforces inclusion, after EIP-7805: each slot, a committee of validators publishes lists of pending transactions, and validators refuse to finalise a block that omits a listed transaction it had room for. In-transaction claims from Bitcoin are compelled by Bitcoin itself (section 4).

The protocol denies validators the means to act on their interest in any single block. It leaves them every means to act on it politically.

## 6. Attacks, and what we did not fix

Every attack on Qualm below is an incentive that already exists. Qualm attaches a price to it and prints the price. Each entry ends with who the attacker is and what they already do.

**Bitcoin miners paying themselves.** A Bitcoin miner can include its own transaction with any fee, because the fee returns to it in its own coinbase. Uncapped, this would mint unlimited QLM at no cost. The cap in section 4 limits a claim to the going rate for the space used, so a miner padding a full block gives up about what it mints in other people's fees. In a block that is not full, it gives up nothing. The leak is at most the reference rate times the empty space, and smaller when Qualm is busy, because a claim then returns less than a pang per satoshi: 0.02 QLM for an empty block at 2 sat/vB, under 3 QLM a day if every block were empty. We have bounded this. We have not removed it, and section 8 explains why it cannot be removed. *The attacker is a Bitcoin mining pool. Pools already decide which transactions are mined, and several sell priority outside the public fee market. Paying themselves a fee is already possible. It simply earns nothing yet.*

**Censorship.** Producers profit from leaving fee-paying transactions out. Inclusion lists (section 5) stop a single producer. A cartel with more than a third of stake can still stall finality, as in any proof-of-stake system. We did not fix this. *The attacker is a large staking provider. On Ethereum, a large share of blocks has at times been built to exclude transactions touching sanctioned addresses; inclusion lists were proposed because of it.*

**The first validator.** At genesis there is no stake and no appointed producer, so the first claimant after the anchor makes the first block and is, for a time, the only validator. They cannot exclude anyone's in-transaction claim, because a chain that omits one is invalid. Everything else they can leave out: after-the-fact claims, payments, and the stake and joins of anyone who would become a second validator. Nothing in the protocol stops them from doing this for as long as they like. Everyone else can still claim, but only onto a chain one person runs. If the first claimant never makes a block, Qualm never starts. *The attacker is whoever arrives first. Every new chain has one. In Bitcoin's first year, most blocks were mined by a single person.*

**Deep Bitcoin reorganisations.** QLM minted against a transaction that later leaves Bitcoin's chain is not reversed. Claims wait 100 confirmations. A deeper reorganisation would be a larger problem for Bitcoin than for Qualm. *The attacker is anyone with most of Bitcoin's hashrate. A handful of mining pools already produce most of Bitcoin's blocks.*

**Forged Merkle proofs.** Bitcoin's Merkle tree cannot distinguish a 64-byte transaction from an inner node ([CVE-2017-12842](https://nvd.nist.gov/vuln/detail/CVE-2017-12842)). Claims for 64-byte transactions are rejected, and each proof's depth is checked against the block's coinbase proof. *The attacker is anyone lying to a light client. Bitcoin's own light clients face the same weakness; the consensus change that would close it has been proposed and not activated.*

**Validators suppressing activity.** Validators earn the most when nobody transacts, and adaptive decay pays them more the longer it lasts. They can lobby, campaign and argue for higher minimum fees. Nothing in the protocol prevents this. It is the conflict described in section 5, and it is visible. *The attacker is the institution that runs the money. Central banks already slow economies on purpose, by raising interest rates, under a mandate. Qualm's validators would have no mandate, only a balance.*

**Quantum computers.** Qualm uses BIP-340 Schnorr signatures, as Bitcoin does, and inherits Bitcoin's quantum exposure along with its fees. *The attacker is whoever first builds a capable quantum computer. None is known to exist. Bitcoin's earliest outputs, including the coins attributed to Satoshi Nakamoto, already publish the public keys it would need.*

## 7. Parameters and the name

Every parameter is fixed at genesis and changes only by hard fork. There is no governance.

| Parameter | Value |
| --- | --- |
| Ticker | QLM |
| Smallest unit | 1 pang = 10⁻⁸ QLM |
| Block interval | 60 seconds |
| Decay | Adaptive, 0.05% to 0.23% per week of age, set weekly from fees (section 2); starts at 0.23% |
| Most a queue can receive | Spenders: nine tenths of the fee paid, each pang of fee counting as three. Bitcoin claimants: 1 pang per satoshi. Validators: none |
| Fees | Destroyed |
| Validator income | What claimants and spenders leave in the pot, shared by stake decay |
| Issuance | 1 pang per satoshi of Bitcoin base-layer fee, claimed, in Bitcoin blocks after the anchor block, whose height and hash are committed in genesis. The anchor is the first Bitcoin block whose median time past is at or after 00:00 UTC, 14 December 2026 |
| Claim depth | 100 Bitcoin blocks |
| Claim cap | Virtual size × median of block median fee rates over 2,016 Bitcoin blocks |
| Founder | None. No founder's share, no founder key, no appointed producer |
| Signatures | BIP-340 Schnorr |
| Consensus | BFT proof of stake with fork-choice enforced inclusion lists |

**The name.** A scruple, from the Latin *scrupulus*, a small sharp stone, is the hesitation before you do something. A qualm is the sick feeling after. Scruple asks the market to hesitate. Qualm assumes it did not. A scruple was also an apothecaries' weight of twenty grains, and Scruple is reckoned in grains. A qualm comes in pangs.

**The purpose.** Every money has someone it serves at the expense of its users. Qualm does not claim to be the exception. It claims only to say who, by how much, and in which block.

## 8. The flaw we inherited

One flaw in Qualm could not be fixed, because it is not Qualm's. Section 6 lists it first, as an attack by Bitcoin's mining pools. It is better described as a measurement.

Qualm cannot tell a miner's fee from anyone else's, because Bitcoin cannot. A fee is the amount by which a transaction's inputs exceed its outputs. When a miner includes its own transaction, the fee leaves its wallet and returns in its own coinbase, in the same block. Nothing on the chain distinguishes this from a fee that was paid.

Once the subsidy ends, Bitcoin's security is meant to be paid for by fees. The fee market is the number that is supposed to show the world paying for it. In any block that is not full, that number can be written, at no cost, by the people it is supposed to pay. Today there is little reason to write it: the subsidy is worth far more than any fee, and a fee paid to oneself buys nothing. The flaw is hidden by the subsidy, and the subsidy halves every four years.

Qualm gives the reason. Its cap holds the leak to the reference fee rate times the empty space: 0.02 QLM for an empty block at 2 sat/vB, and under 3 QLM a day if every block were empty. That is small. It is not zero, and no rule that reads only Bitcoin's chain can make it zero without also refusing to pay honest users in the same blocks.

Qualm did not create this flaw. It built a meter, and the flaw shows on the gauge. Every QLM claimed from a half-empty block is a fee that may have been paid by the person who received it. The explorer counts them.

*Make greed legible.*

qualm.money

## Sources

- John Maynard Keynes, [*The General Theory of Employment, Interest and Money*, ch. 23](https://userpage.fu-berlin.de/~roehrigw/keynes/engl.htm) (1936)
- [Demurrage (currency)](<https://en.wikipedia.org/wiki/Demurrage_(currency)>), Wikipedia: Freicoin launch and rate, Wörgl dates
- [Freicoin](https://en.bitcoin.it/wiki/Freicoin), Bitcoin Wiki: demurrage paid to miners, foundation distribution
- [EIP-7805: Fork-choice enforced Inclusion Lists](https://eips.ethereum.org/EIPS/eip-7805) (draft)
- [The story of Satoshi's first ever Bitcoin transaction](https://cryptoglobe.com/latest/2021/01/the-story-of-satoshis-first-ever-bitcoin-transaction), CryptoGlobe: block 170, zero fee

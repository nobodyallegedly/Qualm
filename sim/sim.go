// Package sim runs a year of Qualm in a browser, with no node and no chain.
//
// It does not model Qualm's rules; it calls them. Decay uses package decay
// (λ, the index, the exponential, the weekly rate update); the pot is divided
// by chain.ClaimPaid, chain.Rebate and chain.ValidatorPaid, the functions a
// validator's Build uses; a claim on one input of a Bitcoin transaction is
// chain.InputShare of btc.Cap. What it adds is the traffic: how much Bitcoin
// pays in fees, how much of that is claimed, how much Qualm users pay to
// move their qualms, and how much is staked.
//
// A day is computed as one block that carries the whole day's traffic and
// the whole day's decay (the index advances by 1,440 blocks' λ at once). The
// queues are proportional, so a day of identical blocks divides the same
// way, less rounding. The decay rate is re-measured every seventh day, at
// block 10,080 and its multiples, over the last four weeks, as on chain.
package sim

import (
	"errors"
	"math/big"

	"github.com/nobodyallegedly/qualm/btc"
	"github.com/nobodyallegedly/qualm/chain"
	"github.com/nobodyallegedly/qualm/decay"
	"github.com/nobodyallegedly/qualm/qlm"
)

// BlocksPerDay is a day of 60-second blocks.
const BlocksPerDay = 1440

// Params describe the economy to simulate.
type Params struct {
	Days int `json:"days"`
	// BTCFeesPerDay is what Bitcoin pays in fees each day, in sats, unless
	// BTCFeesByDay gives each day's figure.
	BTCFeesPerDay int64   `json:"btc_fees_per_day"`
	BTCFeesByDay  []int64 `json:"btc_fees_by_day,omitempty"`
	// ClaimedPPM is the share of Bitcoin's fees that someone claims.
	ClaimedPPM int64 `json:"claimed_ppm"`
	// UsePPM is what Qualm users pay in fees in a year, in ppm of supply,
	// unless UseByDay gives each day's figure.
	UsePPM   int64   `json:"use_ppm"`
	UseByDay []int64 `json:"use_by_day,omitempty"`
	// StakePPM is the share of all qualms held as stake.
	StakePPM int64 `json:"stake_ppm"`
	// Txs are one person's Bitcoin transactions, claimed after the fact.
	Txs []Tx `json:"txs,omitempty"`
}

// Tx is one Bitcoin transaction the person paid towards.
type Tx struct {
	Day   int    `json:"day"`
	Txid  string `json:"txid"`
	Fee   int64  `json:"fee"`
	VSize int64  `json:"vsize"`
	// RefRate is the going rate when it was mined, in sat/kvB; 0 if unknown,
	// in which case the fee is not capped.
	RefRate int64 `json:"ref_rate"`
	// Inputs are the values of the inputs the person spent; TotalIn is the
	// value of all of the transaction's inputs.
	Inputs  []int64 `json:"inputs"`
	TotalIn int64   `json:"total_in"`
}

// Day is one day of the network, in pangs.
type Day struct {
	Supply     qlm.Amount `json:"supply"`
	Staked     qlm.Amount `json:"staked"`
	Decayed    qlm.Amount `json:"decayed"` // the decay part of the pot, D
	Minted     qlm.Amount `json:"minted"`  // M
	Fees       qlm.Amount `json:"fees"`    // F, destroyed
	StakeDecay qlm.Amount `json:"stake_decay"`
	ClaimsPaid qlm.Amount `json:"claims_paid"`
	Rebates    qlm.Amount `json:"rebates"`
	Validators qlm.Amount `json:"validators"`
	Destroyed  qlm.Amount `json:"destroyed"`
	Carry      qlm.Amount `json:"carry"`
	DecayPPM   uint32     `json:"decay_ppm"` // the weekly rate applied this day
	Use        uint64     `json:"use"`       // measured use, on update days
	// Held is what the person's claims are worth if never moved; Spent is
	// what they were worth, in total, when each was spent on arrival.
	Held  qlm.Amount `json:"held"`
	Spent qlm.Amount `json:"spent"`
}

// Claim is what one of the person's transactions became.
type Claim struct {
	Txid    string     `json:"txid"`
	Day     int        `json:"day"`
	Fee     int64      `json:"fee"`      // the whole Bitcoin fee
	Share   qlm.Amount `json:"share"`    // the pangs claimed: their inputs' share, capped
	Capped  bool       `json:"capped"`   // the cap cut the fee
	Paid    qlm.Amount `json:"paid"`     // what the pot paid that day
	HeldNow qlm.Amount `json:"held_now"` // what it is worth at the end, unmoved
}

// Result is the simulated year.
type Result struct {
	Days   []Day   `json:"days"`
	Claims []Claim `json:"claims"`
}

// Run simulates p.Days days from genesis, when no qualm exists.
func Run(p Params) (*Result, error) {
	if p.Days <= 0 || p.Days > 3653 {
		return nil, errors.New("days must be between 1 and 3,653")
	}
	if len(p.BTCFeesByDay) > 0 && len(p.BTCFeesByDay) < p.Days {
		return nil, errors.New("fewer days of Bitcoin fees than days")
	}
	if len(p.UseByDay) > 0 && len(p.UseByDay) < p.Days {
		return nil, errors.New("fewer days of Qualm use than days")
	}
	for _, x := range append([]int64{p.ClaimedPPM, p.UsePPM, p.StakePPM}, p.UseByDay...) {
		if x < 0 || x > decay.PPM {
			return nil, errors.New("shares are in ppm, from 0 to 1,000,000")
		}
	}
	rule := decay.DefaultRule()
	ppm := rule.CeilingPPM
	lambda := decay.Lambda(ppm)
	var d decay.Index

	type cohort struct {
		v0 qlm.Amount
		d0 decay.Index
		i  int
	}
	var held []cohort
	byDay := map[int][]int{}
	claims := make([]Claim, len(p.Txs))
	for i, t := range p.Txs {
		if t.Day < 0 || t.Day >= p.Days {
			return nil, errors.New("a transaction falls outside the simulated days")
		}
		if t.TotalIn <= 0 || t.VSize <= 0 || t.Fee < 0 {
			return nil, errors.New("a transaction has no inputs, size or fee")
		}
		c := Claim{Txid: t.Txid, Day: t.Day, Fee: t.Fee}
		capped := qlm.Amount(t.Fee)
		if t.RefRate > 0 {
			capped = min(capped, qlm.Amount(btc.Cap(t.VSize, t.RefRate)))
		}
		c.Capped = capped < qlm.Amount(t.Fee)
		for _, in := range t.Inputs {
			c.Share += chain.InputShare(qlm.Amount(t.Fee), capped, qlm.Amount(in), qlm.Amount(t.TotalIn))
		}
		claims[i] = c
		byDay[t.Day] = append(byDay[t.Day], i)
	}

	var outs, supply, carry, spent qlm.Amount
	var weekNet qlm.Amount
	var past [3]qlm.Amount
	days := make([]Day, p.Days)
	for i := range days {
		h := int64(i+1) * BlocksPerDay
		next := d.AddN(lambda, BlocksPerDay)

		// 1. Decay: every output loses the day's share; staked ones too.
		staked := mulDiv(outs, qlm.Amount(p.StakePPM), decay.PPM)
		after := decay.Value(outs, d, next)
		V := staked - decay.Value(staked, d, next)
		pot := outs - after + carry
		outs = after

		// 2. Qualm fees, destroyed.
		use := p.UsePPM
		if len(p.UseByDay) > 0 {
			use = p.UseByDay[i]
		}
		F := mulDiv(supply, qlm.Amount(use*BlocksPerDay), decay.PPM*decay.BlocksPerYear)
		F = min(F, outs)
		outs -= F

		// 3. Claims against Bitcoin fees: everyone's, and the person's.
		fees := p.BTCFeesPerDay
		if len(p.BTCFeesByDay) > 0 {
			fees = p.BTCFeesByDay[i]
		}
		network := mulDiv(qlm.Amount(fees), qlm.Amount(p.ClaimedPPM), decay.PPM)
		M := network
		for _, j := range byDay[i] {
			M += claims[j].Share
		}

		// 4. One tap, three queues.
		P := pot + M
		asked := []qlm.Amount{network}
		for _, j := range byDay[i] {
			asked = append(asked, claims[j].Share)
		}
		div := chain.Divide(P, asked, []qlm.Amount{F}, V)
		paid, rebates := div.Paid[0], div.Rebates[0]
		validators, destroyed := div.Validators, div.Destroyed
		for n, j := range byDay[i] {
			c := &claims[j]
			c.Paid = div.Paid[n+1]
			paid += c.Paid
			spent += c.Paid
			held = append(held, cohort{c.Paid, next, j})
		}
		carry = P - paid - rebates - validators - destroyed
		if carry < 0 {
			return nil, errors.New("queues paid more than the pot")
		}
		outs += paid + rebates + validators
		supply = supply - F + M - destroyed
		if outs+carry != supply {
			return nil, errors.New("the ledger does not balance")
		}

		// 5. Once a week, the rate.
		day := Day{Supply: supply, Staked: mulDiv(outs, qlm.Amount(p.StakePPM), decay.PPM),
			Decayed: pot, Minted: M, Fees: F, StakeDecay: V, ClaimsPaid: paid, Rebates: rebates,
			Validators: validators, Destroyed: destroyed, Carry: carry, DecayPPM: ppm, Spent: spent}
		weekNet += F - rebates
		if h%decay.BlocksPerWeek == 0 {
			span := min(int64(decay.Window), h)
			use := decay.Use(weekNet+past[0]+past[1]+past[2], supply, span)
			past = [3]qlm.Amount{weekNet, past[0], past[1]}
			weekNet = 0
			day.Use = use
			ppm = rule.Next(ppm, use)
			lambda = decay.Lambda(ppm)
		}
		d = next
		for _, c := range held {
			day.Held += decay.Value(c.v0, c.d0, d)
		}
		days[i] = day
	}
	for _, c := range held {
		claims[c.i].HeldNow = decay.Value(c.v0, c.d0, d)
	}
	return &Result{Days: days, Claims: claims}, nil
}

func mulDiv(a, b, c qlm.Amount) qlm.Amount {
	if c == 0 {
		return 0
	}
	r := new(big.Int).Mul(big.NewInt(int64(a)), big.NewInt(int64(b)))
	return qlm.Amount(r.Quo(r, big.NewInt(int64(c))).Int64())
}

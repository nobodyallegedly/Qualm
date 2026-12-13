package chain

import "github.com/nobodyallegedly/qualm/qlm"

// The three queues' shares of a block's pot, as Build pays them. P is the
// pot (decay plus pangs claimed) and W what the queues asked for in total:
// pangs claimed + FeeWeight × Qualm fees + validators' stake decay. Each is
// exported so the site's simulator divides pots with the same arithmetic.
//
// Claimants are given their proportional share, m · min(W, P) / W, and keep
// all of it (at most a pang per pang). A spender's fee asks FeeWeight times
// its size, so it is due 3f · min(W, P) / W, and keeps at most nine tenths of
// its fee; whatever that ceiling cuts off is destroyed, not passed on. A
// pang spent on Qualm therefore counts three times a satoshi spent on
// Bitcoin: as Qualm is used, a Bitcoin claim falls below what a spender gets
// back. Validators take what remains after both shares, with no ceiling:
// everyone's leftover decay when Qualm is idle (P > W), and V · P / W, less
// than they lost, when it is busy.

// FeeWeight is how many pangs of the pot a pang of Qualm fee asks for.
const FeeWeight = 3

// RebateCeiling is the most a spender gets back, in tenths of its fee.
const RebateCeiling = 9

// Share is a queue member's proportional share of the pot for asking x.
func Share(x, P, W qlm.Amount) qlm.Amount { return mulDiv(x, min(W, P), W) }

// ClaimPaid is what a Bitcoin claim of m pangs receives: its share.
func ClaimPaid(m, P, W qlm.Amount) qlm.Amount { return Share(m, P, W) }

// Due is what a Qualm fee f is due from the pot: the share of FeeWeight × f.
func Due(f, P, W qlm.Amount) qlm.Amount { return Share(FeeWeight*f, P, W) }

// Rebate is what a Qualm fee f earns back: its due, at most nine tenths of
// the fee, rounded down, so a spender always loses. Due − Rebate is destroyed.
func Rebate(f, P, W qlm.Amount) qlm.Amount {
	return min(Due(f, P, W), mulDiv(f, RebateCeiling, 10))
}

// ValidatorPaid is a validator's part of G, what the pot holds after the
// claimants' and spenders' shares, in proportion to v, what its own stake
// lost, out of V, what all stake lost.
func ValidatorPaid(G, v, V qlm.Amount) qlm.Amount { return mulDiv(G, v, V) }

// InputShare is what an after-the-fact claim on one input mints: the fee,
// capped at the transaction's size times the going rate, divided pro rata
// by input value.
func InputShare(fee, capped, inputValue, totalIn qlm.Amount) qlm.Amount {
	return mulDiv(min(fee, capped), inputValue, totalIn)
}

// Division is how one block's pot is divided.
type Division struct {
	Paid    []qlm.Amount // to each claim
	Rebates []qlm.Amount // to each fee
	// Validators is G, the validators' queue, to be split by stake decay.
	Validators qlm.Amount
	// Destroyed is the spenders' shares above half their fee; G too when
	// nothing is staked; the whole pot when nobody asked for any of it.
	Destroyed qlm.Amount
}

// Divide divides a pot of P among claims of m pangs each, Qualm fees f and
// validators whose stake lost V in all.
func Divide(P qlm.Amount, claims, fees []qlm.Amount, V qlm.Amount) Division {
	var d Division
	W := V
	for _, m := range claims {
		W += m
	}
	for _, f := range fees {
		W += FeeWeight * f
	}
	d.Paid = make([]qlm.Amount, len(claims))
	d.Rebates = make([]qlm.Amount, len(fees))
	if W == 0 {
		d.Destroyed = P
		return d
	}
	G := P
	for i, m := range claims {
		d.Paid[i] = ClaimPaid(m, P, W)
		G -= d.Paid[i]
	}
	for i, f := range fees {
		s := Due(f, P, W)
		d.Rebates[i] = Rebate(f, P, W)
		d.Destroyed += s - d.Rebates[i]
		G -= s
	}
	if V == 0 {
		d.Destroyed += G
	} else {
		d.Validators = G
	}
	return d
}

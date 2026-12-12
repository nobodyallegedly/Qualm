#!/usr/bin/env python3
"""Check decay-from-origin vectors against 80-digit decimal arithmetic.

Independent of the Go code. For each vector it recomputes the ceiling λ, the
number of 60-second intervals from the fee's median time past to genesis,
the decay owed, and floor(nominal · e^-owed), and compares. Run:

    python3 chain/testdata/check_origin.py chain/testdata/origin_vectors.json
"""
import json
import sys
from decimal import Decimal, getcontext, ROUND_FLOOR

getcontext().prec = 80
W = 10080
Q64 = Decimal(2) ** 64


def main(path):
    for v in json.load(open(path)):
        d = Decimal(v["ceiling_ppm"]) / Decimal(1_000_000)
        exact_lambda = -(Decimal(1) - d).ln() / W * Q64
        lam = int(v["lambda_q64"])
        assert 0 <= exact_lambda - lam < 2, ("lambda", v["label"])
        pre = max(0, (v["genesis_time"] - v["mtp"]) // 60)
        assert pre == v["pre_blocks"], ("intervals", v["label"], pre)
        # Owed: the claim block's own decay (claim_height blocks since
        # genesis, at the ceiling here) plus the intervals before genesis.
        owed = lam * (pre + v["claim_height"])
        assert owed == int(v["owed_q64"]), ("owed", v["label"])
        value = (Decimal(v["nominal"]) * (-(Decimal(owed) / Q64)).exp()).to_integral_value(ROUND_FLOOR)
        assert int(value) == v["value"], ("value", v["label"], int(value), v["value"])
        years = (v["genesis_time"] - v["mtp"]) / (365.25 * 86400)
        print(f"{v['label']:>26}: {years:5.2f} years before genesis, "
              f"{v['nominal']} nominal -> {v['value']} arrive ({100 * v['value'] / v['nominal']:.2f}%)")
    print("all origin vectors exact")


if __name__ == "__main__":
    main(sys.argv[1] if len(sys.argv) > 1 else "chain/testdata/origin_vectors.json")

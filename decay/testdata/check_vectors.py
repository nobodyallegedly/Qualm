#!/usr/bin/env python3
"""Check decay test vectors against 80-digit decimal arithmetic.

This is independent of the Go code: it recomputes -ln(1 - d) / W, e^-x and
floor(v0 * e^-(n * lambda)) with Python's decimal module and reports how far
the consensus integer routines are from the exact values. Run:

    python3 decay/testdata/check_vectors.py decay/testdata/vectors.json
"""
import json
import sys
from decimal import Decimal, getcontext, ROUND_FLOOR

getcontext().prec = 80
W = 10080
Q64 = Decimal(2) ** 64
Q128 = Decimal(2) ** 128


def main(path):
    v = json.load(open(path))
    lam = {}
    worst = 0
    for c in v["lambda"]:
        d = Decimal(c["ppm"]) / Decimal(1_000_000)
        exact = -(Decimal(1) - d).ln() / W * Q64
        got = Decimal(c["lambda_q64"])
        err = exact - got  # rounded down, so 0 <= err < 1 ulp (plus series error)
        assert Decimal(0) <= err < Decimal(2), (c, err)
        worst = max(worst, err)
        lam[c["ppm"]] = int(c["lambda_q64"])
    print(f"lambda: {len(v['lambda'])} vectors, at most {worst:.3f} ulp (2^-64 nats) below exact")

    worst = 0
    for c in v["exp_neg"]:
        x = Decimal(c["x_q64"]) / Q64
        exact = (-x).exp() * Q128
        got = Decimal(c["e_q128"])
        if x >= 64:
            # By rule e^-x is 0 from 64 nats: v0 * e^-64 < 2^63 * 1.6e-28 < 1 pang.
            assert got == 0, c
            continue
        # Absolute error in units of 2^-128. A value is v0 * e / 2^128 with
        # v0 < 2^63, so 64 ulps is under 1e-17 of a pang.
        ulps = abs(exact - got)
        assert ulps < 64, (c, ulps)
        worst = max(worst, ulps)
    print(f"exp_neg: {len(v['exp_neg'])} vectors, at most {worst:.2f} ulp (2^-128) from exact")

    for c in v["value_after_blocks"]:
        x = Decimal(c["blocks"]) * Decimal(lam[c["ppm"]]) / Q64
        exact = (Decimal(c["v0"]) * (-x).exp()).to_integral_value(rounding=ROUND_FLOOR)
        assert abs(exact - c["value"]) <= 1, (c, exact)
        if exact != c["value"]:
            print(f"  value {c}: exact floor is {exact} (truncation differs by one pang)")
    print(f"value: {len(v['value_after_blocks'])} vectors, within one pang of exact")


if __name__ == "__main__":
    main(sys.argv[1] if len(sys.argv) > 1 else "vectors.json")

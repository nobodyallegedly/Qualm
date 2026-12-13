// Reading Bitcoin from a public Esplora service (mempool.space by default),
// in the browser. Nothing is sent anywhere else, and nothing is kept.

const BASE = (localStorage.getItem("qualm.esplora") || "https://mempool.space").replace(/\/$/, "");
const MAX_PAGES = 40; // 25 transactions a page: the most recent 1,000

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

async function get(path) {
  for (let attempt = 0; ; attempt++) {
    let r;
    try {
      r = await fetch(BASE + path);
    } catch {
      throw new Error("mempool.space did not answer. Try again in a minute.");
    }
    if (r.status === 429 && attempt < 3) { await sleep(1500 * (attempt + 1)); continue; }
    if (r.status === 400) throw new Error("mempool.space does not recognise that as a Bitcoin address.");
    if (!r.ok) throw new Error(`mempool.space answered ${r.status}.`);
    return r.json();
  }
}

// addressYear returns the address's confirmed transactions mined at or after
// `since` (unix seconds), newest first, and whether the page limit cut it short.
export async function addressYear(address, since, progress) {
  const base = `/api/address/${encodeURIComponent(address)}/txs/chain`;
  const txs = [];
  let last = "", truncated = false;
  for (let page = 0; ; page++) {
    if (page === MAX_PAGES) { truncated = true; break; }
    const batch = await get(last ? `${base}/${last}` : base);
    if (!Array.isArray(batch) || batch.length === 0) break;
    let older = false;
    for (const tx of batch) {
      const t = tx.status?.block_time;
      if (!t) continue;
      if (t < since) { older = true; break; }
      txs.push(tx);
    }
    progress?.(txs.length);
    if (older || batch.length < 25) break;
    last = batch[batch.length - 1].txid;
    await sleep(250);
  }
  return { txs, truncated };
}

// What the address paid towards each transaction: the transaction's fee, its
// size, and the values of the inputs the address spent.
export function paidBy(address, tx) {
  const vin = tx.vin || [];
  if (vin.some((i) => i.is_coinbase)) return null;
  const totalIn = vin.reduce((a, i) => a + (i.prevout?.value || 0), 0);
  const mine = vin.filter((i) => i.prevout?.scriptpubkey_address === address).map((i) => i.prevout.value);
  if (!mine.length || !totalIn) return null;
  return {
    txid: tx.txid,
    time: tx.status.block_time,
    fee: tx.fee || 0,
    vsize: Math.ceil((tx.weight || 4 * (tx.size || 1)) / 4),
    inputs: mine,
    totalIn,
  };
}

// The going rate when a block was mined. On chain it is the lower median of
// the median fee rates of the 2,016 blocks before. Here it is estimated from
// mempool.space's year of block fee-rate medians: the lower median of the
// points in the preceding 14 days. mempool.space rounds each median to a
// whole sat/vB, which at one or two sat/vB is most of the number, so there
// the window's mean is used instead. In sat/kvB, rounded down.
export async function referenceRates() {
  const pts = (await get("/api/v1/mining/blocks/fee-rates/1y"))
    .map((p) => ({ t: p.timestamp, r: p.avgFee_50 }))
    .filter((p) => p.t && p.r >= 0)
    .sort((a, b) => a.t - b.t);
  return (t) => {
    const w = pts.filter((p) => p.t < t && p.t >= t - 14 * 86400).map((p) => p.r).sort((a, b) => a - b);
    if (!w.length) return 0;
    const median = w[Math.floor((w.length - 1) / 2)];
    const rate = median >= 3 ? median : w.reduce((a, b) => a + b, 0) / w.length;
    return Math.floor(rate * 1000);
  };
}

// Bitcoin's fees for each of `days` days from `start`, in sats, from
// mempool.space's year of average fees per block, at 144 blocks a day.
export async function dailyFees(start, days) {
  const pts = (await get("/api/v1/mining/blocks/fees/1y"))
    .filter((p) => p.timestamp && p.avgFees >= 0)
    .sort((a, b) => a.timestamp - b.timestamp);
  if (!pts.length) throw new Error("mempool.space returned no fee history.");
  const out = [];
  let j = 0;
  for (let i = 0; i < days; i++) {
    const mid = start + i * 86400 + 43200;
    while (j < pts.length - 1 && pts[j + 1].timestamp <= mid) j++;
    const a = pts[j], b = pts[Math.min(j + 1, pts.length - 1)];
    let v = a.avgFees;
    if (b.timestamp > a.timestamp && mid > a.timestamp) {
      const k = Math.min(1, (mid - a.timestamp) / (b.timestamp - a.timestamp));
      v = a.avgFees + (b.avgFees - a.avgFees) * k;
    }
    out.push(Math.round(v * 144));
  }
  return out;
}

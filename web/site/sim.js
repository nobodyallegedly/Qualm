// qualm.money: a year of Qualm, simulated in the browser. The arithmetic is
// the validator's own (package sim, which calls the node's decay and queue
// functions), compiled to WebAssembly as qualm.wasm; this file only gathers
// the inputs and draws the result.

import { lineChart, stackedWeeks, signedWeeks, dayLabel } from "./chart.js";
import { addressYear, paidBy, referenceRates, dailyFees } from "./bitcoin.js";

const PANGS = 100_000_000;
const DAYS = 365;
const $ = (id) => document.getElementById(id);

// The simulated year is the past year: it begins at midnight UTC, 365 days ago.
const today = Math.floor(Date.now() / 86_400_000) * 86400;
const START = today - DAYS * 86400;

// ---------- formatting ----------

const group = (s) => s.replace(/\B(?=(\d{3})+(?!\d))/g, ",");
function qlm(p, digits) {
  const neg = p < 0;
  const v = Math.abs(p) / PANGS;
  if (digits === undefined) digits = v >= 1000 ? 0 : v >= 10 ? 2 : v >= 0.01 ? 4 : 8;
  const [w, f] = v.toFixed(digits).split(".");
  return (neg ? "−" : "") + group(w) + (f ? "." + f : "");
}
const sats = (n) => group(String(Math.round(n)));
// Small amounts read better in pangs, the hundred-millionth of a qualm.
const amount = (p, small) => (small ? `${sats(p)} ${Math.round(p) === 1 ? "pang" : "pangs"}` : `${qlm(p)} QLM`);
const btc = (s) => (s / PANGS).toLocaleString("en", { maximumFractionDigits: s >= 10 * PANGS ? 0 : 2 });
const pct = (x, d = 1) => (x < 0 ? "−" : "") + Math.abs(x * 100).toFixed(d) + "%";
const ratePct = (ppm) => (ppm / 10_000).toFixed(2) + "%";
const shortDate = (i) => new Date((START + i * 86400) * 1000).toLocaleDateString(undefined, { day: "numeric", month: "short", timeZone: "UTC" });
const esc = (s) => String(s).replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" })[c]);

// ---------- the engine ----------

function loadEngine() {
  return new Promise((resolve, reject) => {
    const s = document.createElement("script");
    s.src = "wasm_exec.js";
    s.onerror = () => reject(new Error("The validator's code did not load."));
    s.onload = async () => {
      try {
        window.qualmReady = () => resolve(window.qualm);
        const go = new window.Go();
        let res;
        try {
          res = await WebAssembly.instantiateStreaming(fetch("qualm.wasm"), go.importObject);
        } catch {
          // A server that does not label .wasm as application/wasm.
          const bytes = await (await fetch("qualm.wasm")).arrayBuffer();
          res = await WebAssembly.instantiate(bytes, go.importObject);
        }
        go.run(res.instance);
      } catch (e) {
        reject(e);
      }
    };
    document.head.appendChild(s);
  });
}

// ---------- state ----------

const state = { engine: null, realFees: null, mine: null, result: null, upto: DAYS - 1, playing: false, decade: null, decadeKey: "" };

// The ten-year view: Qualm catches on, its users' fees rising steadily from
// nothing to TOP_USE of all qualms a year, whatever the slider says.
const YEARS = 10, DECADE = YEARS * 365, TOP_USE = 40;

const btcPerDay = () => 0.5 * Math.pow(100, $("btc").value / 100); // 0.5 to 50 BTC, log scale

function params() {
  const p = {
    days: DAYS,
    btc_fees_per_day: Math.round(btcPerDay() * PANGS),
    claimed_ppm: Math.round($("claimed").value * 10_000),
    use_ppm: Math.round($("use").value * 10_000),
    stake_ppm: Math.round($("stake").value * 10_000),
  };
  if ($("btc-real").checked && state.realFees) p.btc_fees_by_day = state.realFees;
  if (state.mine) p.txs = state.mine.txs;
  return p;
}

function labels() {
  const real = $("btc-real").checked && state.realFees;
  $("btc").disabled = !!real;
  $("btc-out").textContent = real
    ? `${btc(state.realFees.reduce((a, b) => a + b, 0) / DAYS * 1)} BTC a day on average`
    : `${btc(btcPerDay() * PANGS)} BTC a day`;
  $("claimed-out").textContent = pct($("claimed").value / 100, 0);
  const u = Number($("use").value);
  $("use-out").textContent = u === 0 ? "0%: nobody pays to use it" : pct(u / 100, 1) + " a year";
  $("stake-out").textContent = pct($("stake").value / 100, 0);
  for (const b of document.querySelectorAll("[data-use]")) b.setAttribute("aria-pressed", String(Number(b.dataset.use) === u));
}

function run() {
  labels();
  if (!state.engine) return;
  const out = JSON.parse(state.engine.simulate(JSON.stringify(params())));
  if (out.error) {
    $("engine-status").textContent = out.error;
    return;
  }
  state.result = out;
  runDecade();
  draw();
}

// runDecade simulates ten years with the same Bitcoin fees, claims and
// stake, and Qualm use growing from nothing to TOP_USE, and keeps, week by
// week, what a claimed satoshi was paid and what a spent pang got back.
function runDecade() {
  const p = params();
  const fees = p.btc_fees_by_day ? Math.round(p.btc_fees_by_day.slice(0, DAYS).reduce((a, b) => a + b, 0) / DAYS) : p.btc_fees_per_day;
  const key = [fees, p.claimed_ppm, p.stake_ppm].join();
  if (key === state.decadeKey) return;
  const use = Array.from({ length: DECADE }, (_, i) => Math.round((TOP_USE * 10_000 * i) / (DECADE - 1)));
  const out = JSON.parse(state.engine.simulate(JSON.stringify({ days: DECADE, btc_fees_per_day: fees, claimed_ppm: p.claimed_ppm, stake_ppm: p.stake_ppm, use_by_day: use })));
  if (out.error) return;
  const sat = [], pang = [], useW = [];
  for (const w of weeks(out.days)) {
    const minted = w.sum("minted"), spent = w.sum("fees");
    sat.push(minted > 0 ? w.sum("claims_paid") / minted : null);
    pang.push(spent > 0 ? w.sum("rebates") / spent : null);
    useW.push(use[w.first] / 10_000);
  }
  const cross = sat.findIndex((v, i) => v != null && pang[i] != null && v < pang[i]);
  state.decade = { sat, pang, use: useW, cross };
  state.decadeKey = key;
}

function drawDecade() {
  const d = state.decade;
  if (!d) return;
  const n = d.sat.length;
  const xTicks = [];
  // A tick where each year begins, after the first.
  for (let y = 2; y <= YEARS; y++) {
    const i = Math.round(((y - 1) * 365) / 7);
    if (y % 2 === 0 || $("ch-decade").clientWidth > 560) xTicks.push({ i, label: `Year ${y}` });
  }
  const yearOf = (i) => `Year ${Math.floor((i * 7) / 365) + 1}, week ${Math.floor(((i * 7) % 365) / 7) + 1}`;
  lineChart($("ch-decade"), {
    series: [
      { label: "A satoshi of Bitcoin fee, claimed", values: d.sat, cls: "line-ink" },
      { label: "A pang of Qualm fee, spent", values: d.pang, cls: "line-spend" },
    ],
    days: n, upto: n - 1, yMin: 0, yMax: 1, ticks: 4, height: 240, xTicks,
    tipTitle: (i) => `${yearOf(i)}: Qualm use ${pct(d.use[i] / 100, 1)} a year`,
    marks: d.cross > 0 ? [{ i: d.cross, label: "Spending qualms now pays better" }] : [],
    label: "Over ten years of growing use: pangs paid for each satoshi of Bitcoin fee claimed, and pangs returned for each pang of Qualm fee paid",
    yFormat: (v) => v.toFixed(2), tipFormat: (v) => `${v.toFixed(2)} pang back`,
  });
  const c = d.cross;
  $("decade-note").innerHTML = c > 0
    ? `In <strong>${esc(yearOf(c).toLowerCase())}</strong>, when Qualm's users pay <span class="num">${pct(d.use[c] / 100, 1)}</span> of all qualms a year in fees, a pang spent on Qualm starts to return more than a satoshi spent on Bitcoin. By year ten a claimed satoshi pays <span class="num">${d.sat[n - 1].toFixed(2)}</span> of a pang. The rational holder leaves bitcoin for qualms, and spends them.`
    : "With these settings a claimed satoshi still pays more than a spent pang after ten years.";
}

// ---------- drawing ----------

function weeks(days) {
  const out = [];
  for (let w = 0; (w + 1) * 7 <= days.length; w++) {
    const span = days.slice(w * 7, w * 7 + 7);
    const sum = (k) => span.reduce((a, d) => a + d[k], 0);
    out.push({ first: w * 7, last: w * 7 + span.length - 1, sum });
  }
  return out;
}

function draw() {
  const r = state.result;
  if (!r) return;
  const days = r.days;
  const upto = state.upto;
  const d = days[upto];

  let minted = 0, decayed = 0, fees = 0, destroyed = 0, paid = 0, lost = 0, stakeSum = 0;
  const mintedAll = [], supply = [], rate = [];
  days.forEach((x, i) => {
    minted += x.minted;
    mintedAll.push(minted / PANGS);
    supply.push(x.supply / PANGS);
    rate.push(x.decay_ppm / 10_000);
    if (i <= upto) {
      decayed += x.decayed; fees += x.fees; destroyed += x.destroyed;
      paid += x.validators; lost += x.stake_decay; stakeSum += x.staked;
    }
  });
  const mintedNow = mintedAll[upto] * PANGS;
  const when = upto === DAYS - 1 ? "Today" : "On " + dayLabel(START, upto);
  $("net-meter").innerHTML = mintedNow
    ? `${esc(when)}, <span class="fig">${qlm(d.supply)} QLM</span> exists. <span class="fig">${qlm(mintedNow)}</span> has been minted against Bitcoin fees, and holders have lost <span class="fig loss">${qlm(decayed)}</span> to decay. The rate is <span class="fig">${ratePct(d.decay_ppm)}</span> a week.`
    : `${esc(when)}, nobody has claimed a Bitcoin fee. No QLM exists.`;

  const yQ = (v) => (v >= 1000 ? group(String(Math.round(v))) : v >= 1 ? v.toFixed(v >= 10 ? 0 : 1) : v.toPrecision(2));
  let lostAll = 0;
  const lostSeries = days.map((x) => (lostAll += x.decayed) / PANGS);
  lineChart($("ch-supply"), {
    series: [
      { label: "In existence", values: supply, cls: "line-ink" },
      { label: "Lost by holders to decay, all told", values: lostSeries, cls: "line-red" },
    ],
    days: DAYS, start: START, upto, label: "QLM in existence, and what holders have lost to decay, over the year",
    yFormat: yQ, tipFormat: (v) => qlm(v * PANGS) + " QLM",
  });

  const ws = weeks(days);
  const title = (w) => `${shortDate(w.first)} to ${shortDate(w.last)}`;
  const uptoWeek = Math.floor((upto + 1) / 7) - 1;
  stackedWeeks($("ch-pot"), {
    weeks: ws.map((w) => ({
      title: title(w),
      parts: [
        { label: "Bitcoin claimants", value: w.sum("claims_paid") / PANGS, cls: "q-claimants" },
        { label: "Qualm spenders", value: w.sum("rebates") / PANGS, cls: "q-spenders" },
        { label: "Validators", value: w.sum("validators") / PANGS, cls: "q-validators" },
        { label: "Destroyed", value: w.sum("destroyed") / PANGS, cls: "q-destroyed" },
      ],
    })),
    start: START, upto: uptoWeek, label: "Each week's pot, divided among the queues",
    yFormat: yQ, tipFormat: (v) => qlm(v * PANGS) + " QLM",
  });

  signedWeeks($("ch-val"), {
    values: ws.map((w) => (w.sum("validators") - w.sum("stake_decay")) / PANGS),
    titles: ws.map(title), start: START, upto: uptoWeek,
    label: "Validators' weekly net: paid less their own stake's decay",
    tipLabel: "Paid, less their stake's decay",
    yFormat: (v) => (v < 0 ? "−" : "") + yQ(Math.abs(v)), tipFormat: (v) => qlm(v * PANGS) + " QLM",
  });
  const avgStake = stakeSum / (upto + 1);
  const ret = avgStake > 0 ? ((paid - lost) / avgStake) * (365 / (upto + 1)) : 0;
  $("val-note").innerHTML = !lost
    ? "Nothing is staked yet, so the validators' share is destroyed."
    : paid >= lost
      ? `So far validators have been paid <span class="num">${qlm(paid)}</span> QLM, and their own stake has lost <span class="num">${qlm(lost)}</span>. That is <strong>${pct(ret)}</strong> a year on their stake. They are paid for the money not being used.`
      : `So far validators have been paid <span class="num">${qlm(paid)}</span> QLM, and their own stake has lost <span class="num">${qlm(lost)}</span>. That is <strong class="loss">${pct(ret)}</strong> a year on their stake. People are using the money, and it costs them.`;

  lineChart($("ch-rate"), {
    series: [{ label: "Weekly decay rate", values: rate, cls: "line-ink" }],
    days: DAYS, start: START, upto, yMin: 0, yMax: 0.25, ticks: 5, height: 170, label: "The weekly decay rate over the year",
    yFormat: (v) => v.toFixed(2) + "%", tipFormat: (v) => v.toFixed(2) + "% a week",
  });

  drawDecade();
  drawMine();
}

function drawMine() {
  const m = state.mine, r = state.result;
  if (!m || !r) return;
  $("mine").hidden = false;
  const claims = r.claims;
  const fees = m.txs.reduce((a, t) => a + t.fee, 0);
  const share = claims.reduce((a, c) => a + c.share, 0);
  const paid = claims.reduce((a, c) => a + c.paid, 0);
  const held = claims.reduce((a, c) => a + c.held_now, 0);
  const n = m.txs.length;
  const startText = dayLabel(START, 0);
  let s;
  if (!n) {
    s = `In the past year this address paid no Bitcoin fees. Had Qualm begun on ${esc(startText)}, it would have had nothing to claim, and nothing to lose.`;
  } else {
    const small = paid < 0.01 * PANGS;
    const capped = claims.some((c) => c.capped);
    s = `In the past year this address paid <span class="fig">${sats(fees)} sats</span> of Bitcoin fees in ${n === 1 ? "one transaction" : group(String(n)) + " transactions"}. Had Qualm begun on ${esc(startText)}, its share of those fees${capped ? ", capped at the going rate," : ""} would have claimed <span class="fig">${amount(paid, small)}</span>${paid < share ? `, less than a pang per satoshi, because Qualm was busy` : ""}. Spent on arrival, that bought <span class="fig">${amount(paid, small)}</span> of something. Held, it is worth <span class="fig">${amount(held, small)}</span> today. <span class="fig loss">${amount(paid - held, small)}</span> rotted.`;
  }
  if (m.received) s += ` <span class="muted">${group(String(m.received))} more ${m.received === 1 ? "transaction" : "transactions"} only paid it, and cost it nothing.</span>`;
  if (m.truncated) s += ` <span class="muted">Only its 1,000 most recent transactions were read.</span>`;
  $("mine-meter").innerHTML = s;

  const days = r.days;
  const inPangs = paid < 0.01 * PANGS;
  lineChart($("ch-mine"), {
    series: [
      { label: "Spent on arrival", values: days.map((d) => d.spent / PANGS), cls: "line-dash" },
      { label: "Held", values: days.map((d) => d.held / PANGS), cls: "line-ink" },
    ],
    fill: { between: [{ values: days.map((d) => d.spent / PANGS) }, { values: days.map((d) => d.held / PANGS) }], cls: "q-rot" },
    days: DAYS, start: START, label: "The address's qualms, held or spent",
    yFormat: (v) => (inPangs ? sats(v * PANGS) : v >= 1 ? v.toFixed(2) : v.toPrecision(2)), tipFormat: (v) => amount(v * PANGS, inPangs),
  });
  $("mine-unit").textContent = inPangs ? "pangs" : "QLM";

  const rows = claims.map((c, i) => {
    const t = m.txs[i];
    const part = t.inputs.reduce((a, b) => a + b, 0) / t.total_in;
    return `<tr><td class="num">${esc(shortDate(c.day))}</td>
      <td class="hash"><a href="https://mempool.space/tx/${esc(c.txid)}" rel="noopener noreferrer">${esc(c.txid.slice(0, 10))}…</a></td>
      <td class="r num">${sats(c.fee)}</td>
      <td class="r num hide-narrow">${part >= 0.9995 ? "all" : pct(part, 1)}${c.capped ? ", capped" : ""}</td>
      <td class="r num">${inPangs ? sats(c.paid) : qlm(c.paid, 8)}</td>
      <td class="r num">${inPangs ? sats(c.held_now) : qlm(c.held_now, 8)}</td></tr>`;
  }).reverse();
  const SHOWN = 12;
  if (rows.length > SHOWN && !state.allRows) {
    const hidden = rows.length - SHOWN;
    rows.length = SHOWN;
    rows.push(`<tr><td colspan="6"><button type="button" class="quiet" id="more-rows">Show ${group(String(hidden))} older ${hidden === 1 ? "transaction" : "transactions"}</button></td></tr>`);
  }
  rows.push(`<tr class="total"><td colspan="2">The year</td><td class="r num">${sats(fees)}</td><td class="hide-narrow"></td><td class="r num">${inPangs ? sats(paid) : qlm(paid, 8)}</td><td class="r num">${inPangs ? sats(held) : qlm(held, 8)}</td></tr>`);
  document.querySelector("#mine-table tbody").innerHTML = rows.join("");
  $("more-rows")?.addEventListener("click", () => { state.allRows = true; drawMine(); });
}

// ---------- playing ----------

function play() {
  if (state.playing) { state.playing = false; return; }
  state.playing = true;
  $("play").textContent = "Stop";
  const t0 = performance.now(), dur = 9000;
  const reduce = matchMedia("(prefers-reduced-motion: reduce)").matches;
  const step = (now) => {
    const k = reduce ? 1 : Math.min(1, (now - t0) / dur);
    state.upto = Math.max(0, Math.round(k * (DAYS - 1)));
    draw();
    if (k < 1 && state.playing) requestAnimationFrame(step);
    else {
      state.playing = false;
      state.upto = DAYS - 1;
      draw();
      $("play").textContent = "Play the year";
    }
  };
  requestAnimationFrame(step);
}

// ---------- the address ----------

async function readAddress(ev) {
  ev.preventDefault();
  const address = $("address").value.trim();
  const status = $("addr-status");
  const button = ev.target.querySelector("button");
  if (!address) return;
  status.className = "status";
  status.textContent = "Reading its transactions from mempool.space…";
  button.disabled = true;
  try {
    const [{ txs, truncated }, rateAt] = await Promise.all([
      addressYear(address, START, (k) => { status.textContent = `Reading its transactions from mempool.space… ${group(String(k))} so far.`; }),
      referenceRates().catch(() => () => 0),
    ]);
    if (!state.realFees) {
      try {
        state.realFees = await dailyFees(START, DAYS);
        $("btc-real").checked = true;
      } catch { /* keep the slider */ }
    }
    const mine = [];
    let received = 0;
    for (const tx of txs) {
      const p = paidBy(address, tx);
      if (!p) { received++; continue; }
      const day = Math.min(DAYS - 1, Math.max(0, Math.floor((p.time - START) / 86400)));
      mine.push({ day, txid: p.txid, fee: p.fee, vsize: p.vsize, ref_rate: rateAt(p.time), inputs: p.inputs, total_in: p.totalIn });
    }
    mine.sort((a, b) => a.day - b.day);
    state.mine = { txs: mine, received, truncated };
    state.allRows = false;
    status.textContent = "";
    run();
    $("mine").scrollIntoView({ behavior: matchMedia("(prefers-reduced-motion: reduce)").matches ? "auto" : "smooth", block: "start" });
  } catch (e) {
    status.className = "status err";
    status.textContent = e.message;
  } finally {
    button.disabled = false;
  }
}

async function toggleReal() {
  if ($("btc-real").checked && !state.realFees) {
    $("btc-out").textContent = "Reading the past year from mempool.space…";
    try {
      state.realFees = await dailyFees(START, DAYS);
    } catch (e) {
      $("btc-real").checked = false;
      $("engine-status").textContent = e.message;
    }
  }
  run();
}

// ---------- start ----------

for (const id of ["btc", "claimed", "use", "stake"]) $(id).addEventListener("input", run);
$("btc-real").addEventListener("change", toggleReal);
for (const b of document.querySelectorAll("[data-use]")) b.addEventListener("click", () => { $("use").value = b.dataset.use; run(); });
$("play").addEventListener("click", play);
$("addr-form").addEventListener("submit", readAddress);
let resizeTimer;
addEventListener("resize", () => { clearTimeout(resizeTimer); resizeTimer = setTimeout(draw, 150); });
labels();

loadEngine().then((engine) => {
  state.engine = engine;
  $("engine-status").textContent = "";
  run();
}).catch((e) => {
  $("engine-status").textContent = e.message || String(e);
  $("engine-status").classList.add("loss");
});

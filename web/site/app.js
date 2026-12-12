// qualm.money: the register (explorer). The wallet and the claim tool live
// in wallet.js and load only when opened. Every figure is read from the
// node's API at /v1/; amounts arrive as integer pangs.

const API = (localStorage.getItem("qualm.node") || "").replace(/\/$/, "") + "/v1";
const PANGS = 100_000_000;
const main = document.getElementById("main");

// ---------- formatting ----------

export const esc = (s) => String(s ?? "").replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" })[c]);
export const html = (strings, ...vals) => strings.reduce((out, s, i) => out + s + (i < vals.length ? (vals[i] instanceof Raw ? vals[i].s : esc(vals[i])) : ""), "");
export class Raw { constructor(s) { this.s = s; } }
export const raw = (s) => new Raw(s);

const group = (n) => String(n).replace(/\B(?=(\d{3})+(?!\d))/g, ",");
export function qlm(p, digits = 8) {
  const neg = p < 0; p = Math.abs(Math.trunc(p));
  const whole = Math.floor(p / PANGS), frac = String(p % PANGS).padStart(8, "0").slice(0, digits);
  return (neg ? "−" : "") + group(whole) + (digits ? "." + frac : "");
}
export const pangs = (p) => (p < 0 ? "−" : "") + group(Math.abs(Math.trunc(p)));
export function btcAmount(sats) {
  const s = qlm(sats);
  return s.replace(/0+$/, "").replace(/\.$/, "").replace(/^(\d[\d,]*)$/, "$1") || "0";
}
const red = (v) => (v ? " loss" : "");
const pct = (x, d = 1) => (x * 100).toFixed(d).replace(/\.0+$/, "") + "%";
const ppmPct = (ppm) => (ppm / 10_000).toFixed(2) + "%";
const short = (h) => (h ? h.slice(0, 10) + "…" + h.slice(-6) : "");
function ago(unix) {
  const s = Math.max(0, Math.round(Date.now() / 1000 - unix));
  if (s < 2) return "just now";
  if (s < 90) return s + " seconds ago";
  if (s < 5400) return Math.round(s / 60) + " minutes ago";
  if (s < 129600) return Math.round(s / 3600) + " hours ago";
  return new Date(unix * 1000).toLocaleDateString(undefined, { day: "numeric", month: "long", year: "numeric" });
}
const when = (unix) => new Date(unix * 1000).toLocaleString(undefined, { dateStyle: "medium", timeStyle: "short" });

// ---------- API ----------

export class ApiError extends Error {
  constructor(status, body) { super(body?.error || body?.note || `The node answered ${status}.`); this.status = status; this.body = body; }
}
export async function api(path, opts) {
  let r;
  try {
    r = await fetch(API + path, opts);
  } catch {
    throw new ApiError(0, { error: "The node is not answering." });
  }
  let body = null;
  try { body = await r.json(); } catch { /* not JSON */ }
  if (!r.ok) throw new ApiError(r.status, body);
  return body;
}
export const post = (path, obj) => api(path, { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(obj) });

// One stream of new blocks for the whole page.
const blockListeners = new Set();
export const onBlock = (f) => { blockListeners.add(f); return () => blockListeners.delete(f); };
function listen() {
  if (!window.EventSource) return;
  const es = new EventSource(API + "/events");
  es.addEventListener("block", (e) => {
    let b; try { b = JSON.parse(e.data); } catch { return; }
    for (const f of [...blockListeners]) f(b);
  });
}

// ---------- the tap ----------

const QUEUES = [
  ["claims_paid", "Bitcoin claimants", "q-claimants"],
  ["rebates", "Qualm spenders", "q-spenders"],
  ["validators", "Validators", "q-validators"],
  ["pot_destroyed", "Destroyed, nothing staked", "q-destroyed"],
  ["carry", "Carried to the next block", "q-carry"],
];

function bar(h, mini = false) {
  const total = (h.pot || 0) + (h.minted || 0);
  if (!total) return `<div class="bar ${mini ? "mini " : ""}empty" role="img" aria-label="Empty pot"></div>`;
  const parts = QUEUES.map(([k, label, cls]) => {
    const v = h[k] || 0;
    return v ? `<span class="${cls}" style="width:${(100 * v) / total}%" title="${esc(label)}: ${qlm(v)} QLM"></span>` : "";
  }).join("");
  const label = QUEUES.filter(([k]) => h[k]).map(([k, l]) => `${l} ${pct(h[k] / total)}`).join(", ");
  return `<div class="bar${mini ? " mini" : ""}" role="img" aria-label="${esc(label)}">${parts}</div>`;
}

function tap(h, heading) {
  const total = (h.pot || 0) + (h.minted || 0);
  return html`<section class="tap" aria-labelledby="tap-h">
    <div class="tap-head"><h2 id="tap-h">${heading}</h2>
      <span class="muted">${total ? raw(html`The pot held <span class="num">${qlm(total)}</span> QLM: <span class="num">${qlm(h.pot)}</span> lost to decay and <span class="num">${qlm(h.minted)}</span> minted against Bitcoin fees.`) : "The pot was empty."}</span></div>
    ${raw(bar(h))}
    <dl class="queues">${raw(QUEUES.filter(([k], i) => i < 3 || h[k]).map(([k, label, cls]) => html`<div><dt><i class="${cls}"></i>${label}</dt><dd class="num${k === "pot_destroyed" ? red(h[k]) : ""}">${qlm(h[k] || 0)}</dd></div>`).join(""))}</dl>
  </section>`;
}

// ---------- views ----------

const views = {};

views.register = async () => {
  const [status, supply, decay, params, blocks, vals] = await Promise.all([
    api("/status"), api("/supply"), api("/decay"), api("/params"), api("/blocks?limit=15"), api("/validators"),
  ]);
  const head = blocks[0]?.header || {};
  const btcSats = supply.sources?.bitcoin?.fees_claimed_sats || 0;
  const meter = supply.minted
    ? html`Since Qualm began, <span class="fig">${btcAmount(btcSats)} BTC</span> of Bitcoin fees have been claimed. They minted <span class="fig">${qlm(supply.minted)} QLM</span>. <span class="fig">${qlm(supply.in_existence)} QLM</span> exists.`
    : html`Since Qualm began, nobody has claimed a Bitcoin fee. No QLM exists.`;
  const days = Math.max(0, Math.round(((decay.next_update - status.height) * 60) / 86400));
  const staked = vals.total_stake || 0;
  const slashed = head.slashed || 0;

  main.innerHTML = html`
    <p class="meter">${raw(meter)}</p>
    <p class="meter-note">Qualm began at Bitcoin block <span class="num">${group(params.btc_start_height)}</span>. Only fees paid in Bitcoin blocks after it can be claimed. Nothing paid before it will ever mint.</p>

    ${raw(blocks.length ? tap(head, html`Block ${group(head.height)}, ${ago(head.time)}`) : "")}

    <div class="facts">
      <div class="fact">
        <h2>Decay</h2>
        <div class="big">${decay.rate}</div>
        <p>About <span class="num">${pct(decay.annual_loss)}</span> a year at this rate. Every balance loses it, staked or not, moved or not. The rate rises when nobody pays fees and falls when people do. It is next set at block <span class="num">${group(decay.next_update)}</span>, in about ${days} ${days === 1 ? "day" : "days"}.</p>
      </div>
      <div class="fact">
        <h2>Minted from half-empty blocks</h2>
        <div class="big">${supply.minted ? pct(supply.minted_half_empty_share) : "None yet"}</div>
        <p>${supply.minted ? raw(html`of all QLM minted came from Bitcoin blocks less than half full, <span class="num">${qlm(supply.minted_half_empty)}</span> QLM.`) : ""} In those blocks a miner's own fee cannot be told from anyone else's.${supply.minted_half_empty ? " Every one of these pangs may have been paid by the person who received it." : ""}</p>
      </div>
      <div class="fact">
        <h2>Validators</h2>
        <div class="big">${vals.validators.length === 1 ? "One validator" : vals.validators.length ? group(vals.validators.length) + " validators" : "One key"}</div>
        <p>${vals.validators.length
          ? raw(html`${vals.validators.length === 1 ? "It holds" : "They hold"} <span class="num">${qlm(staked)}</span> QLM as stake, ${pct(supply.in_existence ? staked / supply.in_existence : 0)} of all QLM.`)
          : raw(html`Nothing is staked, so the genesis key <span class="hash">${short(vals.bootstrap)}</span> produces every block, and its share of each pot is destroyed.`)}
          Validators are paid what the other queues leave. They are paid most when nobody is spending.</p>
      </div>
    </div>

    <h2>The account</h2>
    <div class="facts">
      <table class="ledger">
        <caption>How much QLM exists, at block ${group(status.height)}</caption>
        <tbody>
          <tr><td>Minted against Bitcoin fees</td><td class="r num">${qlm(supply.minted)}</td></tr>
          <tr><td>Founder's share (φ = ${ppmPct(params.founder_ppm)})</td><td class="r num">${qlm(supply.founder)}</td></tr>
          <tr><td>Qualm fees, destroyed</td><td class="r num${red(supply.fees_destroyed)}">${qlm(-supply.fees_destroyed)}</td></tr>
          <tr><td>Pots destroyed with nothing staked</td><td class="r num${red(supply.pot_destroyed)}">${qlm(-supply.pot_destroyed)}</td></tr>
          <tr><td>Stake slashed</td><td class="r num${red(slashed)}">${qlm(-slashed)}</td></tr>
          <tr class="total"><td>In existence</td><td class="r num">${qlm(supply.in_existence)}</td></tr>
        </tbody>
      </table>
      <table class="ledger">
        <caption>Where the pots went, since Qualm began</caption>
        <tbody>
          <tr><td>Lost by holders to decay</td><td class="r num${red(supply.decayed)}">${qlm(supply.decayed)}</td></tr>
          <tr><td>Paid to Bitcoin claimants</td><td class="r num">${qlm(supply.claims_paid)}</td></tr>
          <tr><td>Rebated to Qualm spenders</td><td class="r num">${qlm(supply.rebates)}</td></tr>
          <tr><td>Paid to validators</td><td class="r num">${qlm(supply.validators)}</td></tr>
          <tr><td>Destroyed</td><td class="r num">${qlm(supply.pot_destroyed)}</td></tr>
        </tbody>
      </table>
    </div>

    <h2>Sources</h2>
    <table class="ledger">
      <thead><tr><th>Chain</th><th class="r">Fees claimed</th><th class="r">QLM minted</th></tr></thead>
      <tbody>
        <tr><td>Bitcoin</td><td class="r num">${group(btcSats)} sats</td><td class="r num">${qlm(supply.sources?.bitcoin?.minted || 0)}</td></tr>
        <tr><td>Scruple</td><td class="r num">${group(supply.sources?.scruple?.fees_claimed_grains || 0)} grains</td><td class="r num">${qlm(supply.sources?.scruple?.minted || 0)}</td></tr>
      </tbody>
    </table>
    <p class="muted small ledger">Scruple's fees will be accepted at one pang per grain once Scruple specifies them. Until then its row reads zero, which is also accurate.</p>

    <h2>Blocks</h2>
    <div class="scroll"><table>
      <thead><tr><th>Block</th><th class="hide-narrow">Made</th><th class="hide-narrow">Bitcoin</th><th>The pot, divided</th><th class="r">Pot (QLM)</th><th class="r hide-narrow">Txs</th><th class="r hide-narrow">Mints</th></tr></thead>
      <tbody>${raw(blocks.map((b) => html`<tr>
        <td><a class="num" href="#/block/${b.header.height}">${group(b.header.height)}</a></td>
        <td class="muted hide-narrow">${ago(b.header.time)}</td>
        <td class="num hide-narrow">${group(b.header.btc_height)}</td>
        <td>${raw(bar(b.header, true))}</td>
        <td class="r num">${qlm(b.header.pot + b.header.minted)}</td>
        <td class="r num hide-narrow">${b.txs}</td>
        <td class="r num hide-narrow">${b.mints}</td></tr>`).join(""))}</tbody>
    </table></div>
    ${raw(blocks.length && head.height > blocks.length ? html`<p class="row"><a href="#/blocks/${blocks[blocks.length - 1].header.height}">Older blocks</a></p>` : "")}

    <form class="find" role="search">
      <input name="q" placeholder="Block, transaction, address or Bitcoin txid" aria-label="Find a block, transaction, address or Bitcoin transaction" autocomplete="off" spellcheck="false">
      <button>Find</button>
    </form>
    <p class="status err" id="find-status" role="status"></p>`;

  const form = main.querySelector("form.find");
  form.addEventListener("submit", find);
  // Redraw on each new block, unless someone is typing a search.
  return onBlock(() => { if (!form.q.value && document.activeElement !== form.q) route(); });
};

async function find(e) {
  e.preventDefault();
  const q = new FormData(e.target).get("q").trim();
  const st = document.getElementById("find-status");
  st.textContent = "";
  if (/^\d+$/.test(q.replace(/,/g, ""))) return (location.hash = "#/block/" + q.replace(/,/g, ""));
  if (/^qlm1/i.test(q)) return (location.hash = "#/address/" + q.toLowerCase());
  if (/^[0-9a-f]{64}$/i.test(q)) {
    const id = q.toLowerCase();
    for (const [path, to] of [["/txs/", "#/tx/"], ["/blocks/", "#/block/"]]) {
      try { await api(path + id); return (location.hash = to + id); } catch (err) { if (err.status !== 404) break; }
    }
    return (location.hash = "#/btc/" + id);
  }
  st.textContent = "Enter a block height, a block or transaction id, a qlm1 address or a Bitcoin transaction id.";
}

views.blocks = async (before) => {
  const blocks = await api(`/blocks?limit=50&before=${encodeURIComponent(before)}`);
  main.innerHTML = html`<h1>Blocks before ${group(before)}</h1>
    <div class="scroll"><table>
      <thead><tr><th>Block</th><th>Made</th><th>The pot, divided</th><th class="r">Pot (QLM)</th><th class="r">Txs</th><th class="r">Mints</th></tr></thead>
      <tbody>${raw(blocks.map((b) => html`<tr><td><a class="num" href="#/block/${b.header.height}">${group(b.header.height)}</a></td><td class="muted">${when(b.header.time)}</td><td>${raw(bar(b.header, true))}</td><td class="r num">${qlm(b.header.pot + b.header.minted)}</td><td class="r num">${b.txs}</td><td class="r num">${b.mints}</td></tr>`).join(""))}</tbody>
    </table></div>
    ${raw(blocks.length && blocks[blocks.length - 1].header.height > 1 ? html`<p class="row"><a href="#/blocks/${blocks[blocks.length - 1].header.height}">Older blocks</a></p>` : "")}`;
};

views.block = async (id) => {
  const res = await api("/blocks/" + encodeURIComponent(id));
  const b = res.block, h = b.header;
  const mints = b.mints || [], imints = b.input_mints || [], txs = res.txids || [];
  main.innerHTML = html`
    <h1>Block ${group(h.height)}</h1>
    <p class="muted">Made ${when(h.time)} by <a class="hash" href="#/address/${h.producer}">${h.producer}</a>. It processed Bitcoin claims through Bitcoin block <span class="num">${group(h.btc_height)}</span>.</p>
    ${raw(tap(h, "The pot, divided"))}
    <div class="facts">
      <table class="ledger"><tbody>
        <tr><td>Supply after this block</td><td class="r num">${qlm(h.supply)}</td></tr>
        <tr><td>Staked</td><td class="r num">${qlm(h.staked)}</td></tr>
        <tr><td>Decay of staked outputs</td><td class="r num${red(h.stake_decay)}">${qlm(h.stake_decay)}</td></tr>
        <tr><td>Qualm fees destroyed</td><td class="r num${red(h.fees)}">${qlm(h.fees)}</td></tr>
        <tr><td>Founder's share</td><td class="r num">${qlm(h.founder)}</td></tr>
      </tbody></table>
      <table class="ledger"><tbody>
        <tr><td>Decay rate applied</td><td class="r num">${ppmPct(h.decay_ppm)} a week</td></tr>
        <tr><td>Rate from next block</td><td class="r num">${ppmPct(h.next_decay_ppm)} a week</td></tr>
        <tr><td>Founder's share φ</td><td class="r num">${ppmPct(h.founder_ppm)}</td></tr>
      </tbody></table>
    </div>
    <p class="muted small">Hash <span class="hash">${res.hash}</span><br>Parent ${raw(h.height > 1 ? html`<a class="hash" href="#/block/${h.height - 1}">${h.prev}</a>` : html`<span class="hash">${h.prev}</span>`)}</p>

    ${raw(mints.length ? html`<h2>Bitcoin fees claimed in the transaction</h2><div class="scroll"><table>
      <thead><tr><th>Bitcoin transaction</th><th class="r">Fee (sats)</th><th class="r">Cap</th><th class="r">Claimed</th><th class="r">Paid</th><th>To</th></tr></thead>
      <tbody>${raw(mints.map((m) => html`<tr><td><a class="hash" href="#/btc/${m.claim.txid}">${short(m.claim.txid)}</a></td><td class="r num">${group(m.claim.fee)}</td><td class="r num">${qlm(m.cap)}</td><td class="r num">${qlm(m.amount)}</td><td class="r num">${qlm(m.paid)}</td><td><a class="hash" href="#/address/${m.claim.key}">${short(m.claim.key)}</a></td></tr>`).join(""))}</tbody>
    </table></div>` : "")}

    ${raw(imints.length ? html`<h2>Bitcoin fees claimed after the fact</h2><div class="scroll"><table>
      <thead><tr><th>Bitcoin input</th><th class="r">Share of fee (sats)</th><th class="r">Claimed</th><th class="r">Paid</th><th>To</th></tr></thead>
      <tbody>${raw(imints.map((m) => html`<tr><td><a class="hash" href="#/btc/${m.ref.txid}">${short(m.ref.txid)}:${m.ref.input}</a></td><td class="r num">${group(Math.floor((m.fee * m.input_value) / Math.max(1, m.total_in)))}</td><td class="r num">${qlm(m.amount)}</td><td class="r num">${qlm(m.paid)}</td><td><a class="hash" href="#/address/${m.key}">${short(m.key)}</a></td></tr>`).join(""))}</tbody>
    </table></div>` : "")}

    <h2>Transactions</h2>
    ${raw(txs.length ? html`<div class="scroll"><table>
      <thead><tr><th>Transaction</th><th class="r">Fee, destroyed</th><th class="r">Rebate</th></tr></thead>
      <tbody>${raw(txs.map((id, i) => html`<tr><td><a class="hash" href="#/tx/${id}">${id}</a></td><td class="r num${red(b.tx_fees?.[i])}">${qlm(b.tx_fees?.[i] || 0)}</td><td class="r num">${qlm(b.tx_rebates?.[i] || 0)}</td></tr>`).join(""))}</tbody>
    </table></div>` : html`<p class="muted">None. Nobody spent anything in this block.</p>`)}
    <p class="row">${raw(h.height > 1 ? html`<a href="#/block/${h.height - 1}">Block ${group(h.height - 1)}</a>` : "")} <a href="#/block/${h.height + 1}">Block ${group(h.height + 1)}</a></p>`;
};

views.tx = async (id) => {
  const r = await api("/txs/" + encodeURIComponent(id));
  const tx = r.tx;
  main.innerHTML = html`
    <h1>Transaction</h1>
    <p class="hash">${id}</p>
    <p>${raw(r.status === "included"
      ? html`Included in <a href="#/block/${r.height}">block ${group(r.height)}</a>. It paid a fee of <span class="num loss">${qlm(r.fee)}</span> QLM, which was destroyed, and received a rebate of <span class="num">${qlm(r.rebate)}</span> QLM.`
      : html`Waiting to be included. If it is included in the next block, its fee will be <span class="num">${qlm(r.fee_if_next)}</span> QLM, destroyed.`)}</p>
    <h2>Spends</h2>
    <table class="ledger"><tbody>${raw(tx.inputs.map((i) => html`<tr><td class="hash">${i.prev.tx}:${i.prev.index}</td></tr>`).join(""))}</tbody></table>
    <h2>Pays</h2>
    <table class="ledger"><tbody>${raw(tx.outputs.map((o) => html`<tr><td><a class="hash" href="#/address/${o.key}">${o.key}</a>${o.kind === 1 ? " (stake)" : o.kind === 2 ? ` (unbonding until block ${group(o.until)})` : ""}</td><td class="r num">${qlm(o.value)}</td></tr>`).join(""))}</tbody></table>
    <p class="muted small">Rebate to <span class="hash">${tx.rebate_to}</span>${tx.expiry ? `. Valid until block ${group(tx.expiry)}` : ""}.</p>`;
};

views.address = async (addr) => {
  const [a, decay] = await Promise.all([api("/addresses/" + encodeURIComponent(addr)), api("/decay")]);
  const loss = a.balance - a.balance_in_a_year;
  main.innerHTML = html`
    <h1>Address</h1>
    <p class="hash">${a.address}</p>
    <div class="passbook">
      <div class="balance">${qlm(a.balance)} <span class="unit">QLM</span></div>
      <div class="pangs muted">At block ${group(a.height)}. In a year, at ${decay.rate}, it will be <span class="num">${qlm(a.balance_in_a_year)}</span> QLM, <span class="loss num">${qlm(loss)}</span> less, whatever its owner does.</div>
    </div>
    ${raw(a.staked ? html`<p>Of this, <span class="num">${qlm(a.staked)}</span> QLM is staked.</p>` : "")}
    <h2>Outputs</h2>
    ${raw(a.utxos.length ? html`<div class="scroll"><table>
      <thead><tr><th>Output</th><th>Created</th><th class="r">Created with</th><th class="r">Worth now</th></tr></thead>
      <tbody>${raw(a.utxos.sort((x, y) => y.created - x.created).map((u) => html`<tr><td class="hash">${short(u.outpoint.tx)}:${u.outpoint.index}${u.kind === 1 ? " stake" : u.kind === 2 ? " unbonding" : ""}</td><td><a href="#/block/${u.created}">block ${group(u.created)}</a></td><td class="r num">${qlm(u.nominal)}</td><td class="r num">${qlm(u.value)}</td></tr>`).join(""))}</tbody>
    </table></div>` : html`<p class="muted">None. Nothing is held here.</p>`)}`;
  return onBlock(() => route());
};

views.btc = async (txid) => {
  let r;
  try { r = await api("/claims/" + encodeURIComponent(txid)); } catch (e) { if (e.status === 404 && e.body) r = e.body; else throw e; }
  let body;
  if (r.status === "minted") {
    const m = r.mint;
    body = html`<p>Its fee of <span class="num">${group(m.claim.fee)}</span> sats was claimed for <a class="hash" href="#/address/${m.claim.key}">${m.claim.key}</a> in <a href="#/block/${r.height}">block ${group(r.height)}</a>.</p>
      <table class="ledger"><tbody>
        <tr><td>Fee paid on Bitcoin</td><td class="r num">${group(m.claim.fee)} sats</td></tr>
        <tr><td>Cap: ${group(m.claim.vsize)} vB at ${group(m.reference_rate / 1000)} sat/vB</td><td class="r num">${qlm(m.cap)} QLM</td></tr>
        <tr><td>Claimed</td><td class="r num">${qlm(m.amount)} QLM</td></tr>
        <tr class="total"><td>Paid from the pot</td><td class="r num">${qlm(m.paid)} QLM</td></tr>
      </tbody></table>
      ${raw(m.claim.block_weight < 2_000_000 ? html`<p class="muted">It was in a Bitcoin block less than half full.</p>` : "")}`;
  } else if (r.status === "queued") {
    body = html`<p>It names <a class="hash" href="#/address/${r.claim.key}">${r.claim.key}</a> and is in Bitcoin block ${group(r.claim.btc_height)}, which is final. It will be minted when Qualm passes that height, within a few blocks.</p>`;
  } else if (r.status === "inputs") {
    body = html`<p>Inputs of this transaction have been claimed after the fact:</p>
      <table class="ledger"><tbody>${raw(r.inputs.map((m) => html`<tr><td>Input ${m.ref?.input ?? m.input}</td><td><a class="hash" href="#/address/${m.key}">${short(m.key)}</a></td><td class="r num">${qlm(m.amount)}</td></tr>`).join(""))}</tbody></table>`;
  } else {
    body = html`<p>Nothing has been claimed for it. Qualm has read Bitcoin to block <span class="num">${group(r.btc_final || 0)}</span>; a claim is minted once its block has 100 confirmations.</p>
      <p>If it paid a fee after Qualm began and has no claim output, whoever signed its inputs can still claim it. <a href="#/claim">Claim a transaction you already sent</a>.</p>`;
  }
  main.innerHTML = html`<h1>Bitcoin transaction</h1><p class="hash">${txid}</p>${raw(body)}`;
};

views.wallet = async () => (await import("./wallet.js")).wallet(main);
views.claim = async () => (await import("./wallet.js")).claim(main);

// ---------- router ----------

let cleanup = null;
export async function route() {
  const parts = (location.hash.replace(/^#\/?/, "") || "").split("/").filter(Boolean).map(decodeURIComponent);
  const name = parts[0] || "register";
  const view = views[name] || views.register;
  document.querySelectorAll("[data-nav]").forEach((a) => {
    const on = a.dataset.nav === (["wallet", "claim"].includes(name) ? name : "register");
    on ? a.setAttribute("aria-current", "page") : a.removeAttribute("aria-current");
  });
  if (cleanup) { cleanup(); cleanup = null; }
  try {
    const c = await view(...parts.slice(1));
    if (typeof c === "function") cleanup = c;
  } catch (err) {
    main.innerHTML = err.status === 0
      ? html`<div class="down"><h1>The register is not answering.</h1><p>The node behind this page is not reachable. The chain has not stopped because a web page cannot see it. Try again in a minute.</p></div>`
      : html`<div class="down"><h1>Not found.</h1><p>${err.message}</p><p><a href="#/">Return to the register</a></p></div>`;
    cleanup = onBlock(() => route());
  }
  const t = { register: "Qualm", wallet: "Qualm wallet", claim: "Claim QLM", block: `Qualm block ${parts[1]}`,
    blocks: "Qualm blocks", tx: "Qualm transaction", address: "Qualm address", btc: "Bitcoin claim" }[name];
  document.title = t || "Qualm";
}

let last = "";
window.addEventListener("hashchange", () => {
  if (location.hash !== last) { last = location.hash; route(); main.focus({ preventScroll: true }); window.scrollTo(0, 0); }
});
last = location.hash;
route();
listen();

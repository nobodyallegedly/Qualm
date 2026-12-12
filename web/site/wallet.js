// qualm.money: the wallet and the claim tool. Keys are made and used in
// this browser by qualm.wasm, which is the node's own Go code compiled for
// the web, so transactions are encoded and signed exactly as validators
// check them. The key is kept in this browser's storage and nowhere else.

import { api, post, html, raw, qlm, pangs, onBlock, ApiError, route } from "./app.js";

const KEY = "qualm.key";
// A public Esplora service; localStorage "qualm.esplora" overrides it (testnets).
const ESPLORA = localStorage.getItem("qualm.esplora") || "https://mempool.space/api";

// ---------- the engine ----------

let engine = null;
function loadEngine() {
  if (engine) return engine;
  engine = new Promise((resolve, reject) => {
    const s = document.createElement("script");
    s.src = "wasm_exec.js";
    s.onerror = () => reject(new Error("The wallet engine did not load."));
    s.onload = async () => {
      try {
        window.qualmReady = () => resolve(wrap(window.qualm));
        const go = new window.Go();
        const res = await WebAssembly.instantiateStreaming(fetch("qualm.wasm"), go.importObject);
        go.run(res.instance);
      } catch (e) {
        reject(new Error("The wallet engine did not start: " + e.message));
      }
    };
    document.head.appendChild(s);
  });
  engine.catch(() => { engine = null; });
  return engine;
}
function wrap(q) {
  const call = (name) => (...args) => {
    const out = JSON.parse(q[name](...args.map((a) => (typeof a === "string" ? a : JSON.stringify(a)))));
    if (out && out.error) throw new Error(out.error);
    return out;
  };
  return Object.fromEntries(["newKey", "keyInfo", "parseAddress", "claimOutput", "send", "txInputs", "assembleClaim"].map((n) => [n, call(n)]));
}

function storedKey(q) {
  const priv = localStorage.getItem(KEY);
  if (!priv) return null;
  try { return q.keyInfo(priv); } catch { return null; }
}

const say = (el, msg, err = false) => { el.textContent = msg; el.classList.toggle("err", err); };
function copyButtons(root) {
  root.querySelectorAll("[data-copy]").forEach((b) => b.addEventListener("click", async () => {
    try { await navigator.clipboard.writeText(b.dataset.copy); const t = b.textContent; b.textContent = "Copied"; setTimeout(() => (b.textContent = t), 1500); } catch { /* ignore */ }
  }));
}

const loading = (main) => { main.innerHTML = `<p class="muted" style="margin-top:3rem">Loading the wallet engine.</p>`; };

// ---------- wallet ----------

export async function wallet(main) {
  loading(main);
  const q = await loadEngine();
  const key = storedKey(q);
  if (!key) return noKey(main, q);

  const [a, decay] = await Promise.all([api("/addresses/" + key.address), api("/decay")]);
  const lambda = Number(BigInt(decay.lambda_q64)) / 2 ** 64; // nats a block
  const perBlock = Math.floor(a.balance * (1 - Math.exp(-lambda)));

  main.innerHTML = html`
    <h1>Wallet</h1>
    <div class="passbook" aria-live="polite">
      <div class="balance"><span id="bal">${qlm(a.balance)}</span> <span class="unit">QLM</span></div>
      <div class="pangs"><span id="pangs">${pangs(a.balance)}</span> pangs at block <span id="height">${a.height.toLocaleString("en")}</span> <span class="lost" id="lost"></span></div>
    </div>
    <p class="muted prose" id="rate">${a.balance
      ? raw(html`It loses about <span class="num">${pangs(perBlock)}</span> ${perBlock === 1 ? "pang" : "pangs"} a block, and a block is made every minute. In a year, at ${decay.rate}, it will be <span class="num">${qlm(a.balance_in_a_year)}</span> QLM. Spending it changes nothing.`)
      : "Nothing is held here yet. To receive QLM, pay a Bitcoin fee and claim it, or give this address to someone who has some."}</p>

    <h2>Your address</h2>
    <p class="hash">${key.address}</p>
    <div class="row"><button class="quiet" data-copy="${key.address}">Copy address</button> <a href="#/claim">Claim a Bitcoin fee to it</a> <a href="#/address/${key.address}">See it in the register</a></div>

    <h2>Send</h2>
    <form id="send" class="prose" autocomplete="off">
      <label for="to">To</label>
      <input id="to" name="to" placeholder="qlm1…" spellcheck="false" required>
      <label for="amount">Amount, in QLM</label>
      <input id="amount" name="amount" inputmode="decimal" placeholder="0.00000000" required>
      <label for="fee">Fee, in QLM</label>
      <input id="fee" name="fee" inputmode="decimal" value="0.000002">
      <p class="muted small" style="margin-top:.4rem">The fee is destroyed. Up to half of it may come back as a rebate, never more.</p>
      <div class="row"><button>Send</button></div>
      <p class="status" id="send-status" role="status"></p>
    </form>

    <blockquote class="pull">No lost coins, only slow ones.</blockquote>

    <h2>Your key</h2>
    <p class="prose">This key is the wallet. It is kept in this browser and nowhere else. If you clear this browser's data without a copy of it, what it holds will be lost to decay, slowly, into everyone else's pot.</p>
    <div class="row"><button class="quiet" id="show">Show the key</button> <button class="danger" id="forget">Forget this key</button></div>
    <pre id="priv" hidden></pre>`;
  copyButtons(main);

  const st = main.querySelector("#send-status");
  main.querySelector("#send").addEventListener("submit", async (e) => {
    e.preventDefault();
    const f = e.target;
    const btn = f.querySelector("button");
    btn.disabled = true;
    say(st, "Signing.");
    try {
      q.parseAddress(f.to.value);
      const now = await api("/addresses/" + key.address);
      const r = q.send({ priv: localStorage.getItem(KEY), utxos: now.utxos, height: now.height, to: f.to.value.trim(),
        amount: f.amount.value.trim(), fee: f.fee.value.trim() || "0", stake: false });
      const res = await post("/txs", r.tx);
      st.innerHTML = html`Sent. <a class="hash" href="#/tx/${res.id}">${res.id}</a>. If it is included in the next block, its fee will be <span class="num">${qlm(res.fee_if_next)}</span> QLM.`;
      st.classList.remove("err");
      f.amount.value = "";
    } catch (err) {
      say(st, err.message, true);
    } finally {
      btn.disabled = false;
    }
  });

  main.querySelector("#show").addEventListener("click", (e) => {
    const pre = main.querySelector("#priv");
    pre.hidden = !pre.hidden;
    pre.textContent = pre.hidden ? "" : localStorage.getItem(KEY);
    e.target.textContent = pre.hidden ? "Show the key" : "Hide the key";
  });
  const forget = main.querySelector("#forget");
  forget.addEventListener("click", () => {
    if (forget.dataset.armed) { localStorage.removeItem(KEY); route(); return; }
    forget.dataset.armed = "1";
    forget.textContent = "Forget it. I have a copy.";
    setTimeout(() => { delete forget.dataset.armed; forget.textContent = "Forget this key"; }, 6000);
  });

  // Each block, read the balance again and show what decay took.
  let prev = a.balance;
  return onBlock(async () => {
    let now;
    try { now = await api("/addresses/" + key.address); } catch { return; }
    if (!document.body.contains(main.querySelector("#bal"))) return;
    main.querySelector("#bal").textContent = qlm(now.balance);
    main.querySelector("#pangs").textContent = pangs(now.balance);
    main.querySelector("#height").textContent = now.height.toLocaleString("en");
    const lost = main.querySelector("#lost");
    const d = prev - now.balance;
    if (d > 0 && d < Math.max(1000, prev / 1000)) {
      lost.textContent = "−" + pangs(d);
      lost.classList.add("show");
      requestAnimationFrame(() => requestAnimationFrame(() => lost.classList.remove("show")));
    }
    prev = now.balance;
  });
}

function noKey(main, q) {
  main.innerHTML = html`
    <h1>Wallet</h1>
    <div class="prose">
      <p>A Qualm wallet is a key. This page can make one and keep it in this browser. It is never sent anywhere.</p>
      <p>Whatever it holds will lose between 0.05% and 0.23% of its value a week, from the moment it arrives. Nothing you do with it will stop that.</p>
      <div class="row"><button id="make">Make a key</button> <button class="quiet" id="have">Use a key I have</button></div>
      <form id="import" hidden>
        <label for="priv">Your key, 64 hexadecimal characters</label>
        <input id="priv" name="priv" spellcheck="false" autocomplete="off">
        <div class="row"><button>Use this key</button></div>
      </form>
      <p class="status" id="st" role="status"></p>
    </div>
    <blockquote class="pull">No lost coins, only slow ones.</blockquote>`;
  const st = main.querySelector("#st");
  main.querySelector("#make").addEventListener("click", () => {
    localStorage.setItem(KEY, q.newKey().priv);
    route();
  });
  main.querySelector("#have").addEventListener("click", () => { main.querySelector("#import").hidden = false; main.querySelector("#priv").focus(); });
  main.querySelector("#import").addEventListener("submit", (e) => {
    e.preventDefault();
    try {
      const k = q.keyInfo(e.target.priv.value);
      localStorage.setItem(KEY, k.priv);
      route();
    } catch (err) { say(st, err.message, true); }
  });
}

// ---------- claim ----------

export async function claim(main) {
  loading(main);
  const q = await loadEngine();
  const [params, btc] = await Promise.all([api("/params"), api("/bitcoin")]);
  const key = storedKey(q);

  main.innerHTML = html`
    <h1>Claim</h1>
    <div class="prose">
      <p>QLM is minted only against fees paid to move bitcoin after Qualm began, in Bitcoin blocks after block <span class="num">${params.btc_start_height.toLocaleString("en")}</span>. A claim mints one pang for each satoshi of fee, up to the going rate for the space the transaction used, currently <span class="num">${(btc.reference_rate_sat_kvb / 1000).toLocaleString("en")}</span> sat/vB. Paying more than that is permitted. It is not rewarded.</p>
      <p>Qualm does not ask whether you spent your bitcoin. It asks what you paid to be allowed to.</p>
      <label for="addr">Claim to this Qualm address</label>
      <input id="addr" value="${key ? key.address : ""}" placeholder="qlm1…" spellcheck="false" autocomplete="off">
      ${raw(key ? "" : html`<p class="muted small" style="margin-top:.4rem">No wallet in this browser. <a href="#/wallet">Make one</a>, or paste any Qualm address.</p>`)}
    </div>

    <div class="choice">
      <section>
        <h2>Name yourself in a Bitcoin transaction</h2>
        <p>Before you sign a Bitcoin transaction, add an output with this script and a value of zero. Everyone who signs it agrees that its whole fee is yours to claim.</p>
        <div id="op"><p class="muted">Enter a Qualm address above.</p></div>
        <p class="muted small">With Bitcoin Core, put the data in an output of <code>createrawtransaction</code> as <code>{"data": "…"}</code>. The claim is minted once the transaction has ${params.claim_depth} confirmations, about ${Math.round((params.claim_depth * 10) / 60)} hours.</p>
      </section>

      <section>
        <h2>Claim a transaction you already sent</h2>
        <p>A Bitcoin transaction after Qualm began that names nobody can still be claimed, one input at a time. Each input's share of the fee is in proportion to its value. You prove the input is yours with a BIP-322 signature.</p>
        <form id="b322" autocomplete="off">
          <label for="txid">Bitcoin transaction id</label>
          <input id="txid" name="txid" spellcheck="false" required pattern="[0-9a-fA-F]{64}">
          <label for="input">Input number, counting from 0</label>
          <input id="input" name="input" inputmode="numeric" value="0" required pattern="[0-9]+">
          <div class="row"><button>Get the message to sign</button></div>
        </form>
        <div id="sign" hidden>
          <p>Sign this exact text with the key of that input, in a Bitcoin wallet that can make BIP-322 signatures:</p>
          <pre id="msg"></pre>
          <button class="quiet" id="copymsg">Copy the text</button>
          <label for="sig">The signature</label>
          <textarea id="sig" spellcheck="false"></textarea>
          <p class="muted small">Submitting fetches the transaction, its parents and their Merkle proofs from mempool.space, then sends the claim to Qualm. Anyone can check it against Bitcoin's headers.</p>
          <div class="row"><button id="submit">Submit the claim</button></div>
        </div>
        <p class="status" id="b-status" role="status"></p>
      </section>
    </div>

    <h2>Check a claim</h2>
    <form id="check" class="find" autocomplete="off" style="margin-top:0">
      <input name="txid" placeholder="Bitcoin transaction id" aria-label="Bitcoin transaction id" spellcheck="false">
      <button>Check</button>
    </form>`;

  const addrIn = main.querySelector("#addr");
  const op = main.querySelector("#op");
  const showOp = () => {
    const a = addrIn.value.trim();
    if (!a) { op.innerHTML = `<p class="muted">Enter a Qualm address above.</p>`; return; }
    try {
      const o = q.claimOutput(a);
      op.innerHTML = html`<label>Output script</label><pre>${o.script}</pre>
        <label>Data, for wallets that ask for the OP_RETURN data alone</label><pre>${o.data}</pre>
        <div class="row"><button class="quiet" data-copy="${o.script}">Copy the script</button> <button class="quiet" data-copy="${o.data}">Copy the data</button></div>`;
      copyButtons(op);
    } catch (err) {
      op.innerHTML = html`<p class="status err">${err.message}</p>`;
    }
  };
  addrIn.addEventListener("input", showOp);
  showOp();

  const st = main.querySelector("#b-status");
  let pending = null;
  main.querySelector("#b322").addEventListener("submit", async (e) => {
    e.preventDefault();
    const f = e.target;
    try {
      q.parseAddress(addrIn.value);
      const txid = f.txid.value.trim().toLowerCase(), input = parseInt(f.input.value, 10);
      const r = await api(`/claim-message?txid=${txid}&input=${input}&to=${encodeURIComponent(addrIn.value.trim())}`);
      pending = { txid, input, address: addrIn.value.trim() };
      main.querySelector("#msg").textContent = r.message;
      main.querySelector("#sign").hidden = false;
      say(st, "");
    } catch (err) { say(st, err.message, true); }
  });
  main.querySelector("#copymsg").addEventListener("click", () => navigator.clipboard?.writeText(main.querySelector("#msg").textContent));
  main.querySelector("#submit").addEventListener("click", async (e) => {
    const btn = e.target;
    btn.disabled = true;
    try {
      const sig = main.querySelector("#sig").value.replace(/\s+/g, "");
      if (!sig) throw new Error("Paste the signature first.");
      say(st, "Fetching the transaction and its proofs from mempool.space.");
      const req = await gatherProofs(q, pending.txid);
      const c = q.assembleClaim({ ...req, input: pending.input, address: pending.address, signature: sig });
      say(st, "Submitting the claim.");
      await post("/claims", c);
      st.innerHTML = html`Submitted. It will be minted in one of the next blocks. <a href="#/btc/${pending.txid}">Follow it</a>.`;
      st.classList.remove("err");
    } catch (err) {
      say(st, err instanceof ApiError ? "Qualm refused the claim: " + err.message : err.message, true);
    } finally { btn.disabled = false; }
  });

  main.querySelector("#check").addEventListener("submit", (e) => {
    e.preventDefault();
    const t = new FormData(e.target).get("txid").trim();
    if (t) location.hash = "#/btc/" + t.toLowerCase();
  });
}

// gatherProofs fetches, from a public Esplora service, everything a claim
// must carry: the transaction, every parent, and a coinbase for each block
// involved, each with its Merkle proof.
async function gatherProofs(q, txid) {
  const get = async (path, json) => {
    const r = await fetch(ESPLORA + path);
    if (!r.ok) throw new Error(`mempool.space could not provide ${path} (${r.status}).`);
    return json ? r.json() : r.text();
  };
  const proven = async (id) => {
    const [hex, mp] = await Promise.all([get(`/tx/${id}/hex`), get(`/tx/${id}/merkle-proof`, true)]);
    return { height: mp.block_height, raw: hex.trim(), index: mp.pos, branch: mp.merkle };
  };
  const coinbases = new Map();
  const coinbase = (height) => {
    if (!coinbases.has(height)) {
      coinbases.set(height, (async () => {
        const hash = (await get(`/block-height/${height}`)).trim();
        return proven((await get(`/block/${hash}/txid/0`)).trim());
      })());
    }
    return coinbases.get(height);
  };
  const tx = await proven(txid);
  const info = q.txInputs(tx.raw);
  if (info.names_claimant) throw new Error("This transaction already names its claimant in an OP_RETURN output, which takes precedence.");
  const parentIds = [...new Set(info.inputs.map((i) => i.txid))];
  const parents = await Promise.all(parentIds.map(async (id) => {
    const p = await proven(id);
    return { tx: p, coinbase: await coinbase(p.height) };
  }));
  return { tx, coinbase: await coinbase(tx.height), parents };
}


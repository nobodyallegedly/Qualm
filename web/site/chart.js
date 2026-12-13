// Small SVG charts for the simulator: a line chart with a crosshair, stacked
// weekly bars, and bars about zero. No library; text goes in via textContent.

const NS = "http://www.w3.org/2000/svg";
const el = (tag, attrs = {}, parent) => {
  const e = document.createElementNS(NS, tag);
  for (const [k, v] of Object.entries(attrs)) e.setAttribute(k, v);
  if (parent) parent.appendChild(e);
  return e;
};
const text = (parent, x, y, s, attrs = {}) => {
  const t = el("text", { x, y, ...attrs }, parent);
  t.textContent = s;
  return t;
};

const M = { top: 14, right: 12, bottom: 26, left: 64 };

function niceMax(v) {
  if (!(v > 0)) return 1;
  const p = Math.pow(10, Math.floor(Math.log10(v)));
  for (const m of [1, 1.5, 2, 2.5, 3, 4, 5, 6, 8, 10]) if (m * p >= v) return m * p;
  return 10 * p;
}

// The frame: an svg sized to its container, horizontal grid, y labels, month ticks.
// A tick count that lands on round numbers for a range from niceMax.
function tickCount(range) {
  const m = Math.round((range / Math.pow(10, Math.floor(Math.log10(range)))) * 10) / 10;
  return { 1: 5, 1.5: 3, 2: 4, 2.5: 5, 3: 3, 4: 4, 5: 5, 6: 3, 8: 4, 10: 5 }[m] || 4;
}

function frame(host, { height = 220, yMin = 0, yMax, yFormat, days, start, ticks, xTicks }) {
  ticks = ticks || (yMin < 0 && yMax > 0 ? 4 : tickCount(yMax - yMin));
  host.textContent = "";
  const width = Math.max(320, host.clientWidth || 640);
  const svg = el("svg", { viewBox: `0 0 ${width} ${height}`, width: "100%", height, class: "chart", role: "img" }, host);
  const defs = el("defs", {}, svg);
  const pat = el("pattern", { id: "hatch", width: 4, height: 4, patternUnits: "userSpaceOnUse", patternTransform: "rotate(45)" }, defs);
  el("rect", { width: 4, height: 4, fill: "#e8ede9" }, pat);
  el("rect", { width: 1.6, height: 4, fill: "#1b2432" }, pat);
  const iw = width - M.left - M.right, ih = height - M.top - M.bottom;
  const x = (i) => M.left + (days <= 1 ? 0 : (i / (days - 1)) * iw);
  const y = (v) => M.top + ih - ((v - yMin) / (yMax - yMin || 1)) * ih;
  const g = el("g", { class: "axis" }, svg);
  for (let k = 0; k <= ticks; k++) {
    const v = yMin + ((yMax - yMin) * k) / ticks;
    el("line", { x1: M.left, x2: M.left + iw, y1: y(v), y2: y(v), class: v === 0 ? "zero" : "grid" }, g);
    text(g, M.left - 8, y(v) + 4, yFormat(v), { "text-anchor": "end" });
  }
  for (const t of xTicks || []) {
    el("line", { x1: x(t.i), x2: x(t.i), y1: M.top + ih, y2: M.top + ih + 4, class: "tick" }, g);
    text(g, x(t.i), height - 6, t.label, { "text-anchor": "middle" });
  }
  if (start) {
    const d0 = new Date(start * 1000);
    for (let m = 1; m <= 12; m++) {
      const d = new Date(Date.UTC(d0.getUTCFullYear(), d0.getUTCMonth() + m, 1));
      const i = Math.round((d.getTime() / 1000 - start) / 86400);
      if (i <= 2 || i >= days - 3) continue;
      el("line", { x1: x(i), x2: x(i), y1: M.top + ih, y2: M.top + ih + 4, class: "tick" }, g);
      if (m % 2 === 1 || iw > 560) text(g, x(i), height - 6, d.toLocaleDateString(undefined, { month: "short", timeZone: "UTC" }), { "text-anchor": "middle" });
    }
  }
  return { svg, x, y, iw, ih, width, height };
}

function tooltip(host) {
  let tip = host.querySelector(".tip");
  if (!tip) {
    tip = document.createElement("div");
    tip.className = "tip";
    tip.hidden = true;
    host.appendChild(tip);
  }
  return {
    show(px, rows, title) {
      tip.textContent = "";
      const h = document.createElement("div");
      h.className = "tip-title";
      h.textContent = title;
      tip.appendChild(h);
      for (const [label, value, cls] of rows) {
        const r = document.createElement("div");
        r.className = "tip-row";
        const k = document.createElement("i");
        k.className = "key " + (cls || "");
        const v = document.createElement("b");
        v.textContent = value;
        const l = document.createElement("span");
        l.textContent = label;
        r.append(k, v, l);
        tip.appendChild(r);
      }
      tip.hidden = false;
      const w = host.clientWidth;
      tip.style.left = Math.min(Math.max(0, px + 14), w - tip.offsetWidth) + "px";
    },
    hide() { tip.hidden = true; },
  };
}

// lineChart draws series of daily values up to `upto`. Each series is
// {label, values, cls, dash}; a null value leaves a gap. `fill` shades the
// band between two series. Without `start`, `xTicks` ([{i, label}]) label
// the x axis and `tipTitle(i)` titles the tooltip. `marks` ([{i, label}])
// draw a labelled vertical rule.
export function lineChart(host, { series, days, start, upto = days - 1, yFormat, tipFormat, label, fill, yMax, yMin = 0, height, ticks, xTicks, tipTitle, marks }) {
  const max = yMax ?? niceMax(Math.max(1e-12, ...series.flatMap((s) => s.values.filter((v) => v != null))));
  const f = frame(host, { height, yMin, yMax: max, yFormat, days, start, ticks, xTicks });
  f.svg.setAttribute("aria-label", label);
  if (fill) {
    const [a, b] = fill.between;
    let d = "";
    for (let i = 0; i <= upto; i++) d += (i ? "L" : "M") + f.x(i) + "," + f.y(a.values[i]);
    for (let i = upto; i >= 0; i--) d += "L" + f.x(i) + "," + f.y(b.values[i]);
    el("path", { d: d + "Z", class: fill.cls }, f.svg);
  }
  for (const s of series) {
    let d = "", pen = false;
    for (let i = 0; i <= upto; i++) {
      if (s.values[i] == null) { pen = false; continue; }
      d += (pen ? "L" : "M") + f.x(i).toFixed(1) + "," + f.y(s.values[i]).toFixed(1);
      pen = true;
    }
    el("path", { d, class: "line " + (s.cls || "") }, f.svg);
  }
  for (const m of marks || []) {
    if (m.i > upto) continue;
    el("line", { x1: f.x(m.i), x2: f.x(m.i), y1: M.top, y2: M.top + f.ih, class: "mark" }, f.svg);
    const left = f.x(m.i) > M.left + f.iw * 0.6;
    text(f.svg, f.x(m.i) + (left ? -6 : 6), M.top + 12, m.label, { "text-anchor": left ? "end" : "start", class: "mark-label" });
  }
  const hair = el("line", { y1: M.top, y2: M.top + f.ih, class: "hair", visibility: "hidden" }, f.svg);
  const tip = tooltip(host);
  const hit = el("rect", { x: M.left, y: 0, width: f.iw, height: f.height, fill: "transparent" }, f.svg);
  const move = (ev) => {
    const r = f.svg.getBoundingClientRect();
    const px = ((ev.clientX - r.left) / r.width) * f.width;
    const i = Math.max(0, Math.min(upto, Math.round(((px - M.left) / f.iw) * (days - 1))));
    hair.setAttribute("x1", f.x(i));
    hair.setAttribute("x2", f.x(i));
    hair.setAttribute("visibility", "visible");
    const rows = series.filter((s) => s.values[i] != null).map((s) => [s.label, tipFormat(s.values[i]), s.cls]);
    tip.show((f.x(i) / f.width) * r.width, rows, tipTitle ? tipTitle(i) : dayLabel(start, i));
  };
  hit.addEventListener("pointermove", move);
  hit.addEventListener("pointerleave", () => { hair.setAttribute("visibility", "hidden"); tip.hide(); });
}

// stackedWeeks draws one bar per week, its segments stacked: weeks is an array
// of {parts: [{label, value, cls}], title}. Bars after `upto` are left out.
export function stackedWeeks(host, { weeks, start, upto = weeks.length - 1, yFormat, tipFormat, label, height }) {
  const max = niceMax(Math.max(1e-12, ...weeks.map((w) => w.parts.reduce((a, p) => a + p.value, 0))));
  const n = weeks.length;
  const f = frame(host, { height, yMax: max, yFormat, days: n * 7, start });
  f.svg.setAttribute("aria-label", label);
  const bw = f.iw / n;
  const tip = tooltip(host);
  weeks.forEach((w, i) => {
    if (i > upto) return;
    const g = el("g", { class: "bar-week" }, f.svg);
    let acc = 0;
    for (const p of w.parts) {
      if (p.value <= 0) continue;
      const y0 = f.y(acc), y1 = f.y(acc + p.value);
      el("rect", { x: M.left + i * bw + 1, y: y1, width: Math.max(1, bw - 2), height: Math.max(0, y0 - y1), class: "seg " + p.cls }, g);
      acc += p.value;
    }
    const hit = el("rect", { x: M.left + i * bw, y: M.top, width: bw, height: f.ih, fill: "transparent", tabindex: 0 }, g);
    const show = () => {
      const r = f.svg.getBoundingClientRect();
      tip.show(((M.left + (i + 0.5) * bw) / f.width) * r.width, w.parts.map((p) => [p.label, tipFormat(p.value), p.cls]), w.title);
      g.classList.add("hover");
    };
    hit.addEventListener("pointermove", show);
    hit.addEventListener("focus", show);
    const hide = () => { tip.hide(); g.classList.remove("hover"); };
    hit.addEventListener("pointerleave", hide);
    hit.addEventListener("blur", hide);
  });
}

// signedWeeks draws one bar per week about zero: gains in ink, losses in red.
export function signedWeeks(host, { values, titles, start, upto = values.length - 1, yFormat, tipFormat, label, tipLabel, height }) {
  const hiMag = Math.max(0, ...values.map((v) => Math.max(0, v)));
  const hi = hiMag > 0 ? niceMax(hiMag) : 0;
  const loMag = Math.max(0, ...values.map((v) => -Math.min(0, v)));
  const lo = loMag > 0 ? -niceMax(loMag) : hi > 0 ? 0 : -1;
  const n = values.length;
  const f = frame(host, { height, yMin: lo, yMax: hi, yFormat, days: n * 7, start });
  f.svg.setAttribute("aria-label", label);
  const bw = f.iw / n;
  el("line", { x1: M.left, x2: M.left + f.iw, y1: f.y(0), y2: f.y(0), class: "zero" }, f.svg);
  const tip = tooltip(host);
  values.forEach((v, i) => {
    if (i > upto) return;
    const y0 = f.y(0), y1 = f.y(v);
    const g = el("g", { class: "bar-week" }, f.svg);
    el("rect", { x: M.left + i * bw + 1, y: Math.min(y0, y1), width: Math.max(1, bw - 2), height: Math.abs(y0 - y1), class: "seg " + (v < 0 ? "q-destroyed" : "q-claimants") }, g);
    const hit = el("rect", { x: M.left + i * bw, y: M.top, width: bw, height: f.ih, fill: "transparent", tabindex: 0 }, g);
    const show = () => {
      const r = f.svg.getBoundingClientRect();
      tip.show(((M.left + (i + 0.5) * bw) / f.width) * r.width, [[tipLabel, tipFormat(v), v < 0 ? "q-destroyed" : "q-claimants"]], titles[i]);
      g.classList.add("hover");
    };
    hit.addEventListener("pointermove", show);
    hit.addEventListener("focus", show);
    const hide = () => { tip.hide(); g.classList.remove("hover"); };
    hit.addEventListener("pointerleave", hide);
    hit.addEventListener("blur", hide);
  });
}

export function dayLabel(start, i) {
  return new Date((start + i * 86400) * 1000).toLocaleDateString(undefined, { day: "numeric", month: "long", year: "numeric", timeZone: "UTC" });
}

"use strict";

// The panel. Polls /api/snapshot every second, /api/period while the Stats
// tab is open, and reads and writes /api/settings. No framework.

const $ = (id) => document.getElementById(id);
const SPARK = 90; // seconds of live history
const spark = []; // [{source: tok/s}], one a second
let snap = null;
let sourceInfo = {}; // id → {label, color}
let settingsView = null;
let periodView = null;
const prefs = load("prefs") || { tab: "overview", period: "week", metric: "cost", dim: "source" };

function load(k) {
  try { return JSON.parse(localStorage.getItem("cs." + k)); } catch { return null; }
}
function save(k, v) {
  try { localStorage.setItem("cs." + k, JSON.stringify(v)); } catch { /* private mode */ }
}

// --- formatting -------------------------------------------------------------

function fmt(v) { return v >= 100 ? v.toFixed(0) : v >= 10 ? v.toFixed(1) : v.toFixed(2); }
let NUMBERS = "metric"; // or "cjk": 万 and 亿
function tokens(n) {
  const a = Math.abs(n);
  if (NUMBERS === "cjk") {
    if (a >= 1e8) return fmt(n / 1e8) + "亿";
    if (a >= 1e4) return fmt(n / 1e4) + "万";
    return String(Math.round(n));
  }
  if (a >= 1e9) return fmt(n / 1e9) + "B";
  if (a >= 1e6) return fmt(n / 1e6) + "M";
  if (a >= 1e3) return fmt(n / 1e3) + "K";
  return String(n);
}
// money is kept in USD; it is shown in the user's currency at their rate
let CUR = { code: "USD", rate: 1, sym: "$" };
function setCurrency(sv) {
  const c = (sv && sv.settings.currency) || {};
  CUR = { code: c.code || "USD", rate: c.rate || 1, sym: ((sv && sv.currencies) || {})[c.code] || "$" };
}
// PRIVATE: privacy mode is on (the app's own answers are already masked)
let PRIVATE = false;
function usd(micro) {
  if (PRIVATE) return CUR.sym + "•••";
  const d = (micro / 1e6) * CUR.rate;
  const whole = CUR.code === "JPY" || CUR.code === "KRW";
  if (d === 0) return CUR.sym + "0";
  if (!whole && d < 0.01) return "<" + CUR.sym + "0.01";
  if (d >= 1000 || whole) return CUR.sym + Math.round(d).toLocaleString();
  return CUR.sym + d.toFixed(2);
}
function usdShort(micro) {
  if (PRIVATE) return CUR.sym + "•••";
  const d = (micro / 1e6) * CUR.rate;
  return d >= 10 ? CUR.sym + Math.round(d).toLocaleString() : usd(micro);
}
// usdCents keeps the cents at any size, for amounts that are compared or
// added up; signed puts a + before a rise.
function usdCents(micro, signed = false) {
  if (PRIVATE) return CUR.sym + "•••";
  const d = (micro / 1e6) * CUR.rate, size = Math.abs(d);
  const digits = CUR.code === "JPY" || CUR.code === "KRW" ? 0 : 2;
  const least = 10 ** -digits;
  const text = size > 0 && size < least / 2 ? "<" + CUR.sym + least
    : CUR.sym + size.toLocaleString(LANG, { minimumFractionDigits: digits, maximumFractionDigits: digits });
  return (d < 0 ? "-" : signed && d > 0 ? "+" : "") + text;
}
function speed(v, unit = true) {
  if (!v || v <= 0) return "—";
  const s = v >= 100 ? v.toFixed(0) : v.toFixed(1);
  return unit ? s + " tok/s" : s;
}
function until(nowMs, atMs) {
  if (!atMs) return "?";
  const s = Math.round((atMs - nowMs) / 1000);
  if (s <= 0) return LANG === "zh-CN" ? "现在" : "now";
  const d = Math.floor(s / 86400), h = Math.floor((s % 86400) / 3600), m = Math.floor((s % 3600) / 60);
  const zh = LANG === "zh-CN";
  if (d) return zh ? `${d} 天 ${h} 小时` : `${d}d ${h}h`;
  if (h) return zh ? `${h} 小时 ${m} 分` : `${h}h ${m}m`;
  if (m) return zh ? `${m} 分钟` : `${m}m`;
  return zh ? `${s} 秒` : `${s}s`;
}
function windowName(w) {
  const k = "window." + w.kind;
  if (t(k) !== k) return t(k);
  const m = w.windowMinutes;
  return m % 1440 === 0 ? `${m / 1440}d` : m % 60 === 0 ? `${m / 60}h` : `${m}m`;
}
function hitRate(cached, input) {
  return input > 0 ? ((cached / input) * 100).toFixed(0) + "%" : "—";
}
function money(usdValue) {
  return usd(usdValue * 1e6);
}
function dayLabel(date, opts) {
  return new Date(date + "T00:00").toLocaleDateString(LANG, opts);
}

function el(tag, cls, text) {
  const e = document.createElement(tag);
  if (cls) e.className = cls;
  if (text !== undefined) e.textContent = text;
  return e;
}
function color(src) { return (sourceInfo[src] && sourceInfo[src].color) || "#85858d"; }
function label(src) { return (sourceInfo[src] && sourceInfo[src].label) || src; }
function dot(src) { return colorDot(color(src)); }
function colorDot(c) {
  const d = el("span", "dot");
  d.style.setProperty("--c", c);
  return d;
}

// --- order and hidden agents ------------------------------------------------
// Settings can put agents first (order) and leave them out of the
// overview's lists (hidden); they are still counted in every total.

function curSettings() { return settingsView ? (desired || settingsView.settings) : {}; }
function shown(src) { return !(curSettings().hidden || []).includes(src); }
// projName is the name a project (its folder's name) is shown under
function projName(p) { return PRIVATE ? p : (p && curSettings().projectAliases?.[p]) || p; }
// byOrder puts the ordered agents first, in their order; the rest keep theirs
function byOrder(list, srcOf) {
  const o = curSettings().order || [];
  if (!o.length) return list;
  const rank = (x) => { const i = o.indexOf(srcOf(x)); return i < 0 ? o.length : i; };
  return list.map((x, i) => [x, i]).sort((a, b) => rank(a[0]) - rank(b[0]) || a[1] - b[1]).map((p) => p[0]);
}

// --- tooltip ----------------------------------------------------------------
// One floating tip for the whole panel. An element gets one with tipText
// (plain text, \n for lines) or tipRich (a function that builds a node).

const tipEl = () => $("tip");
const richTips = new WeakMap();

function tipText(e, text) {
  e.dataset.tip = text;
}
function tipRich(e, build) {
  richTips.set(e, build);
  e.dataset.tip = "";
}

function placeTip(x, y) {
  const tip = tipEl();
  const pad = 8, r = tip.getBoundingClientRect();
  let left = x + 12, top = y + 14;
  if (left + r.width > window.innerWidth - pad) left = Math.max(pad, x - r.width - 12);
  if (top + r.height > window.innerHeight - pad) top = Math.max(pad, y - r.height - 12);
  tip.style.left = left + "px";
  tip.style.top = top + "px";
}

function showTip(content, x, y) {
  const tip = tipEl();
  tip.replaceChildren(typeof content === "string" ? document.createTextNode(content) : content);
  tip.hidden = false;
  placeTip(x, y);
}

function hideTip() {
  tipEl().hidden = true;
}

let tipFor = null;
let mouseX = -1, mouseY = -1;

// retip keeps the tip on what is under the mouse after a redraw replaced
// the element it was for
function retip() {
  if (!tipFor || tipFor.isConnected || tipEl().hidden) return;
  const under = document.elementFromPoint(mouseX, mouseY);
  const next = under && under.closest && under.closest("[data-tip]");
  if (!next) {
    tipFor = null;
    return hideTip();
  }
  tipFor = next;
  const build = richTips.get(next);
  showTip(build ? build() : next.dataset.tip, mouseX, mouseY);
}

document.addEventListener("mouseover", (e) => {
  const target = e.target.closest && e.target.closest("[data-tip]");
  if (!target) return;
  tipFor = target;
  const build = richTips.get(target);
  showTip(build ? build() : target.dataset.tip, e.clientX, e.clientY);
});
document.addEventListener("mousemove", (e) => {
  mouseX = e.clientX;
  mouseY = e.clientY;
  if (tipFor && !tipEl().hidden) placeTip(e.clientX, e.clientY);
});
document.addEventListener("mouseout", (e) => {
  if (!tipFor) return;
  const to = e.relatedTarget && e.relatedTarget.closest && e.relatedTarget.closest("[data-tip]");
  if (to === tipFor) return;
  tipFor = null;
  hideTip();
});
document.addEventListener("scroll", hideTip, true);

// tipRows builds a tip: a title, one row per agent, and a total line
function tipRows(title, rows, total) {
  const box = document.createElement("div");
  const head = el("b", "", title);
  box.append(head);
  for (const r of rows) {
    const row = el("div", "tip-row");
    row.append(r.color ? colorDot(r.color) : dot(r.src), el("span", "", r.name || label(r.src)), el("span", "num", r.a), el("span", "num muted", r.b || ""));
    box.append(row);
  }
  if (total) box.append(el("div", "tip-total", total));
  return box;
}

// --- language and theme -----------------------------------------------------

function applyI18n() {
  for (const e of document.querySelectorAll("[data-i18n]")) e.textContent = t(e.dataset.i18n);
  const repriceMonths = $("price-reprice-months");
  if (repriceMonths.options.length === 1) {
    for (let months = 2; months <= 12; months++) {
      repriceMonths.add(new Option("", String(months)));
    }
  }
  for (const option of repriceMonths.options) {
    option.textContent = t(option.value === "1" ? "priceReprice.month" : "priceReprice.months", { n: option.value });
  }
  // icon buttons: their name for screen readers and the tooltip
  for (const e of document.querySelectorAll("[data-i18n-label]")) {
    e.setAttribute("aria-label", t(e.dataset.i18nLabel));
    tipText(e, t(e.dataset.i18nLabel));
  }
}
function applyTheme(theme) {
  if (theme === "light" || theme === "dark") document.documentElement.dataset.theme = theme;
  else delete document.documentElement.dataset.theme;
}

// --- tabs and segmented controls ---------------------------------------------

const tabs = [...document.querySelectorAll(".tabs [role=tab]")];
const settingsTabs = [...$("settings-tabs").querySelectorAll("[role=tab]")];

function selectTab(group, selected, focus) {
  for (const tab of group) {
    const on = tab === selected;
    tab.setAttribute("aria-selected", on);
    tab.tabIndex = on ? 0 : -1;
    $(tab.getAttribute("aria-controls")).hidden = !on;
    if (on && focus) tab.focus();
  }
}

function showTab(name, focus) {
  const tab = $("tab-" + name) || tabs[0];
  name = tab.id.slice(4);
  selectTab(tabs, tab, focus);
  prefs.tab = name;
  save("prefs", prefs);
  if (name === "stats") refreshPeriod();
  if (name === "settings") {
    refreshSettings();
    refreshBills();
    if (prefs.settingsSection === "data") refreshArchiveManagement();
  }
  if (name === "sessions") refreshSessions();
  refreshICloud();
}

function showSettingsSection(name, focus) {
  const tab = $("settings-tab-" + name) || settingsTabs[0];
  selectTab(settingsTabs, tab, focus);
  prefs.settingsSection = tab.dataset.section;
  save("prefs", prefs);
  if (prefs.tab === "settings" && prefs.settingsSection === "data") refreshArchiveManagement();
}

function bindTabs(group, activate) {
  for (const tab of group) {
    tab.addEventListener("click", () => activate(tab));
    tab.addEventListener("keydown", (e) => {
      const i = group.indexOf(tab);
      const next = e.key === "ArrowRight" ? i + 1 : e.key === "ArrowLeft" ? i - 1 : e.key === "Home" ? 0 : e.key === "End" ? group.length - 1 : null;
      if (next === null) return;
      e.preventDefault();
      activate(group[(next + group.length) % group.length], true);
    });
  }
}

bindTabs(tabs, (tab, focus) => showTab(tab.id.slice(4), focus));
bindTabs(settingsTabs, (tab, focus) => showSettingsSection(tab.dataset.section, focus));

function seg(id, value, onPick) {
  const box = $(id);
  const set = (v) => {
    for (const b of box.querySelectorAll("button")) b.setAttribute("aria-checked", b.dataset.v === v);
  };
  set(value);
  box.addEventListener("click", (e) => {
    const b = e.target.closest("button");
    if (!b) return;
    set(b.dataset.v);
    onPick(b.dataset.v);
  });
}

// --- overview -----------------------------------------------------------------

function drawSpark() {
  const svg = $("spark");
  const n = SPARK - 1;
  const srcs = [...new Set(spark.flatMap((p) => Object.keys(p)))];
  const totals = spark.map((p) => Object.values(p).reduce((a, b) => a + b, 0));
  const max = Math.max(1, ...totals);
  const x = (i) => (((i + SPARK - spark.length) / n) * 120).toFixed(1);
  const y = (v) => (29 - (v / max) * 27).toFixed(1);
  svg.replaceChildren();
  const base = spark.map(() => 0);
  for (const src of srcs) {
    const top = spark.map((p, i) => base[i] + (p[src] || 0));
    let d = "M" + top.map((v, i) => `${x(i)} ${y(v)}`).join(" L");
    d += " L" + base.map((v, i) => `${x(i)} ${y(v)}`).reverse().join(" L") + " Z";
    const path = document.createElementNS("http://www.w3.org/2000/svg", "path");
    path.setAttribute("d", d);
    path.setAttribute("fill", color(src));
    path.setAttribute("opacity", ".75");
    svg.append(path);
    top.forEach((v, i) => (base[i] = v));
  }
}

// hovering the live curve reads it: seconds ago, each agent's speed
$("spark").addEventListener("mousemove", (e) => {
  const svg = $("spark");
  const r = svg.getBoundingClientRect();
  const i = Math.round(((e.clientX - r.left) / r.width) * (SPARK - 1)) - (SPARK - spark.length);
  svg.querySelector(".cursor")?.remove();
  if (i < 0 || i >= spark.length) return hideTip();
  const p = spark[i];
  const x = (((i + SPARK - spark.length) / (SPARK - 1)) * 120).toFixed(1);
  const line = document.createElementNS("http://www.w3.org/2000/svg", "line");
  line.setAttribute("class", "cursor");
  Object.entries({ x1: x, x2: x, y1: 0, y2: 30 }).forEach(([k, val]) => line.setAttribute(k, val));
  svg.append(line);
  const ago = spark.length - 1 - i;
  const rows = Object.entries(p).sort((a, b) => b[1] - a[1]).map(([src, v]) => ({ src, a: speed(v) }));
  const total = Object.values(p).reduce((a, b) => a + b, 0);
  showTip(tipRows(ago ? t("tip.ago", { s: ago }) : t("tip.now"), rows, rows.length > 1 ? `Σ ${speed(total)}` : rows.length ? "" : t("live.idle")), e.clientX, e.clientY);
});
$("spark").addEventListener("mouseleave", () => {
  $("spark").querySelector(".cursor")?.remove();
  hideTip();
});

// cacheBadge is the prompt cache's time left for an idle session that
// writes the cache: m:ss under five minutes, whole minutes above, struck
// through once it lapsed; null when there is none to show.
function cacheBadge(a, nowMs) {
  if (!a.cacheExpiresMs || !nowMs || a.phase === "generating") return null;
  const left = Math.floor((a.cacheExpiresMs - nowMs) / 1000);
  let text, cls = "s-cache";
  if (left <= 0) {
    text = t("cache.gone");
    cls += " gone";
  } else if (left > 300) {
    text = t("cache.min", { m: Math.ceil(left / 60) });
  } else {
    text = t("cache.left", { t: `${Math.floor(left / 60)}:${String(left % 60).padStart(2, "0")}` });
    if (left < 60) cls += " soon";
  }
  const b = el("span", cls, text);
  tipText(b, t(left > 0 ? "cache.tip" : "cache.tipGone", { time: clock(a.cacheExpiresMs) }));
  return { el: b, key: text };
}

function sessionItem(a, nowMs) {
  const li = el("li");
  const entry = a.id ? el("button", "session-row") : li;
  if (a.id) {
    entry.type = "button";
    entry.dataset.session = a.id;
    entry.addEventListener("click", () => openSession(a.id, entry));
    li.append(entry);
  }
  const head = el("span", "s-head");
  head.append(dot(a.source));
  const name = el("span", "s-name", [...new Set([projName(a.project), a.model || label(a.source)].filter(Boolean))].join(" · ") +
    (a.subagent ? " · " + t("sessions.sub") : ""));
  tipText(name, `${label(a.source)}
${projName(a.project) || "?"} · ${a.model || ""}${a.contextWindow ? `
${t("context")} ${tokens(a.context)} / ${tokens(a.contextWindow)}` : ""}
${t("click.open")}`);
  head.append(name, el("span", "phase " + a.phase, t("phase." + a.phase)));
  const cache = cacheBadge(a, nowMs);
  if (cache) head.append(cache.el);
  head.append(el("span", "s-rate", a.phase === "generating" ? speed(a.live || a.speed) : speed(a.speed)));
  entry.append(head);
  if (a.context) {
    const ctx = el("span", "s-ctx");
    const pct = a.contextWindow ? Math.min(100, (a.context / a.contextWindow) * 100) : 0;
    const meter = el("span", "meter" + (pct >= 90 ? " bad" : pct >= 75 ? " warn" : ""));
    const fill = el("i");
    fill.style.width = (a.contextWindow ? pct : 0) + "%";
    fill.style.setProperty("--c", color(a.source));
    meter.append(fill);
    const used = a.contextWindow ? t("context.of", { used: tokens(a.context), limit: tokens(a.contextWindow) }) : tokens(a.context);
    ctx.append(el("span", "", t("context")), meter, el("span", "", used + (a.contextWindow ? ` · ${pct.toFixed(0)}%` : "")));
    entry.append(ctx);
  }
  return li;
}

let overviewSessionsKey = "";
function renderOverviewGlance(s) {
  $("overview-cost-link").disabled = false;
  $("overview-cost").textContent = usd(s.today.costMicro);
  const q = s.menuBar?.tightest;
  $("overview-quota").textContent = q ?
    t(q.stale ? "overview.quotaStale" : "overview.quotaLeft", { tool: label(q.source), p: q.remaining }) : "—";
  let meta = t("overview.quotaNone");
  if (q) {
    const observed = q.observedMs > 0 ? t("overview.quotaObserved", { time: clock(q.observedMs, true) }) : "";
    const name = q.kind === "credits" ? t("window.credits") : q.windowMinutes > 0 ? windowName(q) : "";
    if (q.stale) meta = [name, observed].filter(Boolean).join(" · ");
    else if (q.resetsAtMs > s.nowMs && name) meta = t("overview.quotaReset", { window: name, time: until(s.nowMs, q.resetsAtMs) });
    else meta = [name, observed].filter(Boolean).join(" · ");
  }
  $("overview-quota-meta").textContent = meta;

  const active = (a) => a.phase === "generating" || a.phase === "tools";
  const rows = (s.agents || []).filter((a) => !a.subagent && shown(a.source))
    .sort((a, b) => Number(active(b)) - Number(active(a)) || b.lastMs - a.lastMs).slice(0, 3);
  const key = JSON.stringify([LANG, NUMBERS, rows, rows.map((a) => cacheBadge(a, s.nowMs)?.key)]);
  if (overviewSessionsKey === key) return;
  overviewSessionsKey = key;
  const list = $("overview-sessions");
  const focused = list.contains(document.activeElement) ? document.activeElement.dataset.session : "";
  list.replaceChildren(...rows.map((a) => sessionItem(a, s.nowMs)));
  if (!rows.length) list.append(el("li", "muted small", t("sessions.none")));
  if (focused) [...list.querySelectorAll("button")].find((b) => b.dataset.session === focused)?.focus({ preventScroll: true });
}

function renderOverview(s) {
  renderOverviewGlance(s);
  const point = {};
  for (const [src, v] of Object.entries(s.liveBySource || {})) point[src] = v;
  spark.push(point);
  if (spark.length > SPARK) spark.shift();
  drawSpark();

  $("live").textContent = speed(s.live, false);
  $("speed-title").hidden = !s.title;
  $("speed-title").textContent = s.title || "";
  $("live-cost").hidden = !(s.liveCostPerHour > 0);
  $("live-cost").textContent = t("live.cost", { c: usd(s.liveCostPerHour) });
  $("est").hidden = !(s.liveEstimated > 0.5);
  const ls = $("live-sources");
  ls.replaceChildren();
  const live = Object.entries(s.liveBySource || {}).filter(([src]) => shown(src)).sort((a, b) => b[1] - a[1]);
  if (!live.length) ls.append(el("span", "muted", t("live.idle")));
  for (const [src, v] of live) {
    const sp = el("span");
    sp.append(dot(src), document.createTextNode(`${label(src)} ${speed(v)}`));
    ls.append(sp);
  }
  $("avg").textContent = speed(s.today.avgSpeed);
  $("peak").textContent = speed(s.today.peak);
  if (s.last) {
    $("last").textContent = speed(s.last.speed);
    let d = `${label(s.last.source)} · ${s.last.model || "?"} · ${tokens(s.last.output)} tokens`;
    if (s.last.ttftMs) d += " · " + t("firstToken", { s: (s.last.ttftMs / 1000).toFixed(1) });
    $("last-detail").textContent = d;
  }

  const td = s.today;
  $("t-tokens").textContent = tokens(td.input + td.output);
  $("t-cost").textContent = usd(td.costMicro);
  $("t-req").textContent = td.requests.toLocaleString();
  $("t-msg").textContent = td.messages == null ? "—" : td.messages.toLocaleString();
  tipText($("t-msg").parentElement, t(td.messages == null ? "msg.unknown" : "msg.tip"));
  renderTodayUsual(s.usual);
  $("t-cache").textContent = td.input > 0 ? t("cacheHit.today", { p: hitRate(td.cachedInput, td.input) }) : "";
  const missingPrices = td.pricing.missing;
  $("unpriced").hidden = !missingPrices;
  $("unpriced").textContent = t("priceReview.group.missing", { n: missingPrices });
  $("pending").hidden = !s.pending;
  $("pending").textContent = t("pending", { n: s.pending || 0 });
  renderTodayRows(td);

  const q = $("quotas");
  q.replaceChildren();
  const quotas = byOrder((s.quotas || []).filter((x) => shown(x.source)), (x) => x.source);
  for (const quota of quotas) {
    const box = el("div", "quota");
    const head = el("div", "row between");
    const who = el("span", "row");
    who.append(dot(quota.source), el("strong", "", label(quota.source)));
    head.append(who, el("span", "muted small", (quota.plan || "").replace(/_/g, " ")));
    box.append(head);
    for (const w of quota.windows || []) {
      const pct = Math.max(0, Math.min(100, w.usedPercent));
      const meter = el("div", "meter" + (pct >= 90 ? " bad" : pct >= 70 ? " warn" : ""));
      const fill = el("i");
      fill.style.width = pct + "%";
      fill.style.setProperty("--c", color(quota.source));
      meter.append(fill);
      if (w.pace) {
        const tick = el("span", "exp");
        tick.style.left = `calc(${w.pace.expectedPercent.toFixed(1)}% - 1px)`;
        meter.append(tick);
      }
      const row = el("div", "window");
      row.append(el("span", "", t("quota.used", { w: windowName(w), p: pct.toFixed(0) })),
        el("span", "muted", t("quota.resets", { t: until(s.nowMs, w.resetsAtMs) })));
      box.append(meter, row);
      if (w.pace) box.append(paceLine(w.pace));
    }
    if (quota.reached) box.append(el("p", "small", t("quota.reached")));
    q.append(box);
  }
  $("quota-card").hidden = !quotas.length;

  renderSubs(s);
  renderBudget(s);


}

// paceLine says how a window is used against its time: on, ahead of or
// under pace, and whether it lasts to the reset
function paceLine(p) {
  const d = Math.round(Math.abs(p.deltaPercent));
  let text = p.deltaPercent > 2 ? t("pace.ahead", { p: d }) : p.deltaPercent < -2 ? t("pace.behind", { p: d }) : t("pace.onTrack");
  let cls = p.deltaPercent > 6 ? " ahead" : p.deltaPercent < -2 ? " behind" : "";
  if (p.lastsToReset) text += " · " + t("pace.lasts");
  else {
    text += " · " + t("pace.runsOut", { t: until(0, p.runsOutInMs) });
    cls = " out";
  }
  return el("div", "pace" + cls, text);
}

// renderBudget shows today's and this month's spend against the budgets
function renderBudget(s) {
  const b = (settingsView && settingsView.settings.budget) || {};
  const box = $("budgets");
  box.replaceChildren();
  for (const [key, spent, budget] of [["budget.today", s.today.costMicro, b.daily], ["budget.month", s.monthCostMicro, b.monthly]]) {
    if (!(budget > 0)) continue;
    const pct = (spent / (budget * 1e6)) * 100;
    const row = el("div", "budget");
    const head = el("div", "window");
    head.append(el("span", "", t(key)), el("span", "muted", t("budget.of", { a: usd(spent), b: money(budget) }) + ` · ${pct.toFixed(0)}%`));
    const meter = el("div", "meter" + (pct >= 100 ? " bad" : pct >= 80 ? " warn" : ""));
    const fill = el("i");
    fill.style.width = Math.min(100, pct) + "%";
    meter.append(fill);
    row.append(head, meter);
    box.append(row);
  }
  $("budget-card").hidden = !box.childElementCount;
}

async function refreshAlerts() {
  try {
    const list = await (await fetch("/api/alerts", { cache: "no-store" })).json();
    const ul = $("alert-list");
    ul.replaceChildren();
    for (const a of (list || []).slice(0, 5)) {
      const li = el("li");
      const title = a.kind === "cost-jump" ? el("button", "link", a.title) : el("span", "", a.title);
      if (a.kind === "cost-jump") {
        title.type = "button";
        title.addEventListener("click", showCostAlert);
      }
      li.append(title, el("small", "", `${clock(a.atMs, true)}${a.body ? " · " + a.body : ""}`));
      ul.append(li);
    }
    $("alerts-card").hidden = !ul.childElementCount;
  } catch { /* the next tick tries again */ }
}

// --- service status -----------------------------------------------------------

let statusView = null;
async function refreshStatus(check) {
  try {
    const r = await fetch("/api/status", { method: check ? "POST" : "GET", cache: "no-store" });
    statusView = await r.json();
    renderStatus();
  } catch { /* the next tick tries again */ }
}

function renderStatus() {
  const v = statusView;
  if (!v) return;
  const ul = $("status-list");
  ul.replaceChildren();
  let checked = 0;
  for (const p of v.providers || []) {
    const li = el("li");
    const failing = v.check && p.feed && p.fails > 0;
    const known = p.checkedMs > 0;
    const ind = !v.check || !p.feed || !known ? "none-known" : p.indicator;
    const d = el("span", "sdot " + ind + (failing ? " stale" : ""));
    const name = el("span", "sname", p.name);
    let desc = "";
    if (!p.feed) desc = t("status.linkOnly");
    else if (!v.check) desc = "";
    else if (failing) desc = t("status.unreachable", { n: p.fails, t: clock(p.nextMs) });
    else if (!known) desc = t("status.checking");
    else desc = p.description || t("status." + p.indicator);
    const open = el("button", "mini", "↗");
    open.type = "button";
    open.setAttribute("aria-label", t("status.open", { p: p.name }));
    tipText(open, t("status.open", { p: p.name }));
    open.addEventListener("click", () => post("/api/open", { target: "status:" + p.id }).catch(() => {}));
    const small = el("small", failing ? "warn" : "muted", desc);
    li.append(d, name, small, open);
    const tip = [`${p.name}: ${desc}`];
    if (failing && known) tip.push(t("status.lastKnown", { s: p.description || t("status." + p.indicator), t: clock(p.checkedMs) }));
    if (failing && p.error) tip.push(p.error);
    tipText(li, tip.join("\n"));
    // today's incidents: the open ones first
    if (v.check && p.feed && known) {
      const today = (p.today || []).slice().sort((a, b) => (a.resolved - b.resolved) || (b.startMs - a.startMs));
      const box = el("div", "incidents");
      if (!today.length) box.append(el("span", "muted", t("status.todayNone")));
      for (const inc of today.slice(0, 3)) {
        const row = el(inc.shortlink ? "button" : "span", "incident" + (inc.resolved ? " done" : " open"));
        if (inc.shortlink) {
          row.type = "button";
          row.addEventListener("click", () => post("/api/open", { target: "incident:" + inc.shortlink }).catch(() => {}));
        }
        row.append(el("span", "idot " + (inc.resolved ? "done" : inc.impact || "minor")),
          el("span", "itime", clock(inc.startMs, new Date(inc.startMs).toDateString() !== new Date().toDateString())), el("span", "iname", inc.name),
          el("span", "istate", inc.resolved ? t("status.resolved") : t("status.ongoing")));
        tipText(row, `${inc.name}\n${clock(inc.startMs, true)} · ${inc.resolved ? t("status.resolved") : t("status.ongoing")}${inc.shortlink ? "\n" + t("click.open") : ""}`);
        box.append(row);
      }
      if (today.length > 3) box.append(el("span", "muted", t("status.more", { n: today.length - 3 })));
      li.append(box);
    }
    checked = Math.max(checked, p.checkedMs || 0);
    ul.append(li);
  }
  $("status-card").hidden = !(v.providers || []).length;
  $("status-sub").textContent = !v.check ? t("status.off") : checked ? t("status.checked", { t: clock(checked) }) : t("status.checking");
  $("status-refresh").hidden = !v.check;
  renderStatusPick();
}

// the Settings chips: which providers the overview lists
function renderStatusPick() {
  const v = statusView, sv = settingsView;
  if (!v || !sv) return;
  const st = desired || sv.settings;
  $("set-status-check").checked = !!st.statusCheck;
  $("set-status-auto").checked = !st.statusCustom;
  const box = $("status-pick");
  box.replaceChildren();
  const shown = new Set((v.providers || []).map((p) => p.id));
  const picked = st.statusCustom ? new Set(st.statusProviders || []) : shown;
  for (const p of v.all || []) {
    const b = el("button", "chip", p.name);
    b.type = "button";
    b.setAttribute("aria-pressed", String(picked.has(p.id)));
    b.disabled = !st.statusCustom;
    b.addEventListener("click", () => {
      const next = new Set(picked);
      if (next.has(p.id)) next.delete(p.id);
      else next.add(p.id);
      changeSetting({ statusCustom: true, statusProviders: (v.all || []).map((x) => x.id).filter((id) => next.has(id)) });
      saving.then(() => refreshStatus());
    });
    box.append(b);
  }
}

// renderSubs sets each plan's monthly fee against the last 30 days' API
// price of the agent's use
function renderSubs(s) {
  const box = $("subs");
  box.replaceChildren();
  const fees = (settingsView && settingsView.settings.subscriptions) || {};
  const entries = Object.entries(fees).filter(([, fee]) => fee > 0);
  if (!entries.length) {
    box.append(el("p", "muted small", t("subs.none")));
    return;
  }
  box.append(el("p", "muted small", t("subs.period")));
  let api = 0, paid = 0;
  for (const [src, fee] of entries) {
    const used = ((s.last30BySource || {})[src] || 0) / 1e6;
    api += used;
    paid += fee;
    box.append(subsRow(src, label(src), used, fee));
  }
  if (entries.length > 1) box.append(subsRow("", t("subs.total"), api, paid));
}

function subsRow(src, name, used, fee) {
  const row = el("div", "subs-row");
  const who = el("span", "row");
  if (src) who.append(dot(src));
  who.append(el("span", "", name));
  const x = fee > 0 ? used / fee : 0;
  row.append(who, el("span", "ratio" + (x < 1 ? " low" : ""), x >= 10 ? x.toFixed(0) + "×" : x.toFixed(1) + "×"),
    el("small", "", t("subs.row", { api: money(used), fee: money(fee) })));
  return row;
}

// renderTodayRows splits today's totals by agent, or by model (the top
// ten), as the card's switch says
function renderTodayRows(td) {
  const rows = prefs.todayBy === "model"
    ? (td.byModel || []).filter((r) => shown(r.source)).slice(0, 10)
    : byOrder((td.bySource || []).filter((r) => shown(r.source)), (r) => r.source);
  shareRows($("today-sources"), rows);
}

function rowCost(row) {
  if (row.unpriced > 0 && row.unpriced === row.requests) return "—";
  return usd(row.costMicro) + (row.unpriced ? "*" : "");
}

function shareRows(box, rows) {
  box.replaceChildren();
  const total = rows.reduce((a, r) => a + r.costMicro, 0) || rows.reduce((a, r) => a + r.input + r.output, 0) || 1;
  const byCost = rows.some((r) => r.costMicro > 0);
  for (const r of rows) {
    const row = el("div", "share-row");
    tipText(row, `${r.label}${r.label !== label(r.source) ? " · " + label(r.source) : ""}\n${r.requests.toLocaleString()} ${t("requests")} · ${t("mix.input")} ${tokens(r.input)} · ${t("mix.output")} ${tokens(r.output)}\n${t("cacheHit")} ${hitRate(r.cachedInput, r.input)} · ${t("stats.avg")} ${speed(r.avgSpeed)} · ${rowCost(r)}`);
    const name = el("div", "name");
    name.append(dot(r.source), el("span", "", r.label));
    row.append(name, el("span", "muted", `${tokens(r.input + r.output)} · ${rowCost(r)}`));
    const bar = el("div", "bar");
    const fill = el("i");
    fill.style.width = (((byCost ? r.costMicro : r.input + r.output) / total) * 100).toFixed(1) + "%";
    fill.style.setProperty("--c", color(r.source));
    bar.append(fill);
    row.append(bar);
    box.append(row);
  }
}

// --- sessions -----------------------------------------------------------------

function renderSessions(s) {
  const box = $("session-groups");
  box.replaceChildren();
  const groups = {};
  for (const a of s.agents || []) {
    if (!a.subagent) (groups[a.source] ||= []).push(a);
  }
  for (const [src, list] of byOrder(Object.entries(groups), (g) => g[0])) {
    const card = el("div", "card");
    const head = el("div", "group-head");
    head.append(dot(src), el("span", "", label(src)), el("span", "count", String(list.length)));
    const ul = el("ul", "sessions clickable");
    for (const a of list) ul.append(sessionItem(a, s.nowMs));
    card.append(head, ul);
    box.append(card);
  }
  $("sessions-none").hidden = sessionsRange === "search" || Object.keys(groups).length > 0;
}

function clock(ms, withDate, withSeconds = false) {
  if (!ms) return "—";
  const d = new Date(ms);
  const o = { hour: "2-digit", minute: "2-digit", hour12: false };
  if (withDate) Object.assign(o, { month: "short", day: "numeric" });
  if (withSeconds) o.second = "2-digit";
  return d.toLocaleString(LANG, o);
}

const quotaDialog = $("quota-history");
const quotaWindow = $("quota-history-window");
const quotaDetails = $("quota-history-details");
let quotaWindows = [];
let quotaHistoryRequest;
let quotaHistoryOptions = "";
let quotaHistoryRenderKey = "";

const quotaWindowID = (q) => [q.source, q.kind, q.windowMinutes].join(":");
const quotaPercent = (p) => p.toLocaleString(LANG, { maximumFractionDigits: 2 }) + "%";

function drawQuotaHistory(q, samples) {
  const plot = $("quota-history-plot");
  const reset = q.resetsAtMs;
  const span = q.windowMinutes * 60_000;
  const start = reset - span;
  const x = (ms) => (35 + 316 * (ms - start) / span).toFixed(1);
  const y = (percent) => (115 - 105 * percent / 100).toFixed(1);
  const make = (tag, attrs, text) => {
    const element = document.createElementNS("http://www.w3.org/2000/svg", tag);
    for (const [key, value] of Object.entries(attrs)) element.setAttribute(key, value);
    if (text) element.textContent = text;
    return element;
  };
  plot.replaceChildren();
  for (const value of [100, 50, 0]) {
    plot.append(
      make("line", { x1: x(start), x2: x(reset), y1: y(value), y2: y(value), class: "quota-grid" }),
      make("text", { x: 30, y: Number(y(value)) + 3, "text-anchor": "end", class: "quota-axis" }, value + "%")
    );
  }
  plot.append(make("line", { x1: x(reset), x2: x(reset), y1: y(0), y2: y(100), class: "quota-reset-line" }));
  if (q.runsOutAtMs) {
    const at = x(q.runsOutAtMs);
    plot.append(make("line", { x1: at, x2: at, y1: y(0), y2: y(100), class: "quota-projection" }));
  }
  const maxGap = Math.max(30 * 60_000, span / 32);
  const path = samples.map((sample, i) => {
    const previous = samples[i - 1];
    const join = previous && sample.atMs - previous.atMs <= maxGap && sample.usedPercent >= previous.usedPercent;
    return (join ? "L" : "M") + x(sample.atMs) + " " + y(sample.usedPercent);
  }).join(" ");
  plot.append(make("path", { d: path, class: "quota-reading" }));
  samples.forEach((sample, i) => {
    plot.append(make("circle", { cx: x(sample.atMs), cy: y(sample.usedPercent), r: i === samples.length - 1 ? 3.2 : 1.25, class: "quota-sample" }));
  });
  for (const [id, ms] of [["quota-history-start", start], ["quota-history-end", reset]]) {
    const time = $(id);
    time.dateTime = new Date(ms).toISOString();
    time.textContent = clock(ms, true);
  }
}

function renderQuotaHistory() {
  const q = quotaWindows.find((w) => quotaWindowID(w) === quotaWindow.value);
  $("quota-history-data").hidden = !q;
  if (!q) return;
  const samples = q.samples || [];
  const last = samples[samples.length - 1];
  const forecast = last?.usedPercent >= 100 && !q.stale ? t("quotaHistory.exhausted") :
    q.runsOutAtMs ? clock(q.runsOutAtMs, true) : q.lastsToReset ? t("quotaHistory.lasts") : "—";
  if ($("quota-history-forecast").textContent !== forecast) $("quota-history-forecast").textContent = forecast;

  const key = JSON.stringify([LANG, q.source, q.kind, q.resetsAtMs, samples, q.stale, forecast, quotaDetails.open, q.past, quotaPastAll]);
  if (quotaHistoryRenderKey === key) return;
  quotaHistoryRenderKey = key;
  renderQuotaPast(q);
  $("quota-history-used").textContent = last ? quotaPercent(last.usedPercent) : "—";
  $("quota-history-reset").textContent = clock(q.resetsAtMs, true);
  $("quota-history-note").textContent = t(!last ? "quotaHistory.expired" : q.stale ? "quotaHistory.stale" : "quotaHistory.current",
    { n: samples.length.toLocaleString(LANG), time: clock(q.observedMs, true) });
  $("quota-history-figure").hidden = quotaDetails.hidden = !last;
  if (last) drawQuotaHistory(q, samples);
  $("quota-history-rows").replaceChildren(...(quotaDetails.open ? samples.slice().reverse().map((sample) => {
    const row = el("tr");
    row.append(el("td", "", clock(sample.atMs, true)), el("td", "", quotaPercent(sample.usedPercent)));
    return row;
  }) : []));
}

// the past cycles of a window, newest first, with the gaps between
let quotaPastAll = false;
const QUOTA_PAST_ROWS = 20;
function renderQuotaPast(q) {
  const past = q.past || [];
  $("quota-past").hidden = !past.length;
  if (!past.length) return;
  $("quota-past-sub").textContent = t("quotaPast.sub", { n: past.length.toLocaleString(LANG) });
  const rows = [];
  const shownPast = past.slice().reverse().slice(0, quotaPastAll ? past.length : QUOTA_PAST_ROWS);
  for (const w of shownPast) {
    const tr = el("tr");
    const sameDay = new Date(w.startMs).toDateString() === new Date(w.endMs).toDateString();
    const day = (ms) => new Date(ms).toLocaleDateString(LANG, { month: "numeric", day: "numeric" });
    const when = el("td", "", q.windowMinutes >= 1440 ? day(w.startMs) + "–" + day(w.endMs) :
      clock(w.startMs, true) + "–" + clock(w.endMs, !sameDay));
    if (w.earlyReset) when.append(el("span", "hit", t("quotaPast.early")));
    tr.append(when);
    const peak = el("span", "peak");
    const meter = el("span", "meter" + (w.peakPercent >= 100 ? " bad" : w.peakPercent >= 80 ? " warn" : ""));
    const fill = el("i");
    fill.style.width = Math.min(100, w.peakPercent) + "%";
    meter.append(fill);
    peak.append(meter, quotaPercent(Math.round(w.peakPercent)));
    if (w.peakPercent >= 100) peak.append(el("span", "hit", t("quotaPast.hit")));
    const peakCell = el("td");
    peakCell.append(peak);
    const approx = w.approx ? "≈" : "";
    tr.append(peakCell, el("td", "", w.tokens ? approx + tokens(w.tokens) : "—"), el("td", "", w.costMicro ? approx + usd(w.costMicro) : "—"));
    tipText(tr, [clock(w.startMs, true) + " – " + clock(w.endMs, true),
      w.earlyReset ? t("quotaPast.earlyTip") : "", w.samples < 3 ? t("quotaPast.few", { n: w.samples }) : ""].filter(Boolean).join("\n"));
    rows.push(tr);
    if (w.gapMs >= 3_600_000) {
      const gap = el("tr", "gap");
      const span = until(0, w.gapMs);
      gap.append(el("td", "", w.gapTokens > 0 ? t("quotaPast.noRecord", { d: span, tok: tokens(w.gapTokens) }) : t("quotaPast.idle", { d: span })));
      gap.firstChild.colSpan = 4;
      rows.push(gap);
    }
  }
  $("quota-past-rows").replaceChildren(...rows);
  $("quota-past-more").hidden = quotaPastAll || past.length <= QUOTA_PAST_ROWS;
}
$("quota-past-more").addEventListener("click", () => {
  quotaPastAll = true;
  quotaHistoryRenderKey = "";
  renderQuotaHistory();
});

function quotaHistoryStatus(message) {
  const status = $("quota-history-state");
  if (status.textContent !== message) status.textContent = message;
  status.hidden = !message;
}

async function refreshQuotaHistory(initial) {
  if (quotaHistoryRequest) return;
  const request = new AbortController();
  quotaHistoryRequest = request;
  try {
    const response = await fetch("/api/quota-history", { cache: "no-store", signal: request.signal });
    if (!response.ok) throw new Error(response.status);
    const windows = await response.json();
    if (!quotaDialog.open || request.signal.aborted) return;
    const selected = initial ? (snap?.menuBar?.tightest && quotaWindowID(snap.menuBar.tightest)) : quotaWindow.value;
    const options = JSON.stringify([LANG, windows.map(quotaWindowID)]);
    quotaWindows = windows;
    if (options !== quotaHistoryOptions) {
      quotaHistoryOptions = options;
      quotaWindow.replaceChildren(...windows.map((q) => {
        const option = el("option", "", label(q.source) + " · " + windowName(q));
        option.value = quotaWindowID(q);
        return option;
      }));
    }
    const fallback = windows.find((q) => !q.stale) || windows[0];
    quotaWindow.value = windows.some((q) => quotaWindowID(q) === selected) ? selected : fallback ? quotaWindowID(fallback) : "";
    quotaHistoryStatus(windows.length ? "" : t("quotaHistory.empty"));
    renderQuotaHistory();
  } catch {
    if (request.signal.aborted) return;
    quotaHistoryStatus(t("quotaHistory.error"));
    $("quota-history-data").hidden = true;
  } finally {
    if (quotaHistoryRequest === request) quotaHistoryRequest = undefined;
  }
}

function openQuotaHistory() {
  $("quota-history-data").hidden = true;
  quotaPastAll = false;
  quotaDetails.open = false;
  quotaHistoryStatus(t("quotaHistory.loading"));
  quotaDialog.showModal();
  refreshQuotaHistory(true);
}

function duration(ms) {
  const m = Math.round(ms / 60000);
  if (m < 1) return LANG === "zh-CN" ? "不到 1 分钟" : "<1 min";
  if (m < 60) return LANG === "zh-CN" ? `${m} 分钟` : `${m} min`;
  const h = Math.floor(m / 60), mm = m % 60;
  return LANG === "zh-CN" ? `${h} 小时 ${mm} 分` : `${h}h ${mm}m`;
}

let sessionsRange = "today";
let openSessionId = "";
let searchResults = null, searchController = null;
let sessionController = null, sessionReturnFocus = null;

function sessionDate(daysAgo) {
  const d = new Date();
  d.setDate(d.getDate() - daysAgo);
  const pad = (n) => String(n).padStart(2, "0");
  return [d.getFullYear(), pad(d.getMonth() + 1), pad(d.getDate())].join("-");
}

const globalSearchDialog = $("global-search");
const globalSearchForm = $("global-search-form");
const globalSearchInput = $("global-search-keyword");
const globalSearchResults = $("global-search-results");
const globalSearchTrigger = $("global-search-open");
let globalSearchRequest;

function openGlobalSearch() {
  if (globalSearchDialog.open) {
    globalSearchInput.focus();
    return;
  }
  if (document.querySelector("dialog[open]")) return;
  if (!globalSearchForm.dataset.initialized) {
    globalSearchForm.elements.from.value = sessionDate(6);
    globalSearchForm.elements.to.value = sessionDate(0);
    globalSearchForm.dataset.initialized = "true";
  }
  globalSearchDialog.showModal();
}

function addHighlightedText(element, before, match, after) {
  element.append(before);
  const mark = match ? el("mark", "search-match", match) : null;
  if (mark) element.append(mark);
  element.append(after);
  return mark;
}

function renderGlobalSearchHits(hits) {
  globalSearchResults.replaceChildren(...hits.map((hit) => {
    const item = el("li");
    const result = el("button", "search-hit");
    result.type = "button";
    const heading = el("span", "s-head");
    heading.append(dot(hit.source), el("strong", "s-name", projName(hit.project) || label(hit.source)));
    const info = el("span", "search-hit-meta",
      [label(hit.source), t("session." + hit.role), hit.ms && clock(hit.ms, true)].filter(Boolean).join(" · "));
    const snippet = el("span", "search-hit-preview");
    if (PRIVATE) snippet.textContent = t("privacy.searchHit");
    else addHighlightedText(snippet, hit.before || "", hit.match, hit.after || "");
    result.append(heading, info, snippet);
    result.addEventListener("click", () => {
      globalSearchDialog.close();
      openSession(hit.agent, globalSearchTrigger, undefined, hit);
    });
    item.append(result);
    return item;
  }));
}

async function searchAllSessions(event) {
  event.preventDefault();
  globalSearchRequest?.abort();
  globalSearchRequest = undefined;
  const status = $("global-search-status");
  const query = Object.fromEntries(new FormData(globalSearchForm));
  globalSearchResults.replaceChildren();
  if (query.from && query.to && query.from > query.to) {
    status.textContent = t("sessions.dateError");
    return;
  }
  const request = new AbortController();
  globalSearchRequest = request;
  status.textContent = t("sessions.searching");
  try {
    const { hits, truncated } = await post("/api/sessions/messages/search", query, request.signal);
    if (globalSearchRequest !== request || !globalSearchDialog.open) return;
    renderGlobalSearchHits(hits);
    status.textContent = t(truncated ? "globalSearch.truncated" : hits.length ? "globalSearch.matches" : "globalSearch.empty",
      { n: hits.length });
  } catch (e) {
    if (globalSearchRequest === request) {
      status.textContent = t(e.status === 400 ? "sessions.dateError" : "sessions.searchError");
    }
  } finally {
    if (globalSearchRequest === request) globalSearchRequest = undefined;
  }
}

const searchOnMac = /mac/i.test(navigator.userAgentData?.platform || navigator.platform);
$("global-search-shortcut").textContent = searchOnMac ? "⌘K" : "Ctrl+K";
globalSearchTrigger.setAttribute("aria-keyshortcuts", searchOnMac ? "Meta+K" : "Control+K");
globalSearchTrigger.addEventListener("click", openGlobalSearch);
globalSearchForm.addEventListener("submit", searchAllSessions);
globalSearchDialog.addEventListener("close", () => {
  if (globalSearchDialog.open || !globalSearchRequest) return;
  globalSearchRequest.abort();
  globalSearchRequest = undefined;
  $("global-search-status").textContent = "";
});
document.addEventListener("keydown", (event) => {
  const modifier = searchOnMac ? event.metaKey && !event.ctrlKey : event.ctrlKey && !event.metaKey;
  if (!modifier || event.altKey || event.shiftKey || event.isComposing || event.key.toLowerCase() !== "k") return;
  if (!globalSearchDialog.open && document.querySelector("dialog[open]")) return;
  event.preventDefault();
  if (!event.repeat) openGlobalSearch();
});
globalSearchDialog.addEventListener("keydown", (event) => {
  if (event.isComposing || (event.key !== "ArrowDown" && event.key !== "ArrowUp")) return;
  const buttons = [...globalSearchResults.querySelectorAll("button")];
  if (!buttons.length) return;
  if (event.target === globalSearchInput && event.key === "ArrowDown") {
    event.preventDefault();
    buttons[0].focus();
    return;
  }
  const index = buttons.indexOf(event.target);
  if (index < 0) return;
  event.preventDefault();
  if (event.key === "ArrowUp" && index === 0) globalSearchInput.focus();
  else buttons[Math.min(index + (event.key === "ArrowDown" ? 1 : -1), buttons.length - 1)].focus();
});

function setSessionsRange(range) {
  if (sessionsRange === range) return;
  searchController?.abort();
  searchController = null;
  sessionsRange = range;
  const search = range === "search";
  $("session-search").hidden = !search;
  $("session-groups").hidden = search;
  $("sessions-none").hidden = search || $("session-groups").children.length > 0;
  if (search && !$("session-search").dataset.initialized) {
    $("session-search").elements.from.value = sessionDate(6);
    $("session-search").elements.to.value = sessionDate(0);
    $("session-search").dataset.initialized = "true";
  }
  $("session-list").replaceChildren();
  if (search) {
    $("session-search-status").textContent = searchResults === null ?
      t("sessions.searchScope") : t("sessions.matches", { n: searchResults.length });
    if (searchResults !== null) renderSessionList(searchResults);
    retip();
    return;
  }
  refreshSessions();
}

async function refreshSessions() {
  if (openSessionId || sessionsRange === "search") return;
  const range = sessionsRange;
  try {
    const r = await fetch("/api/sessions?since=" + range, { cache: "no-store" });
    const list = await r.json();
    if (sessionsRange !== range || openSessionId) return;
    renderSessionList(list);
    retip();
  } catch { /* the next tick tries again */ }
}

async function searchSessions(event) {
  event.preventDefault();
  const q = Object.fromEntries(new FormData(event.currentTarget));
  searchController?.abort();
  searchController = null;
  searchResults = null;
  const status = $("session-search-status");
  $("session-list").replaceChildren();
  if (q.from && q.to && q.from > q.to) {
    status.textContent = t("sessions.dateError");
    return;
  }
  const controller = new AbortController();
  searchController = controller;
  status.textContent = t("sessions.searching");
  try {
    const list = await post("/api/sessions/search", q, controller.signal);
    if (searchController !== controller) return;
    searchResults = list;
    status.textContent = t("sessions.matches", { n: list.length });
    renderSessionList(list);
    retip();
  } catch (e) {
    if (searchController === controller) status.textContent = t(e.status === 400 ? "sessions.dateError" : "sessions.searchError");
  } finally {
    if (searchController === controller) searchController = null;
  }
}

function renderSessionList(list) {
  const ul = $("session-list");
  const focused = ul.contains(document.activeElement) ? document.activeElement.dataset.sessionId : "";
  ul.replaceChildren();
  const multiDay = sessionsRange !== "today";
  for (const s of list) {
    const li = el("li");
    const button = el("button", "session-row");
    button.type = "button";
    button.dataset.sessionId = s.agent;
    const head = el("span", "s-head");
    head.append(dot(s.source), el("span", "s-name", `${projName(s.project) || "?"} · ${s.model || s.label}${s.subagent ? " · " + t("sessions.sub") : ""}`),
      el("span", "phase " + s.phase, t("phase." + s.phase)), el("span", "s-rate", usd(s.costMicro)));
    const sub = el("span", "s-sub");
    sub.append(el("span", "", `${s.requests} ${t("requests")} · ${tokens(s.input + s.output)} · ${speed(s.avgSpeed)}`),
      el("span", "", `${clock(s.firstMs, multiDay)} – ${clock(s.lastMs, false)}`));
    button.append(head, sub);
    tipText(button, `${s.label} · ${projName(s.project) || "?"}\n${s.model || ""}\n${t("click.open")}`);
    button.addEventListener("click", () => openSession(s.agent, button));
    li.append(button);
    ul.append(li);
    if (focused === s.agent) button.focus({ preventScroll: true });
  }
  if (!list.length) ul.append(el("li", "muted small", t("sessions.noneToday")));
}

let sdRows = [], sdAll = false, lastDetail = null;
let conversationController = null, conversationHit, sessionMessages = [];
let shownMessageStart = 0, shownMessageEnd = 0;

function sessionStatus(key, args) {
  const status = $("sd-action-status");
  status.hidden = !key;
  status.textContent = key ? t(key, args) : "";
}

function closeConversation() {
  conversationController?.abort();
  conversationController = null;
  sessionMessages = [];
  conversationHit = undefined;
  shownMessageStart = shownMessageEnd = 0;
  $("sd-messages").replaceChildren();
  $("sd-message-prev").hidden = $("sd-message-more").hidden = true;
  $("sd-transcript").hidden = true;
  $("sd-conversation").setAttribute("aria-expanded", "false");
  $("sd-conversation").dataset.i18n = "session.conversation";
  $("sd-conversation").textContent = t("session.conversation");
}

let sessionReturnTab = "";

async function openSession(id, trigger, scopedDetail, messageHit) {
  if (!id) return;
  sessionReturnTab = prefs.tab === "sessions" ? "" : prefs.tab;
  if (prefs.tab !== "sessions") showTab("sessions");
  sessionController?.abort();
  const controller = new AbortController();
  sessionController = controller;
  sessionReturnFocus = trigger;
  openSessionId = id;
  lastDetail = null;
  $("session-list-view").hidden = true;
  $("session-detail").hidden = false;
  $("session-back").focus();
  $("sd-title").textContent = t("session.loading");
  $("sd-dot").style.setProperty("--c", color(""));
  $("sd-meta").textContent = "";
  $("sd-from").textContent = "";
  for (const key of ["tokens", "cost", "req", "speed"]) $("sd-" + key).textContent = "—";
  $("sd-requests").hidden = true;
  $("sd-children").hidden = true;
  $("sd-children").open = false;
  $("sd-child-list").replaceChildren();
  $("sd-actions").hidden = true;
  for (const id of ["sd-export", "sd-project"]) $(id).disabled = false;
  sessionStatus();
  closeConversation();
  if (scopedDetail) {
    renderSessionDetail(scopedDetail);
    return;
  }
  try {
    const r = await fetch("/api/session?id=" + encodeURIComponent(id), { cache: "no-store", signal: controller.signal });
    if (!r.ok) throw new Error();
    const detail = await r.json();
    if (sessionController !== controller) return;
    renderSessionDetail(detail);
    if (messageHit && detail.transcript) await openConversation(messageHit);
    else if (messageHit) sessionStatus("globalSearch.unavailable");
  } catch {
    if (sessionController === controller) {
      $("sd-title").textContent = t("session.detailError");
      if (messageHit) sessionStatus("globalSearch.unavailable");
    }
  }
}

function closeSession() {
  sessionController?.abort();
  sessionController = null;
  closeConversation();
  openSessionId = "";
  lastDetail = null;
  $("session-detail").hidden = true;
  $("session-list-view").hidden = false;
  const returnTab = sessionReturnTab;
  sessionReturnTab = "";
  if (returnTab) showTab(returnTab);
  if (sessionReturnFocus?.isConnected) sessionReturnFocus.focus({ preventScroll: true });
  else $(returnTab === "stats" ? "d-cost" : "tab-" + (returnTab || "sessions")).focus();
  sessionReturnFocus = null;
  if (!returnTab) refreshSessions();
}

function renderSessionDetail(d) {
  lastDetail = d;
  const s = d.session;
  $("sd-dot").style.setProperty("--c", color(s.source));
  $("sd-title").textContent = `${s.label} · ${projName(s.project) || "?"}`;
  $("sd-meta").textContent = `${s.model || ""}${s.subagent ? " · " + t("sessions.sub") : ""} · ` +
    t("session.span", { from: clock(s.firstMs, true), to: clock(s.lastMs, true), d: duration(s.lastMs - s.firstMs) }) +
    (s.contextWindow ? ` · ${t("context")} ${tokens(s.context)} / ${tokens(s.contextWindow)}` : "");
  $("sd-tokens").textContent = tokens(s.input + s.output);
  $("sd-cost").textContent = usd(s.costMicro) + (s.unpriced ? "*" : "");
  $("sd-req").textContent = String(s.requests);
  $("sd-speed").textContent = speed(s.avgSpeed);
  $("sd-from").textContent = t(d.from === "attribution" ? "costSessions.scoped" : d.from === "log" ? "session.from.log" : "session.from.memory") +
    (s.unpriced ? " " + t("unpriced", { n: s.unpriced }) : "");
  $("sd-conversation").hidden = !d.transcript;
  $("sd-export").hidden = !d.transcript;
  $("sd-project").hidden = !d.projectDir;
  $("sd-actions").hidden = !d.transcript && !d.projectDir;
  sdRows = (d.requests || []).slice().reverse();
  sdAll = false;
  const children = d.children || [];
  const requestTitle = children.length ? "session.mainRequests" : "session.requests";
  $("sd-requests-title").dataset.i18n = requestTitle;
  $("sd-requests-title").textContent = t(requestTitle);
  $("sd-requests").hidden = sdRows.length === 0;
  drawSessionChart(d.requests || []);
  renderRequestRows();
  renderSessionChildren(children);
}

function renderSessionChildren(children) {
  const list = $("sd-child-list");
  const openChildren = new Set([...list.querySelectorAll("details[open]")].map((node) => node.dataset.agent));
  list.replaceChildren();
  $("sd-children").hidden = !children.length;
  $("sd-children-title").textContent = t("session.children", { n: children.length });
  for (const [index, child] of children.entries()) {
    const session = child.session;
    const details = el("details", "session-child");
    details.dataset.agent = session.agent;
    const summary = el("summary");
    summary.append(el("span", "session-child-name", t("session.childName", {
      n: index + 1, model: session.model || session.label || "—",
    })), el("span", "muted small session-child-totals", t("session.childTotals", {
      requests: session.requests.toLocaleString(LANG),
      tokens: tokens(session.input + session.output),
      cost: usd(session.costMicro) + (session.unpriced ? "*" : ""),
    })));
    const span = el("p", "muted small", t("session.span", {
      from: clock(session.firstMs, true), to: clock(session.lastMs, true),
      d: duration(Math.max(0, session.lastMs - session.firstMs)),
    }));
    if (session.unpriced) span.append(" · " + t("unpriced", { n: session.unpriced }));
    const content = el("div", "session-child-content");
    content.append(span);
    const requests = (child.requests || []).slice().reverse();
    let rendered = false;
    const render = () => {
      if (rendered || !details.open) return;
      rendered = true;
      if (!requests.length) {
        content.append(el("p", "muted small", t("session.childEmpty")));
        return;
      }
      const table = el("table", "rows session-child-requests");
      const more = el("button", "link small-link", t("table.more", { n: requests.length }));
      more.type = "button";
      more.hidden = requests.length <= 50;
      let all = false;
      renderRequestTable(table, requests.slice(0, 50), true);
      more.addEventListener("click", () => {
        all = !all;
        renderRequestTable(table, all ? requests : requests.slice(0, 50), true);
        more.textContent = all ? t("table.less") : t("table.more", { n: requests.length });
        retip();
      });
      content.append(table, more);
      retip();
    };
    details.addEventListener("toggle", render);
    details.append(summary, content);
    list.append(details);
    details.open = openChildren.has(session.agent);
    render();
  }
}

function appendMessageRange(start, end, prepend = false) {
  const list = $("sd-messages");
  const fragment = document.createDocumentFragment();
  let target = null;
  for (const m of sessionMessages.slice(start, end)) {
    const item = el("li", "session-message " + m.role);
    const meta = el("div", "row between");
    meta.append(el("strong", "", t("session." + m.role)));
    if (m.ms) meta.append(el("span", "muted", clock(m.ms, true)));
    const text = el("pre", "transcript-text");
    if (conversationHit && m.anchor === conversationHit.anchor) {
      item.classList.add("message-hit");
      const term = conversationHit.match;
      const index = term ? m.text.indexOf(term) : -1;
      target = index >= 0 ? addHighlightedText(text, m.text.slice(0, index), term, m.text.slice(index + term.length)) : item;
      target.tabIndex = -1;
    } else {
      text.textContent = m.text;
    }
    item.append(meta, text);
    fragment.append(item);
  }
  if (prepend) list.prepend(fragment);
  else list.append(fragment);
  return target;
}

function updateMessagePaging() {
  $("sd-messages").start = shownMessageStart + 1;
  const earlier = $("sd-message-prev");
  earlier.hidden = shownMessageStart === 0;
  earlier.textContent = t("globalSearch.earlier", { n: shownMessageStart });
  const later = $("sd-message-more");
  later.hidden = shownMessageEnd === sessionMessages.length;
  later.textContent = t("session.moreMessages", { n: sessionMessages.length - shownMessageEnd });
}

function showEarlierMessages() {
  const list = $("sd-messages");
  const first = list.firstElementChild;
  const top = first?.getBoundingClientRect().top;
  const start = Math.max(0, shownMessageStart - 30);
  appendMessageRange(start, shownMessageStart, true);
  shownMessageStart = start;
  updateMessagePaging();
  if (first) window.scrollBy(0, first.getBoundingClientRect().top - top);
}

function showMoreMessages() {
  const end = Math.min(shownMessageEnd + 30, sessionMessages.length);
  appendMessageRange(shownMessageEnd, end);
  shownMessageEnd = end;
  updateMessagePaging();
}

function toggleConversation() {
  if ($("sd-conversation").getAttribute("aria-expanded") === "true") {
    closeConversation();
    sessionStatus();
  } else {
    openConversation();
  }
}

async function openConversation(hit) {
  const button = $("sd-conversation");
  const controller = new AbortController();
  conversationController?.abort();
  conversationController = controller;
  conversationHit = hit;
  button.setAttribute("aria-expanded", "true");
  button.dataset.i18n = "session.hideConversation";
  button.textContent = t("session.hideConversation");
  sessionStatus("session.loading");
  try {
    const r = await fetch("/api/session/conversation?id=" + encodeURIComponent(openSessionId), {
      cache: "no-store", signal: controller.signal,
    });
    if (!r.ok) throw new Error();
    const messages = await r.json();
    if (conversationController !== controller) return;
    sessionMessages = messages;
    const index = hit ? messages.findIndex((m) => m.anchor === hit.anchor) : -1;
    shownMessageStart = index < 0 ? 0 : Math.max(0, index - 12);
    shownMessageEnd = Math.min(shownMessageStart + 30, messages.length);
    $("sd-transcript").hidden = false;
    $("sd-messages").replaceChildren();
    const target = appendMessageRange(shownMessageStart, shownMessageEnd);
    updateMessagePaging();
    sessionStatus(hit && index < 0 ? "globalSearch.unavailable" : "");
    if (target) {
      target.focus({ preventScroll: true });
      target.scrollIntoView({ block: "center" });
    }
  } catch {
    if (conversationController !== controller) return;
    closeConversation();
    sessionStatus(hit ? "globalSearch.unavailable" : "session.actionError");
  }
}

async function sessionAction(action, button) {
  const current = sessionController;
  if (!openSessionId || !current) return;
  button.disabled = true;
  sessionStatus("session.loading");
  try {
    const result = await post("/api/session/" + action, { id: openSessionId });
    if (sessionController !== current) return;
    if (action === "export") sessionStatus("session.saved", { p: result.path });
    else sessionStatus();
  } catch (e) {
    if (sessionController === current) sessionStatus(action === "project" && e.status === 404 ? "session.projectMissing" : "session.actionError");
  } finally {
    if (sessionController === current) button.disabled = false;
  }
}

// drawSessionChart: one bar per request, height = output tokens, shade =
// speed; the request's numbers on hover
function drawSessionChart(rq) {
  const svg = $("sd-chart");
  svg.replaceChildren();
  if (!rq.length) return;
  const n = rq.length, W = 360, H = 60;
  const max = Math.max(1, ...rq.map((q) => q.output));
  const fast = Math.max(1, ...rq.map((q) => q.speed || 0));
  const bw = W / n;
  rq.forEach((q, i) => {
    const h = Math.max(1, (q.output / max) * (H - 4));
    const g = document.createElementNS("http://www.w3.org/2000/svg", "g");
    const hit = document.createElementNS("http://www.w3.org/2000/svg", "rect");
    Object.entries({ x: i * bw, y: 0, width: bw, height: H, fill: "transparent" }).forEach(([k, v]) => hit.setAttribute(k, v));
    const bar = document.createElementNS("http://www.w3.org/2000/svg", "rect");
    Object.entries({ x: i * bw + bw * 0.1, y: H - h, width: Math.max(bw * 0.8, 0.6), height: h, rx: 1 }).forEach(([k, v]) => bar.setAttribute(k, v));
    bar.setAttribute("fill", "var(--accent)");
    bar.setAttribute("opacity", q.speed ? (0.35 + 0.65 * (q.speed / fast)).toFixed(2) : "0.25");
    g.append(hit, bar);
    tipText(g, requestTip(q));
    svg.append(g);
  });
}

// recordedLine compares the token-priced cost with the one the tool logged
function recordedLine(q) {
  if (!q.calculatedMicro) return t("cost.recordedOnly", { rec: usd(q.recordedMicro) });
  const d = q.recordedMicro - q.calculatedMicro;
  return t("cost.compare", { calc: usd(q.calculatedMicro), rec: usd(q.recordedMicro), diff: (d > 0 ? "+" : d < 0 ? "−" : "±") + usd(Math.abs(d)) });
}

function requestTip(q) {
  const lines = [`${clock(q.endMs, true)} · ${q.model || "?"}${q.effort ? " · " + effortName(q.effort) : ""}${q.fast ? " · fast" : ""}`,
    `${t("mix.input")} ${tokens(q.input)} (${t("mix.cacheRead")} ${tokens(q.cachedInput)}, ${t("mix.cacheWrite")} ${tokens(q.cacheWrite)})`,
    `${t("mix.output")} ${tokens(q.output)}${q.reasoning ? ` (reasoning ${tokens(q.reasoning)})` : ""}`,
    `${speed(q.speed)}${q.ttftMs ? ` · ${t("col.ttft")} ${(q.ttftMs / 1000).toFixed(1)}s` : ""} · ${q.priced ? usd(q.costMicro) : t("unpricedShort")}`];
  if (q.recordedMicro) lines.push(recordedLine(q));
  return lines.join("\n");
}

function renderRequestRows() {
  renderRequestTable($("sd-rows"), sdAll ? sdRows : sdRows.slice(0, 50), sessionsRange !== "today");
  const more = $("sd-more");
  more.hidden = sdRows.length <= 50;
  more.textContent = sdAll ? t("table.less") : t("table.more", { n: sdRows.length });
}

function renderRequestTable(table, requests, withDate) {
  table.replaceChildren();
  const head = el("tr");
  for (const k of ["col.time", "col.in", "col.out", "col.speed", "col.ttft", "col.cost"]) {
    const th = el("th", "", t(k));
    th.scope = "col";
    head.append(th);
  }
  table.append(head);
  for (const q of requests) {
    const tr = el("tr");
    tr.append(el("td", "", clock(q.endMs, withDate)), el("td", "muted", tokens(q.input)), el("td", "", tokens(q.output)),
      el("td", "muted", speed(q.speed, false)), el("td", "muted", q.ttftMs ? (q.ttftMs / 1000).toFixed(1) + "s" : "—"),
      el("td", "", q.priced ? usd(q.costMicro) : "—"));
    tipText(tr, requestTip(q));
    table.append(tr);
  }
}

// --- stats --------------------------------------------------------------------

let focus = "";
let lastPeriodText = "";
let periodFetch = null;
let statsPricing = null;
const emptyPricingCounts = { missing: 0, backfill: 0, noPublicRate: 0 };
const costAttribution = { open: false, error: false, dim: "project", all: false, rendered: "" };

async function refreshPeriod(force) {
  const q = "/api/period?p=" + encodeURIComponent(prefs.period) +
    (focus ? "&focus=" + encodeURIComponent(focus) : "") + (costAttribution.open ? "&attribution=1" : "");
  if (!force && periodFetch?.key === q) return;
  periodFetch?.controller.abort();
  const controller = new AbortController();
  periodFetch = { key: q, controller };
  try {
    const r = await fetch(q, { cache: "no-store", signal: controller.signal });
    if (!r.ok) throw new Error(r.statusText);
    const text = await r.text();
    if (controller.signal.aborted) return;
    if (force || text !== lastPeriodText || costAttribution.error) {
      periodView = JSON.parse(text);
      lastPeriodText = text;
      costAttribution.error = false;
      renderStats();
      retip();
    }
    refreshStatsPricing();
    refreshICloud();
  } catch {
    if (!controller.signal.aborted && costAttribution.open) {
      costAttribution.error = true;
      renderCostAttribution();
    }
  } finally {
    if (periodFetch?.controller === controller) periodFetch = null;
  }
}

function renderCostAttribution() {
  const state = costAttribution;
  const v = periodView?.period === prefs.period ? periodView : null;
  const button = $("d-cost");
  if (v?.prev?.costMicro === 0 && v.costMicro > 0) button.textContent = t("attribution.new");
  if (state.open && v?.prev && !button.textContent) button.textContent = t("attribution.title");
  button.disabled = !v?.prev || !button.textContent;
  if (button.disabled) button.removeAttribute("aria-label");
  else button.setAttribute("aria-label", t("attribution.trigger", { value: button.textContent }));
  if (prefs.period === "all" || (v && button.disabled)) state.open = false;
  button.setAttribute("aria-expanded", state.open);
  $("cost-attribution").hidden = !state.open;
  if (!state.open) return;

  const data = v?.attribution;
  const dim = data?.toolOnly ? "source" : state.dim;
  const rows = data?.[{ source: "bySource", model: "byModel", project: "byProject" }[dim]] || [];
  const signature = JSON.stringify([v?.period, v?.from, v?.to, v?.prev?.from, v?.prev?.to,
    v?.costMicro, v?.prev?.costMicro, state.error, Boolean(data), Boolean(data?.toolOnly),
    rows, dim, state.all, LANG, CUR.code, CUR.rate]);
  if (state.rendered === signature) return;
  state.rendered = signature;

  const net = v?.prev ? v.costMicro - v.prev.costMicro : 0;
  const netLabel = $("cost-attribution-delta");
  netLabel.textContent = v?.prev ? usdCents(net, true) : "";
  netLabel.className = net ? "delta " + (net > 0 ? "up" : "down") : "";
  const range = (p) => p.from === p.to ? p.from : p.from + " – " + p.to;
  $("cost-attribution-range").textContent = v?.prev ?
    t("attribution.ranges", { after: range(v), before: range(v.prev) }) : "";
  for (const b of $("cost-attribution-dim").querySelectorAll("button")) {
    b.disabled = !data || (data.toolOnly && b.dataset.v !== "source");
    b.setAttribute("aria-checked", b.dataset.v === dim);
  }

  const message = state.error ? "attribution.failed" : !data ? "attribution.loading" :
    data.toolOnly ? "attribution.toolOnly" : !rows.length ? "attribution.empty" : "";
  const status = $("cost-attribution-status");
  if (status.textContent !== (message ? t(message) : "")) status.textContent = message ? t(message) : "";
  status.hidden = !message;

  const list = $("cost-attribution-rows");
  const opened = new Set([...list.querySelectorAll("details[open]")].map((node) => node.dataset.key));
  const active = list.contains(document.activeElement) ? document.activeElement.closest("details")?.dataset.key : null;
  const content = document.createDocumentFragment();
  let clipped = false;
  for (const [key, matches] of [
    ["attribution.increases", rows.filter((row) => row.deltaMicro > 0)],
    ["attribution.decreases", rows.filter((row) => row.deltaMicro < 0)],
  ]) {
    if (!matches.length) continue;
    clipped ||= matches.length > 5;
    content.append(el("h3", "", t(key)));
    for (const row of state.all ? matches : matches.slice(0, 5)) {
      const item = costDriver(row, dim);
      item.open = opened.has(item.dataset.key);
      content.append(item);
    }
  }
  list.replaceChildren(content);
  if (active) {
    [...list.querySelectorAll("details")].find((item) => item.dataset.key === active)
      ?.querySelector("summary").focus({ preventScroll: true });
  }
  const more = $("cost-attribution-more");
  more.hidden = !clipped;
  more.textContent = state.all ? t("table.less") : t("table.more", { n: rows.length });
}

function costDriver(row, dim) {
  const item = el("details", "cost-driver");
  item.dataset.key = JSON.stringify([dim, row.name, row.source]);
  const summary = el("summary");
  const line = el("span", "cost-driver-line");
  const name = el("span", "cost-driver-name", dim === "source" ? label(row.source) : row.name || "—");
  if (dim !== "source") name.append(el("small", "", label(row.source)));
  line.append(name, el("strong", "cost-driver-value delta " + (row.deltaMicro > 0 ? "up" : "down"),
    usdCents(row.deltaMicro, true)));
  summary.append(line);

  const table = el("table", "cost-driver-metrics");
  const head = table.createTHead().insertRow();
  for (const heading of ["", "attribution.before", "attribution.after", "attribution.change"]) {
    const cell = el("th", "", heading ? t(heading) : "");
    cell.scope = "col";
    head.append(cell);
  }
  const number = new Intl.NumberFormat(LANG);
  const signed = new Intl.NumberFormat(LANG, { signDisplay: "exceptZero", maximumFractionDigits: 1 });
  const percent = new Intl.NumberFormat(LANG, { style: "percent", maximumFractionDigits: 1 });
  const before = row.before, after = row.after;
  const cache = (value) => value == null ? "—" : percent.format(value / 100);
  const cacheDiff = before.cacheHit == null || after.cacheHit == null ? "—" :
    t("attribution.points", { n: signed.format(after.cacheHit - before.cacheHit) });
  const body = table.createTBody();
  for (const [metric, previous, current, change] of [
    ["stats.cost", usdCents(before.costMicro), usdCents(after.costMicro), usdCents(row.deltaMicro, true)],
    ["stats.requests", number.format(before.requests), number.format(after.requests), signed.format(after.requests - before.requests)],
    ["stats.tokens", number.format(before.tokens), number.format(after.tokens), signed.format(after.tokens - before.tokens)],
    ["cacheHit", cache(before.cacheHit), cache(after.cacheHit), cacheDiff],
  ]) {
    const tr = body.insertRow();
    const cell = el("th", "", t(metric));
    cell.scope = "row";
    tr.append(cell, el("td", "", previous), el("td", "", current), el("td", "", change));
  }
  item.append(summary, table);
  const sessions = el("div", "row price-review-controls");
  for (const [before, cost] of [[false, row.after.costMicro], [true, row.before.costMicro]]) {
    if (cost <= 0) continue;
    const button = el("button", "link small-link", t(before ? "costSessions.before" : "costSessions.after"));
    button.type = "button";
    button.setAttribute("aria-haspopup", "dialog");
    button.addEventListener("click", () => showCostSessions(row, dim, before, button));
    sessions.append(button);
  }
  item.append(sessions);
  return item;
}

function showCostAlert() {
  prefs.period = "day";
  focus = "";
  costAttribution.open = true;
  costAttribution.error = costAttribution.all = false;
  for (const b of $("period").querySelectorAll("button")) b.setAttribute("aria-checked", b.dataset.v === "day");
  renderCostAttribution();
  showTab("stats");
  $("cost-attribution-title").focus();
}

function openCostAlertLink() {
  if (location.hash !== "#cost-jump") return;
  history.replaceState(null, "", location.pathname + location.search);
  showCostAlert();
}

let costSessionsRequest;
async function showCostSessions(row, dimension, before, trigger) {
  const dialog = $("cost-sessions");
  const list = $("cost-sessions-list");
  const status = $("cost-sessions-status");
  const period = prefs.period;
  const v = before ? periodView?.prev : periodView;
  const name = dimension === "source" ? label(row.source) : row.name;
  $("cost-sessions-context").textContent = v ? name + " · " + (v.from === v.to ? v.from : v.from + " – " + v.to) : name;
  list.replaceChildren();
  status.textContent = t("costSessions.loading");
  hideTip();
  if (!dialog.open) dialog.showModal();
  costSessionsRequest?.abort();
  const request = new AbortController();
  costSessionsRequest = request;
  try {
    const details = await post("/api/sessions/cost", { period, dimension, name: row.name, source: row.source, before }, request.signal);
    if (costSessionsRequest !== request || request.signal.aborted) return;
    status.textContent = t(details.length ? "costSessions.note" : "costSessions.empty");
    for (const detail of details) {
      const s = detail.session;
      const li = el("li");
      const button = el("button", "session-row");
      button.type = "button";
      const head = el("span", "row between");
      head.append(el("span", "", [projName(s.project), s.model].filter(Boolean).join(" · ") || s.label),
        el("strong", "", usd(s.costMicro)));
      button.append(head, el("small", "muted", clock(s.lastMs, true) + " · " + s.requests.toLocaleString() + " " + t("requests")));
      button.addEventListener("click", () => {
        dialog.close();
        openSession(s.agent, trigger, detail);
      });
      li.append(button);
      list.append(li);
    }
  } catch {
    if (costSessionsRequest === request && !request.signal.aborted) status.textContent = t("costSessions.failed");
  }
}
$("cost-sessions").addEventListener("close", ({ currentTarget }) => {
  if (!currentTarget.open) costSessionsRequest?.abort();
});

function renderStatsPricing() {
  const counts = statsPricing?.counts;
  const v = periodView;
  const unrecorded = v?.costMode === "recorded" ? v.requests - (v.recorded || 0) : 0;
  $("stats-unrecorded").hidden = unrecorded <= 0;
  if (unrecorded > 0) $("stats-unrecorded").textContent = t("cost.unrecorded", { n: unrecorded.toLocaleString(LANG) });
  $("stats-unpriced").hidden = !(counts?.missing || counts?.backfill);
  for (const [id, count] of [
    ["stats-pricing-missing", counts?.missing],
    ["stats-pricing-backfill", counts?.backfill],
    ["stats-pricing-no-public-rate", counts?.noPublicRate],
  ]) {
    const value = count == null ? "—" : count.toLocaleString();
    if ($(id).textContent !== value) $(id).textContent = value;
  }
  const summary = $("stats-pricing");
  summary.setAttribute("role", "group");
  summary.setAttribute("aria-label", t("stats.pricingTitle"));
  const status = $("stats-pricing-status");
  const message = statsPricing?.error ? t("stats.pricingError") :
    statsPricing && !counts ? t("priceReview.reading") : "";
  if (status.textContent !== message) status.textContent = message;
  status.hidden = !message;
}

async function refreshStatsPricing() {
  if (prefs.tab !== "stats" || !periodView?.from || !periodView?.to) return;
  const { from, to: through, unpriced } = periodView;
  const months = $("price-reprice-months").value;
  const key = new URLSearchParams({ from, through, months }).toString();
  if (statsPricing?.key !== key || statsPricing.total !== (unpriced || 0)) {
    statsPricing = { key, total: unpriced || 0, counts: unpriced ? null : emptyPricingCounts };
  }
  const review = statsPricing;
  renderStatsPricing();
  if (!unpriced || review.pending) return;
  review.pending = true;
  try {
    const r = await fetch("/api/prices/diagnosis?" + key, { cache: "no-store" });
    if (!r.ok) throw new Error("pricing diagnosis unavailable");
    review.counts = await r.json();
    review.error = false;
  } catch {
    review.error = true;
  } finally {
    review.pending = false;
    if (review === statsPricing) renderStatsPricing();
  }
}

function pointLabel(p, period) {
  if (period === "day") return p.label;
  if (period === "week") return dayLabel(p.label, { weekday: "short" });
  if (period === "month") return String(Number(p.label.slice(8)));
  return dayLabel(p.label + "-01", { month: "short" });
}

// pointTitle names a bar in full: "Wed, Nov 12", "14:00 – 15:00", "Nov 2026"
function pointTitle(p, period) {
  if (period === "day") return `${p.label}:00 – ${String((Number(p.label) + 1) % 24).padStart(2, "0")}:00`;
  if (period === "week" || period === "month") return dayLabel(p.label, { weekday: "short", month: "short", day: "numeric" });
  return dayLabel(p.label + "-01", { year: "numeric", month: "long" });
}

// niceMax rounds a chart's top up to 1, 2 or 5 × a power of ten
function niceMax(v) {
  if (v <= 0) return 1;
  const e = Math.pow(10, Math.floor(Math.log10(v)));
  const f = v / e;
  return (f <= 1 ? 1 : f <= 2 ? 2 : f <= 5 ? 5 : 10) * e;
}

function drawChart(v) {
  const box = $("chart");
  box.replaceChildren();
  const metric = prefs.metric === "tokens" ? "tokens" : "costMicro";
  const fmtv = (x) => (metric === "tokens" ? tokens(Math.round(x)) : usdShort(x));
  const pts = v.series || [];
  const W = 360, H = 130, padB = 14, padL = 30, top = 6;
  const plotH = H - padB - top, plotW = W - padL;
  const max = niceMax(Math.max(0, ...pts.map((p) => p[metric])));
  const svg = document.createElementNS("http://www.w3.org/2000/svg", "svg");
  svg.setAttribute("viewBox", `0 0 ${W} ${H}`);
  svg.setAttribute("role", "img");
  const summary = pts.filter((p) => p[metric] > 0).map((p) => `${pointLabel(p, v.period)}: ${metric === "tokens" ? tokens(p.tokens) : usd(p.costMicro)}`);
  svg.setAttribute("aria-label", summary.join(", ") || t("stats.empty"));
  const ns = (tag, attrs) => {
    const e = document.createElementNS("http://www.w3.org/2000/svg", tag);
    for (const [k, val] of Object.entries(attrs)) e.setAttribute(k, val);
    return e;
  };
  const yOf = (val) => top + plotH - (val / max) * plotH;
  // the axis: the top, half and zero
  for (const g of [max, max / 2, 0]) {
    svg.append(ns("line", { x1: padL, x2: W, y1: yOf(g).toFixed(1), y2: yOf(g).toFixed(1), class: "grid" }));
    if (g > 0) {
      const lab = ns("text", { x: padL - 4, y: (yOf(g) + 3).toFixed(1), "text-anchor": "end", class: "ylab" });
      lab.textContent = fmtv(g);
      svg.append(lab);
    }
  }
  const bw = plotW / Math.max(pts.length, 1);
  const every = pts.length > 14 ? Math.ceil(pts.length / 7) : 1;
  const parts = chartParts(v);
  const partsOf = (p) => (parts.byModel ? p.models : p.sources) || {};
  if (focus) svg.classList.add("focused");
  pts.forEach((p, i) => {
    let y = top + plotH;
    const x0 = padL + i * bw;
    const g = ns("g", { class: "bar" + (focus === p.label ? " sel" : "") });
    // a full-height hit area, so short bars are as easy to point at
    g.append(ns("rect", { class: "hit", x: x0.toFixed(1), y: 0, width: bw.toFixed(1), height: H - padB }));
    for (const part of parts.list) {
      const sp = partsOf(p)[part.key];
      if (!sp) continue;
      const val = metric === "tokens" ? sp.tokens : sp.costMicro;
      if (val <= 0) continue;
      const h = (val / max) * plotH;
      y -= h;
      g.append(ns("rect", { x: (x0 + bw * 0.15).toFixed(1), y: y.toFixed(1), width: (bw * 0.7).toFixed(1), height: Math.max(h, 0.5).toFixed(1), fill: part.color, rx: 1.5 }));
    }
    tipRich(g, () => {
      const rows = parts.list.filter((part) => partsOf(p)[part.key])
        .map((part) => ({ part, tk: partsOf(p)[part.key].tokens, c: partsOf(p)[part.key].costMicro }))
        .sort((a, b) => (metric === "tokens" ? b.tk - a.tk : b.c - a.c))
        .map((r) => ({ color: r.part.color, name: r.part.name, a: tokens(r.tk), b: usd(r.c) }));
      const total = p.requests
        ? `${tokens(p.tokens)} tokens · ${usd(p.costMicro)} · ${p.requests.toLocaleString()} ${t("requests")}\n${t("click.drill")}`
        : t("stats.empty");
      return tipRows(pointTitle(p, v.period), rows, total);
    });
    g.addEventListener("mouseenter", () => { svg.classList.add("hovering"); g.classList.add("hot"); });
    g.addEventListener("mouseleave", () => { svg.classList.remove("hovering"); g.classList.remove("hot"); });
    g.addEventListener("click", () => {
      focus = focus === p.label ? "" : p.label;
      refreshPeriod(true);
    });
    svg.append(g);
    if (i % every === 0) {
      const tx = ns("text", { x: (x0 + bw / 2).toFixed(1), y: H - 2, "text-anchor": "middle", class: "axis" });
      tx.textContent = pointLabel(p, v.period);
      svg.append(tx);
    }
  });
  // the average over the bars
  if (pts.length > 1) {
    const avg = pts.reduce((a, p) => a + p[metric], 0) / pts.length;
    if (avg > 0) {
      svg.append(ns("line", { x1: padL, x2: W, y1: yOf(avg).toFixed(1), y2: yOf(avg).toFixed(1), class: "avg" }));
      const lab = ns("text", { x: W, y: (yOf(avg) - 2).toFixed(1), "text-anchor": "end", class: "avglab" });
      lab.textContent = `${t("chart.avg")} ${fmtv(avg)}`;
      svg.append(lab);
    }
  }
  box.append(svg);
  const lg = $("chart-legend");
  lg.replaceChildren();
  for (const part of parts.list) {
    const sp = el("span");
    sp.append(colorDot(part.color), document.createTextNode(part.name));
    lg.append(sp);
  }
  if (parts.note) lg.append(el("span", "note", parts.note));
}

// The chart's bars split by agent or, by day and month, by model: the
// period's top models in colours of their own, the rest as one grey part.
const MODEL_COLORS = ["#6366f1", "#0ea5e9", "#10b981", "#f59e0b", "#ef4444", "#a855f7", "#ec4899"];
const OTHER_COLOR = "#9a9aa3";
function chartParts(v) {
  const want = prefs.chartBy === "model";
  if (!want || v.period === "day" || !(v.models || []).length) {
    return {
      byModel: false,
      list: (v.sources || []).map((s) => ({ key: s.id, color: color(s.id), name: s.label })),
      note: want && v.period === "day" ? t("chart.hourByAgent") : "",
    };
  }
  const names = {};
  for (const m of v.models) names[m.model] = (names[m.model] || 0) + 1;
  return {
    byModel: true,
    list: v.models.map((m, i) => m.key === "other"
      ? { key: m.key, color: OTHER_COLOR, name: t("chart.otherModels") }
      // the same model under two agents: say whose
      : { key: m.key, color: MODEL_COLORS[i % MODEL_COLORS.length], name: names[m.model] > 1 ? `${m.model} · ${label(m.source)}` : m.model }),
  };
}

// delta writes how a total moved against the period before
function delta(id, cur, prev, higherIsBetter, prevText) {
  const e = $(id);
  e.className = "delta";
  if (prev == null) {
    e.textContent = "";
    return;
  }
  let text;
  if (prev === 0) text = cur > 0 ? "▲ new" : "";
  else {
    const p = ((cur - prev) / prev) * 100;
    text = Math.abs(p) < 0.5 ? "≈ 0%" : `${p > 0 ? "▲" : "▼"} ${Math.abs(p) >= 100 ? Math.round(Math.abs(p)) : Math.abs(p).toFixed(1)}%`;
    if (Math.abs(p) >= 0.5) e.classList.add((p > 0) === !higherIsBetter ? "up" : "down");
  }
  e.textContent = text;
  tipText(e.parentElement, prevText);
}

const sortState = load("sort") || { key: "cost", dir: -1 };
let dimFilter = "", dimAll = false;

// effortName names a reasoning effort in the panel's language
function effortName(e) {
  const k = "effort." + (e === "—" ? "none" : e);
  const s = t(k);
  return s === k ? e : s;
}

function rowValue(r, key) {
  switch (key) {
    case "name": return r.label.toLowerCase();
    case "tokens": return r.input + r.output;
    case "cache": return r.input > 0 ? r.cachedInput / r.input : -1;
    case "speed": return r.avgSpeed;
    default: return r.costMicro;
  }
}

function renderStats() {
  const v = periodView;
  if (!v) return;
  $("s-tokens").textContent = tokens(v.input + v.output);
  $("s-cost").textContent = usd(v.costMicro);
  renderStatsPricing();
  $("s-req").textContent = v.requests.toLocaleString();
  $("s-avg").textContent = speed(v.avgSpeed);
  const pv = v.prev;
  const pvAvg = pv && pv.measuredMs ? pv.measuredOut / (pv.measuredMs / 1000) : null;
  const vs = pv ? t("prev." + v.period) : "";
  const pr = (val) => (pv ? `${vs}\n` + t("prev.range", { from: pv.from, to: pv.to, v: val }) : "");
  delta("d-tokens", v.input + v.output, pv ? pv.input + pv.output : null, true, pr(pv ? tokens(pv.input + pv.output) : ""));
  delta("d-cost", v.costMicro, pv ? pv.costMicro : null, false, pr(pv ? usd(pv.costMicro) : ""));
  renderCostAttribution();
  delta("d-req", v.requests, pv ? pv.requests : null, true, pr(pv ? pv.requests.toLocaleString() : ""));
  delta("d-avg", v.avgSpeed, pvAvg, true, pr(speed(pvAvg)));
  const sub = [];
  if (v.period !== "day") {
    sub.push(`${dayLabel(v.from, { month: "short", day: "numeric" })} – ${dayLabel(v.to, { month: "short", day: "numeric" })}`);
    sub.push(`${t("stats.days")} ${v.activeDays}`);
    if (v.activeDays) sub.push(`${t("stats.perDay")} ${usd(v.costMicro / v.activeDays)}`);
  }
  if (pv) sub.push(vs);
  if (v.historyFrom) sub.push(t("stats.since", { d: v.historyFrom }));
  $("s-sub").textContent = sub.join(" · ");
  $("chart-title").textContent = t("period." + v.period);
  drawChart(v);

  renderMix(v);

  // the bar the rows are narrowed to
  const chip = $("focus-chip");
  chip.hidden = !v.focus;
  if (v.focus) {
    const pt = (v.series || []).find((p) => p.label === v.focus) || { label: v.focus };
    const f = v.focused || {};
    const left = el("div");
    left.append(el("span", "", t("focus.on", { x: pointTitle(pt, v.period) })),
      el("small", "", `${tokens((f.input || 0) + (f.output || 0))} tokens · ${usd(f.costMicro || 0)} · ${(f.requests || 0).toLocaleString()} ${t("requests")}` +
        (v.period === "day" ? " · " + t("focus.hourNote") : "")));
    const clear = el("button", "", t("focus.clear"));
    clear.type = "button";
    clear.addEventListener("click", () => { focus = ""; refreshPeriod(true); });
    chip.replaceChildren(left, clear);
  }

  const efforts = (v.byEffort || []).map((r) => ({ ...r, label: `${label(r.source)} · ${effortName(r.name)}` }));
  const projects = (v.byProject || []).map((r) => ({ ...r, label: projName(r.name) }));
  let rows = ({ source: v.bySource, model: v.byModel, project: projects, effort: efforts, mode: modeRows(v) }[prefs.dim] || []).slice();
  renderModeNote(v);
  renderMessages(v);
  renderConcurrency(v);
  if (dimFilter) rows = rows.filter((r) => `${r.label} ${label(r.source)}`.toLowerCase().includes(dimFilter));
  rows.sort((a, b) => {
    const x = rowValue(a, sortState.key), y = rowValue(b, sortState.key);
    return (x < y ? -1 : x > y ? 1 : 0) * sortState.dir;
  });
  const table = $("dim-rows");
  const focused = table.contains(document.activeElement) ? document.activeElement.dataset.split : "";
  if (table.contains(document.activeElement) && document.activeElement.classList.contains("alias-input")) {
    renderSpeeds(v); // a name is being edited: leave the table be
    return;
  }
  table.replaceChildren();
  const head = el("tr");
  for (const [k, key] of [["col.name", "name"], ["col.tokens", "tokens"], ["col.cache", "cache"], ["col.speed", "speed"], ["col.cost", "cost"]]) {
    const th = el("th", "", t(k));
    if (sortState.key === key) th.setAttribute("aria-sort", sortState.dir < 0 ? "descending" : "ascending");
    th.addEventListener("click", () => {
      sortState.dir = sortState.key === key ? -sortState.dir : key === "name" ? 1 : -1;
      sortState.key = key;
      save("sort", sortState);
      renderStats();
    });
    head.append(th);
  }
  table.append(head);
  const total = rows.reduce((a, r) => a + r.costMicro, 0) || 1;
  for (const r of dimAll ? rows : rows.slice(0, 15)) {
    const tr = el("tr");
    const name = el("td");
    tipText(tr, `${label(r.source)} · ${r.label}\n${r.requests.toLocaleString()} ${t("requests")} · ${t("mix.input")} ${tokens(r.input)} · ${t("mix.output")} ${tokens(r.output)}\n${t("cacheHit")} ${hitRate(r.cachedInput, r.input)} · ${speed(r.avgSpeed)} · ${rowCost(r)}${r.unpriced ? `\n${t("unpriced", { n: r.unpriced })}` : ""}`);
    const detail = splitRow(r, tr, name);
    if (!detail) name.append(dot(r.source), document.createTextNode(r.label));
    if (prefs.dim === "project" && !PRIVATE) projectRename(name, r);
    name.append(costBar(r, total));
    tr.append(name, el("td", "", tokens(r.input + r.output)), el("td", "muted", hitRate(r.cachedInput, r.input)), el("td", "muted", speed(r.avgSpeed)),
      el("td", "", rowCost(r)));
    table.append(tr);
    if (detail?.open) table.append(detail.row);
  }
  if (focused) [...table.querySelectorAll("[data-split]")].find((b) => b.dataset.split === focused)?.focus({ preventScroll: true });
  const more = $("dim-more");
  more.hidden = rows.length <= 15;
  more.textContent = dimAll ? t("table.less") : t("table.more", { n: rows.length });
  $("dim-filter").placeholder = t("table.filter");
  $("stats-empty").hidden = rows.length > 0;
  renderSpeeds(v);
}

// projectRename adds the alias controls to a project's name cell: its
// folder name in small type when renamed, and a button that edits the name
// in place (Enter saves, Escape cancels, empty restores the folder name).
function projectRename(cell, r) {
  if (r.label !== r.name) cell.append(el("span", "orig", r.name));
  const btn = el("button", "rename", t("project.rename"));
  btn.type = "button";
  btn.setAttribute("aria-label", t("project.renameLabel", { p: r.name }));
  btn.addEventListener("click", (e) => {
    e.stopPropagation();
    const input = el("input", "alias-input");
    input.value = r.label;
    input.maxLength = 128;
    input.setAttribute("aria-label", t("project.renameLabel", { p: r.name }));
    let done = false;
    const finish = (save) => {
      if (done) return;
      done = true;
      if (save) {
        const aliases = { ...(curSettings().projectAliases || {}) };
        const v = input.value.trim();
        if (v && v !== r.name) aliases[r.name] = v;
        else delete aliases[r.name];
        changeSetting({ projectAliases: aliases });
      }
      input.blur();
      renderStats();
    };
    input.addEventListener("keydown", (k) => {
      if (k.key === "Enter") finish(true);
      else if (k.key === "Escape") finish(false);
    });
    input.addEventListener("blur", () => finish(true));
    input.addEventListener("click", (c) => c.stopPropagation());
    cell.replaceChildren(dot(r.source), input, el("span", "orig", r.name));
    input.focus();
    input.select();
  });
  cell.append(btn);
}

// --- speed ranking ----------------------------------------------------------
// Each model's output speed as a band from its slow tenth to its fast
// tenth with the median marked, on one scale, fastest first.

let speedAll = false;
function secs(ms) { return ms >= 10000 ? (ms / 1000).toFixed(0) + "s" : (ms / 1000).toFixed(1) + "s"; }

function renderSpeeds(v) {
  const rows = (v.speeds || []).filter((r) => shown(r.source));
  const box = $("speed-rows");
  box.replaceChildren();
  const timed = rows.filter((r) => r.p50 > 0);
  const top = Math.max(1, ...timed.map((r) => r.p90));
  const list = speedAll ? rows : rows.slice(0, 8);
  for (const r of list) {
    const row = el("div", "speed-row" + (hasVs(v) ? " vs" : ""));
    const name = el("div", "name");
    name.append(dot(r.source), el("span", "", r.model));
    if (r.fast) name.append(el("span", "mode-tag", t("mode.fast")));
    if (r.slowNow) name.append(el("span", "slow-tag", t("vs.slowNow")));
    const track = el("div", "band");
    if (r.p50 > 0) {
      const band = el("i");
      band.style.left = ((r.p10 / top) * 100).toFixed(1) + "%";
      band.style.width = Math.max(1, ((r.p90 - r.p10) / top) * 100).toFixed(1) + "%";
      band.style.setProperty("--c", color(r.source));
      const med = el("b");
      med.style.left = `calc(${((r.p50 / top) * 100).toFixed(1)}% - 1px)`;
      track.append(band, med);
    }
    const val = el("span", "num", r.p50 > 0 ? speed(r.p50) : "—");
    const first = el("small", "muted num", r.first50 > 0 ? secs(r.first50) : "");
    row.append(name, track, val, first);
    const vs = hasVs(v) ? vsCell(r) : null;
    if (vs) row.append(vs.el);
    const lines = [`${label(r.source)} · ${r.model}${r.fast ? " · " + t("mode.fast") : ""}`];
    if (r.p50 > 0) lines.push(t("speedRank.tipSpeed", { p50: speed(r.p50), p10: speed(r.p10), p90: speed(r.p90), n: r.timed.toLocaleString() }));
    if (r.first50 > 0) lines.push(t("speedRank.tipFirst", { p50: secs(r.first50), p95: secs(r.first95), n: r.firstN.toLocaleString() }));
    lines.push(`${r.requests.toLocaleString()} ${t("requests")}`);
    if (vs) lines.push(...vs.tip);
    if (r.slowNow) lines.push(t("vs.slowTip"));
    tipText(row, lines.join("\n"));
    box.append(row);
  }
  const more = $("speed-more");
  more.hidden = rows.length <= 8;
  more.textContent = speedAll ? t("table.less") : t("table.more", { n: rows.length });
  $("speed-empty").hidden = rows.length > 0;
  $("speed-head").hidden = !(hasVs(v) && rows.length);
  $("speed-empty").textContent = v.focus && v.period === "day" ? t("speedRank.hourNote") : t("speedRank.empty");
  $("speed-sub").textContent = rows.length ? t("speedRank.sub") : "";
}

// --- activity ---------------------------------------------------------------
// The last 53 weeks, a square a day, darker for more tokens.

let activity = null;
let activityAt = 0;
async function refreshActivity(force) {
  if (!force && Date.now() - activityAt < 60000) return;
  activityAt = Date.now();
  try {
    activity = await (await fetch("/api/activity", { cache: "no-store" })).json();
    renderActivity();
  } catch { activityAt = 0; }
}

function renderActivity() {
  const a = activity;
  if (!a) return;
  const days = a.days || [];
  const box = $("heatmap");
  box.replaceChildren();
  if (!days.length) return;
  const ns = (tag, attrs) => {
    const e = document.createElementNS("http://www.w3.org/2000/svg", tag);
    for (const [k, val] of Object.entries(attrs)) e.setAttribute(k, val);
    return e;
  };
  const offset = new Date(days[0].date + "T12:00:00").getDay(); // weeks start on Sunday
  const cols = Math.ceil((days.length + offset) / 7);
  const W = 360, padT = 12, cell = W / cols, H = padT + cell * 7;
  const svg = ns("svg", { viewBox: `0 0 ${W} ${H.toFixed(1)}`, role: "img",
    "aria-label": t("activity.aria", { n: a.activeDays, c: a.current, l: a.longest }) });
  // four shades split at the quartiles of the active days
  const vals = days.map((d) => d.tokens).filter((x) => x > 0).sort((x, y) => x - y);
  const q = (f) => vals[Math.min(vals.length - 1, Math.floor(f * vals.length))] || 0;
  const cuts = [q(0.25), q(0.5), q(0.75)];
  const level = (x) => (x <= 0 ? 0 : x <= cuts[0] ? 1 : x <= cuts[1] ? 2 : x <= cuts[2] ? 3 : 4);
  // a month's name over the first week that starts in it
  let lastMonth = "", lastLabelCol = -9;
  days.forEach((d, i) => {
    const k = i + offset, col = Math.floor(k / 7), row = k % 7;
    const x = col * cell, y = padT + row * cell;
    const r = ns("rect", { x: (x + 0.6).toFixed(1), y: (y + 0.6).toFixed(1), width: (cell - 1.2).toFixed(1), height: (cell - 1.2).toFixed(1), rx: 1.5, class: "hm l" + level(d.tokens) });
    tipText(r, `${dayLabel(d.date, { weekday: "short", year: "numeric", month: "short", day: "numeric" })}\n` +
      (d.requests ? `${tokens(d.tokens)} tokens · ${usd(d.costMicro)} · ${d.requests.toLocaleString()} ${t("requests")}` : t("activity.none")));
    svg.append(r);
    const month = d.date.slice(0, 7);
    if (month !== lastMonth) {
      lastMonth = month;
      const at = row === 0 ? col : col + 1; // the first full week of the month
      if (at - lastLabelCol >= 3 && at < cols - 1) {
        const tx = ns("text", { x: (at * cell).toFixed(1), y: 9, class: "axis" });
        tx.textContent = dayLabel(month + "-01", { month: "short" });
        svg.append(tx);
        lastLabelCol = at;
      }
    }
  });
  box.append(svg);
  $("a-current").textContent = t("activity.daysN", { n: a.current });
  $("a-longest").textContent = t("activity.daysN", { n: a.longest });
  tipText($("a-longest").parentElement, a.longestTo ? t("activity.endedOn", { d: a.longestTo }) : "");
  $("a-days").textContent = String(a.activeDays);
  $("a-best").textContent = a.best && a.best.tokens ? tokens(a.best.tokens) : "—";
  tipText($("a-best").parentElement, a.best && a.best.date ? `${dayLabel(a.best.date, { year: "numeric", month: "short", day: "numeric" })} · ${usd(a.best.costMicro)}` : "");
  $("activity-sub").textContent = a.totalTokens ? t("activity.sub", { t: tokens(a.totalTokens) }) : "";
}

// --- settings -----------------------------------------------------------------

async function refreshSettings(apply = false) {
  try {
    const r = await fetch("/api/settings", { cache: "no-store" });
    settingsView = await r.json();
    if (apply === true) applySettingsView();
    else renderSettings();
  } catch { /* the next open tries again */ }
}

let menuBarOptionsKey = "";
function renderMenuBarPreview() {
  if (!settingsView) return;
  const mode = $("set-menubar").value;
  const select = $("set-menubar-source");
  const selected = (desired || settingsView.settings).menuQuotaSource || "";
  const status = snap?.menuBar;
  const quotaTools = new Set(["codex", "claude-code", "cursor", "grok", ...Object.keys(status?.quotaBySource || {}), selected]);
  const choices = (settingsView.sources || []).filter((item) => quotaTools.has(item.id) && (item.enabled || item.id === selected))
    .map((item) => [item.id, item.label]);
  if (selected && !choices.some(([id]) => id === selected)) choices.push([selected, selected]);
  choices.sort((a, b) => a[1].localeCompare(b[1]));
  const key = JSON.stringify([LANG, choices]);
  if (menuBarOptionsKey !== key) {
    menuBarOptionsKey = key;
    select.replaceChildren(new Option(t("menubar.autoQuota"), ""), ...choices.map(([id, name]) => new Option(name, id)));
  }
  select.value = selected;
  $("menubar-source-field").hidden = mode !== "quota";
  renderMenuBarCustom(mode, status);
  renderMenuBarRoom(status);
  const preview = $("menubar-preview");
  const text = curSettings().privacy ? "" : mode === "custom" ? customPreview(status) : mode === "quota" && selected ? status?.quotaBySource?.[selected] ?? status?.quotaFallback : status?.labels?.[mode];
  const value = text ?? (mode === "icon" ? "" : t("menubar.noPreview"));
  if (preview.value !== value) preview.value = value;
  preview.hidden = !value;
}

function renderSettings() {
  const sv = settingsView;
  if (!sv) return;
  $("set-language").value = sv.settings.language;
  $("set-menubar").value = (desired || sv.settings).menuBar;
  renderMenuBarPreview();
  $("set-theme").value = sv.settings.theme;
  $("set-numbers").value = sv.settings.numbers || "metric";
  renderSettingsExtras(sv);
  renderICloud();
  $("set-datadir").textContent = sv.dataDir;
  const cq = $("set-claude-quota");
  cq.checked = !!sv.settings.claudeQuota;
  cq.disabled = !sv.canBridge && !sv.settings.claudeQuota;
  $("bridge-status").textContent = !sv.canBridge && !sv.settings.claudeQuota ? t("bridge.unavailable") : t("bridge." + sv.claudeBridge);
  $("plugin-dir").textContent = sv.pluginDir;
  const pf = $("prices-file");
  pf.replaceChildren(el("span", "mono", sv.pricesPath), document.createElement("br"),
    el("small", sv.pricesError ? "" : "muted", sv.pricesError || customPricesSummary(sv)));
  if (sv.pricesError) pf.lastChild.style.color = "var(--red)";
  const pl = $("plugin-list");
  pl.replaceChildren();
  if (!(sv.plugins || []).length) pl.append(el("li", "muted small", t("plugins.none")));
  for (const p of sv.plugins || []) {
    const li = el("li");
    const meta = el("div", "meta");
    const name = el("span");
    if (!p.error) name.append(dot("plugin." + p.id), document.createTextNode(" "));
    name.append(document.createTextNode(p.label || p.id));
    const small = el("small", "", p.error ? t("plugins.error", { e: p.error }) : `${p.id} · ${t("plugins.kind." + p.type)}`);
    if (p.error) small.style.color = "var(--red)";
    meta.append(name, small);
    li.append(meta);
    pl.append(li);
  }
  const subs = $("set-subs");
  subs.replaceChildren();
  const fees = (desired || sv.settings).subscriptions || {};
  for (const src of sv.sources.filter((x) => (x.enabled && x.detected) || fees[x.id] > 0)) {
    const lab = el("label");
    const input = el("input");
    input.type = "number";
    input.min = "0";
    input.step = "1";
    input.placeholder = "0";
    input.value = fees[src.id] > 0 ? String(fees[src.id]) : "";
    input.setAttribute("aria-label", `${src.label} $/month`);
    input.addEventListener("change", () => {
      const next = { ...((desired || settingsView.settings).subscriptions || {}) };
      const v = Number(input.value);
      if (v > 0) next[src.id] = v;
      else delete next[src.id];
      changeSetting({ subscriptions: next });
    });
    lab.append(dot(src.id), el("span", "", src.label), el("span", "muted", "$"), input);
    subs.append(lab);
  }
  $("set-version").textContent = sv.version;
  if (snap) $("set-prices").textContent = `v${snap.pricesVersion} (${snap.pricesUpdated})`;
  const ul = $("set-sources");
  ul.replaceChildren();
  const ordered = byOrder(sv.sources, (x) => x.id);
  const st = desired || sv.settings;
  ordered.forEach((s, i) => {
    sourceInfo[s.id] = { label: s.label, color: s.color };
    const li = el("li");
    const meta = el("div", "meta");
    const name = el("span");
    name.append(dot(s.id), document.createTextNode(" " + s.label));
    if (s.online) name.append(el("span", "badge", t("source.online")));
    if (s.plugin) name.append(el("span", "badge", t("source.plugin")));
    const note = s.runsCode ? t("source.runsCode") : s.online ? t("source.onlineNote") : t(s.detected ? "source.detected" : "source.missing");
    meta.append(name, el("small", "", note));
    const sw = el("input", "switch");
    sw.type = "checkbox";
    sw.setAttribute("role", "switch");
    sw.setAttribute("aria-label", s.label);
    sw.checked = s.enabled;
    sw.addEventListener("change", () => {
      const sources = { ...((desired || sv.settings).sources || {}) };
      sources[s.id] = sw.checked;
      changeSetting({ sources });
    });
    // move up or down; hide from the overview
    const tools = el("span", "mini-tools");
    const move = (d) => {
      const ids = ordered.map((x) => x.id);
      const j = i + d;
      if (j < 0 || j >= ids.length) return;
      [ids[i], ids[j]] = [ids[j], ids[i]];
      changeSetting({ order: ids });
    };
    for (const [d, glyph, key] of [[-1, "↑", "order.up"], [1, "↓", "order.down"]]) {
      const b = el("button", "mini", glyph);
      b.type = "button";
      b.disabled = i + d < 0 || i + d >= ordered.length;
      b.setAttribute("aria-label", t(key, { a: s.label }));
      tipText(b, t(key, { a: s.label }));
      b.addEventListener("click", () => move(d));
      tools.append(b);
    }
    const hidden = (st.hidden || []).includes(s.id);
    const eye = el("button", "mini" + (hidden ? " off" : ""), hidden ? "◌" : "◉");
    eye.type = "button";
    eye.setAttribute("aria-pressed", String(!hidden));
    eye.setAttribute("aria-label", t("order.showIn", { a: s.label }));
    tipText(eye, t(hidden ? "order.hidden" : "order.shown"));
    eye.addEventListener("click", () => {
      const cur = new Set((desired || settingsView.settings).hidden || []);
      if (cur.has(s.id)) cur.delete(s.id);
      else cur.add(s.id);
      changeSetting({ hidden: [...cur] });
    });
    tools.append(eye);
    const details = el("button", "link small-link", t("sourceDiag.open"));
    details.type = "button";
    details.setAttribute("aria-label", t("sourceDiag.title", { tool: s.label }));
    details.setAttribute("aria-haspopup", "dialog");
    details.addEventListener("click", () => openSourceDiagnostics(s));
    tools.append(details);
    li.append(meta, tools, sw);
    ul.append(li);
  });
  if ((st.order || []).length) {
    const reset = el("button", "link small-link", t("order.reset"));
    reset.type = "button";
    reset.addEventListener("click", () => changeSetting({ order: [] }));
    ul.append(reset);
  }
  renderPlaces(sv);
}

// --- where logs are read ----------------------------------------------------

const openPlaces = new Set();
function lines(text) { return text.split(/\r?\n/).map((x) => x.trim()).filter(Boolean); }

function renderPlaces(sv) {
  const st = desired || sv.settings;
  $("wsl-field").hidden = $("wsl-note").hidden = !sv.wsl;
  $("set-wsl").checked = !!st.wsl;
  const homes = $("set-homes");
  if (document.activeElement !== homes) homes.value = (st.homes || []).join("\n");
  homes.placeholder = t("places.homesPh");
  const box = $("set-paths");
  if (box.contains(document.activeElement)) return; // typing: keep it
  box.replaceChildren();
  for (const src of sv.sources.filter((x) => x.logs && (x.enabled || ((st.paths || {})[x.id] || []).length))) {
    const extra = (st.paths || {})[src.id] || [];
    const d = el("details", "place");
    d.open = openPlaces.has(src.id);
    d.addEventListener("toggle", () => (d.open ? openPlaces.add(src.id) : openPlaces.delete(src.id)));
    const sum = el("summary");
    sum.append(dot(src.id), el("span", "", src.label), el("small", "muted", t("places.count", { n: (src.roots || []).length })));
    d.append(sum);
    const ul = el("ul", "roots mono");
    for (const r of src.roots || []) ul.append(el("li", "", r));
    if (!(src.roots || []).length) ul.append(el("li", "muted", t("places.noneYet")));
    const ta = el("textarea", "paths");
    ta.rows = 2;
    ta.spellcheck = false;
    ta.placeholder = t("places.pathsPh");
    ta.value = extra.join("\n");
    ta.setAttribute("aria-label", t("places.pathsFor", { a: src.label }));
    ta.addEventListener("change", () => {
      const paths = { ...((desired || settingsView.settings).paths || {}) };
      const list = lines(ta.value);
      if (list.length) paths[src.id] = list;
      else delete paths[src.id];
      changeSetting({ paths });
    });
    d.append(ul, ta);
    box.append(d);
  }
}

// desired is the settings with the changes still being saved, null when
// there are none: the tray, the shortcuts and the orb change settings too,
// so only what changed here is sent, and the app's answer is what holds
let desired = null;
let unsaved = 0;
let saving = Promise.resolve();
function changeSetting(patch) {
  if (!settingsView) return;
  desired = { ...(desired || settingsView.settings), ...patch };
  unsaved++;
  saving = saving.then(() => saveSettings(patch));
}

function renderSettingsExtras(sv) {
  const st = (desired || sv.settings);
  const al = st.alerts || {};
  if (document.activeElement !== $("set-alert-quota")) $("set-alert-quota").value = (al.quota || []).join(", ");
  $("set-alert-pace").checked = !!al.pace;
  $("set-alert-budget").checked = !!al.budget;
  $("set-alert-peak").checked = !!al.peak;
  $("set-alert-slow").checked = !!al.slow;
  renderFeatureSettings(st);
  $("set-alert-cost-jump").checked = !!al.costJump;
  $("cost-jump-thresholds").hidden = !al.costJump;
  $("set-alert-expiring").checked = !!al.expiring;
  $("expiring-threshold").hidden = !al.expiring;
  if (document.activeElement !== $("set-alert-expiring-percent")) $("set-alert-expiring-percent").value = al.expiringPercent ?? "";
  for (const [id, value] of [["set-alert-cost-percent", al.costJumpPercent], ["set-alert-cost-usd", al.costJumpUSD]]) {
    if (document.activeElement !== $(id)) $(id).value = value ?? "";
  }

  const cur = $("set-currency");
  if (!cur.options.length) {
    for (const code of Object.keys(sv.currencies || { USD: "$" }).sort((a, b) => (a === "USD" ? -1 : b === "USD" ? 1 : a.localeCompare(b)))) {
      const o = el("option", "", `${code} ${sv.currencies[code]}`);
      o.value = code;
      cur.append(o);
    }
  }
  const c = st.currency || { code: "USD", rate: 1 };
  cur.value = c.code;
  const rate = $("set-rate");
  rate.disabled = c.code === "USD";
  if (document.activeElement !== rate) rate.value = c.rate;
  $("rate-note").textContent = c.code === "USD" ? "" : t("currency.rate", { r: c.rate, c: c.code });
  for (const e of document.querySelectorAll(".cur-sym")) e.textContent = CUR.sym;
  const b = st.budget || {};
  for (const [id, v] of [["set-budget-daily", b.daily], ["set-budget-monthly", b.monthly]]) {
    if (document.activeElement !== $(id)) $(id).value = v > 0 ? +(v * c.rate).toFixed(2) : "";
  }

  const login = $("set-login");
  login.checked = !!st.launchAtLogin;
  login.disabled = !sv.canBridge && !st.launchAtLogin;
  const sc = $("set-shortcut");
  if (st.shortcut && ![...sc.options].some((o) => o.value === st.shortcut)) {
    const o = el("option", "", st.shortcut);
    o.value = st.shortcut;
    sc.append(o);
  }
  sc.value = st.shortcut || "";
  sc.disabled = !sv.canBridge;
  $("set-updates").checked = !!st.updateCheck;
  $("set-orb").checked = !!(st.orb && st.orb.on);
  $("set-auto-update").checked = !!st.autoUpdate;
  $("set-auto-update").disabled = !st.updateCheck;
  const ust = sv.updateState || {};
  $("update-install").hidden = !(sv.latest && sv.latest.newer && ust.canInstall) || !!ust.step;
  $("set-price-sync").checked = !!st.priceSync;
  const archive = st.archive || {};
  const archiveTime = $("set-archive-time");
  $("set-archive").checked = !archive.off;
  archiveTime.disabled = !!archive.off;
  if (document.activeElement !== archiveTime) archiveTime.value = archive.time || "";
  renderArchiveStatus(snap?.archiveStatus);
  if (document.activeElement !== $("set-archive-retention")) {
    $("set-archive-retention").value = String(archive.retentionMonths || 0);
  }
  renderArchiveManagement();
  renderPriceSync(sv);
  const us = $("update-status");
  const get = $("update-get");
  get.hidden = !(sv.latest && sv.latest.newer);
  us.textContent = ust.step ? t("update." + ust.step) : ust.error ? t("update.failed", { e: ust.error })
    : !st.updateCheck ? "" : sv.updateError ? t("system.updateError", { e: sv.updateError })
    : sv.latest ? (sv.latest.newer ? t("system.newer", { v: sv.latest.version }) + (ust.reason ? " · " + t("update.manual") : "") : t("system.latest", { v: sv.version })) : "";
  if (ust.reason) tipText(us, ust.reason);
  else delete us.dataset.tip;
  renderStatusPick();
}

let archiving = false;
let archiveFailure = "";
function renderArchiveStatus(archive = {}) {
  const button = $("archive-now");
  button.disabled = archiving || !snap?.ready;
  button.textContent = t(archiving ? "archive.saving" : "archive.now");
  const node = $("archive-status");
  const parts = [];
  if (archive.savedAtMs) parts.push(t("archive.lastSaved", { t: clock(archive.savedAtMs, true, true) }));
  if (archiveFailure) parts.push(t(archiveFailure));
  else if (archive.error) parts.push(t("archive.failed"));
  const text = parts.join(" · ");
  if (node.textContent !== text) node.textContent = text;
  node.title = archive.error || "";
}

$("archive-now").addEventListener("click", async () => {
  if (archiving || !snap?.ready) return;
  archiving = true;
  archiveFailure = "";
  renderArchiveStatus(snap.archiveStatus);
  try {
    await saving;
    const result = await post("/api/archive/now");
    snap.archiveStatus = result;
  } catch (e) {
    archiveFailure = e.status === 503 ? "archive.loading" : "archive.manualFailed";
  } finally {
    archiving = false;
    renderArchiveStatus(snap.archiveStatus);
  }
});

function renderPriceSync(sv, note) {
  const pt = sv.priceTable || {};
  const sync = pt.sync || {};
  const parts = [t(pt.version > pt.bundled ? "priceSync.synced" : "priceSync.bundled", { v: pt.version, d: pt.updated })];
  if (note) parts.push(note);
  else if (sync.lastError && sync.lastAttemptMs > (sync.lastSuccessMs || 0)) parts.push(t("priceSync.failed"));
  else if (sync.lastSuccessMs) parts.push(t("priceSync.checked", { t: clock(sync.lastSuccessMs, true) }));
  $("price-sync-status").textContent = parts.join(" · ");
  if (sync.lastError) tipText($("price-sync-status"), sync.lastError);
  else delete $("price-sync-status").dataset.tip;
}

// patch merges into a nested setting (alerts, budget, currency)
function patchNested(key, patch) {
  const cur = (desired || settingsView.settings)[key] || {};
  changeSetting({ [key]: { ...cur, ...patch } });
}

async function post(url, body, signal) {
  const r = await fetch(url, { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(body || {}), signal });
  if (!r.ok) {
    const error = new Error(await r.text());
    error.status = r.status;
    throw error;
  }
  return r.status === 204 ? null : r.json();
}

// the custom prices editor works on the file's own document, so fields it
// doesn't show (tiers, periods, providers' multipliers) are kept
let priceDoc = null;
async function loadPrices() {
  try {
    priceDoc = await (await fetch("/api/prices", { cache: "no-store" })).json();
    priceDoc.models ||= [];
    priceDoc.multipliers ||= {};
    priceDoc.multipliers.sources ||= {};
    renderPrices();
  } catch (e) {
    $("prices-status").textContent = String(e);
  }
}

function customPricesSummary(sv) {
  const parts = [];
  if (sv.pricesCount) parts.push(t("prices.count", { n: sv.pricesCount }));
  if (sv.pricesMults) parts.push(t("prices.multCount", { n: sv.pricesMults }));
  if (sv.pricesMode && sv.pricesMode !== "calculate") parts.push(t("cost.mode." + sv.pricesMode));
  return parts.length ? parts.join(" · ") : t("prices.none");
}

// --- bills -------------------------------------------------------------------
// A provider's cost CSV compared with the local estimate day by day; the
// bill is kept as imported and never changes usage data.

let billReport = null;
const billErr = (e) => {
  const m = String(e?.message || e).replace(/^Error: /, "").trim();
  return m.startsWith("unsupported bill") ? t("bills.unsupported") : m;
};

async function refreshBills() {
  try {
    const list = await (await fetch("/api/bills", { cache: "no-store" })).json();
    $("bills-list").replaceChildren(...list.map((b) => {
      const li = el("li");
      const open = el("button", "link", b.name);
      open.type = "button";
      open.addEventListener("click", () => openBill(b.id));
      li.append(open, el("span", "muted small", `${b.from} – ${b.to}`));
      return li;
    }));
  } catch { /* the next open tries again */ }
}

function billStatus(id, text) {
  $(id).textContent = text || "";
  $(id).hidden = !text;
}

async function openBill(id) {
  billStatus("bills-status", "");
  try {
    const r = await fetch("/api/bills?id=" + encodeURIComponent(id), { cache: "no-store" });
    if (!r.ok) throw new Error(await r.text());
    showBill(await r.json());
  } catch (e) {
    billStatus("bills-status", billErr(e));
    refreshBills();
  }
}

// signedUSD is bill minus estimate, with the share of the estimate it is
function billDiff(bill, est) {
  const d = bill - est;
  const sign = d > 0 ? "+" : d < 0 ? "−" : "±";
  const pct = est ? ` (${sign}${(Math.abs(d) / est * 100).toFixed(1)}%)` : "";
  return { text: sign + usd(Math.abs(d)) + pct, pct: est ? sign + (Math.abs(d) / est * 100).toFixed(1) + "%" : "—", cls: d < 0 ? "neg" : d > 0 ? "pos" : "" };
}

const nextDay = (date) => localDate(new Date(parseLocalDate(date).getTime() + 36 * 3600_000));

function showBill(rep) {
  billReport = rep;
  const provider = rep.provider ? rep.provider[0].toUpperCase() + rep.provider.slice(1) : "";
  $("bill-review-title").textContent = provider ? t("bills.reviewTitleOf", { p: provider }) : t("bills.reviewTitle");
  $("bill-review-context").textContent = t("bills.context", { name: rep.bill.name, from: rep.from, to: rep.to }) +
    (provider ? " · " + t("bills.scope", { p: provider }) : "");
  const total = billDiff(rep.billMicro, rep.estMicro);
  $("bill-review-bill").textContent = usd(rep.billMicro);
  $("bill-review-est").textContent = usd(rep.estMicro);
  $("bill-review-diff").textContent = total.text;
  const day = (d) => parseLocalDate(d).toLocaleDateString(LANG, { month: "numeric", day: "numeric" });
  $("bill-review-rows").replaceChildren(...rep.rows.map((r) => {
    const tr = el("tr");
    const name = el("td", "", `${day(r.date)} · ${r.model}`);
    tipText(name, `${r.date} · ${r.model}${r.sources?.length ? "\n" + r.sources.map(label).join(", ") : ""}`);
    let diff;
    if (r.status === "billOnly") diff = el("td", "flag", t("bills.billOnly"));
    else if (r.status === "localOnly") diff = el("td", "flag", t("bills.localOnly"));
    else {
      const d = billDiff(r.billMicro, r.estMicro);
      diff = el("td", d.cls, d.pct);
    }
    tr.append(name, el("td", "", r.billMicro ? usd(r.billMicro) : "—"), el("td", "", r.estMicro || r.sources?.length ? usd(r.estMicro) : "—"), diff);
    return tr;
  }));
  $("bill-review-total-label").textContent = t("bills.total", { n: rep.rows.length.toLocaleString(LANG) });
  $("bill-review-total-bill").textContent = usd(rep.billMicro);
  $("bill-review-total-est").textContent = usd(rep.estMicro);
  $("bill-review-total-diff").textContent = total.pct;
  $("bill-review-total-diff").className = total.cls;
  const apply = $("bill-review-apply");
  const until = nextDay(rep.to);
  apply.hidden = !(rep.multiplier > 0 && rep.sources?.length);
  apply.disabled = false;
  apply.textContent = t("bills.apply", { m: rep.multiplier, from: day(rep.from), to: day(until) });
  tipText(apply, t("bills.applyTip", { who: (rep.sources || []).map(label).join(", ") }));
  billStatus("bill-review-status", "");
  if (!$("bill-review").open) $("bill-review").showModal();
}

$("bills-import").addEventListener("click", () => $("bills-file").click());
$("bills-file").addEventListener("change", async ({ target }) => {
  const file = target.files?.[0];
  target.value = "";
  if (!file) return;
  billStatus("bills-status", "");
  try {
    const r = await fetch("/api/bills?name=" + encodeURIComponent(file.name), { method: "POST", headers: { "Content-Type": "text/csv" }, body: file });
    if (!r.ok) throw new Error(r.status === 413 ? t("bills.tooLarge") : await r.text());
    showBill(await r.json());
    refreshBills();
  } catch (e) {
    billStatus("bills-status", billErr(e));
  }
});

$("bill-review-delete").addEventListener("click", async () => {
  const bill = billReport?.bill;
  if (!bill || !(await ask(t("bills.deleteConfirm", { name: bill.name }), { ok: t("bills.delete"), danger: true }))) return;
  try {
    const r = await fetch("/api/bills?id=" + encodeURIComponent(bill.id), { method: "DELETE" });
    if (!r.ok) throw new Error(await r.text());
    $("bill-review").close();
    refreshBills();
  } catch (e) {
    billStatus("bill-review-status", billErr(e));
  }
});

// The bill-over-estimate ratio becomes a dated multiplier for the agents
// behind the matched rows, on top of whatever undated one they have (the
// estimate already includes it).
$("bill-review-apply").addEventListener("click", async () => {
  const rep = billReport;
  if (!rep?.multiplier) return;
  const from = rep.from, to = nextDay(rep.to);
  const who = rep.sources.map(label).join(", ");
  if (!(await ask(t("bills.applyConfirm", { m: rep.multiplier, from, to, who })))) return;
  try {
    const doc = await (await fetch("/api/prices", { cache: "no-store" })).json();
    doc.multipliers ||= {};
    doc.multipliers.sources ||= {};
    for (const src of rep.sources) {
      const cur = doc.multipliers.sources[src];
      const base = typeof cur === "number" ? cur : Array.isArray(cur) ? (cur.find((x) => !x.from && !x.to)?.value ?? 1) : 1;
      const span = { value: Math.round(base * rep.multiplier * 1000) / 1000, from, to };
      doc.multipliers.sources[src] = Array.isArray(cur) ? [...cur, span] : cur == null ? [span] : [span, { value: cur }];
    }
    priceDoc = await post("/api/prices", doc);
    priceDoc.models ||= [];
    priceDoc.multipliers ||= {};
    priceDoc.multipliers.sources ||= {};
    renderPrices();
    $("bill-review-apply").disabled = true;
    billStatus("bill-review-status", t("bills.applied", { who }));
  } catch (e) {
    billStatus("bill-review-status", billErr(e));
  }
});

function renderPrices() {
  const table = $("price-rows");
  table.replaceChildren();
  const head = el("tr");
  for (const k of ["prices.model", "prices.in", "prices.cached", "prices.write", "prices.out", ""]) head.append(el("th", "", k ? t(k) : ""));
  table.append(head);
  priceDoc.models.forEach((m, i) => {
    m.prices ||= {};
    const tr = el("tr");
    const cell = (value, onInput, type) => {
      const td = el("td");
      const input = el("input");
      input.type = type || "number";
      if (input.type === "number") { input.min = "0"; input.step = "any"; }
      input.value = value ?? "";
      input.addEventListener("input", () => onInput(input.value));
      td.append(input);
      return td;
    };
    const num = (k) => cell(m.prices[k], (v) => { if (v === "") delete m.prices[k]; else m.prices[k] = Number(v); });
    tr.append(cell(m.id, (v) => (m.id = v.trim()), "text"), num("input"), num("cachedInput"), num("cacheWrite"), num("output"));
    const td = el("td");
    const del = el("button", "del", "×");
    del.type = "button";
    del.addEventListener("click", () => { priceDoc.models.splice(i, 1); renderPrices(); });
    td.append(del);
    tr.append(td);
    table.append(tr);
  });
  for (const r of document.querySelectorAll('input[name="cost-mode"]')) r.checked = r.value === (priceDoc.costMode || "calculate");
  const mult = $("mult-rows");
  mult.replaceChildren();
  for (const src of (settingsView ? settingsView.sources : []).filter((x) => (x.enabled && x.detected) || priceDoc.multipliers.sources[x.id] != null)) {
    const current = priceDoc.multipliers.sources[src.id];
    if (Array.isArray(current)) {
      mult.append(multSpanEditor(src, current));
      continue;
    }
    const lab = el("label");
    const input = el("input");
    input.type = "number";
    input.min = "0";
    input.step = "0.05";
    input.placeholder = "1";
    input.value = current ?? "";
    input.addEventListener("input", () => {
      if (input.value === "") delete priceDoc.multipliers.sources[src.id];
      else priceDoc.multipliers.sources[src.id] = Number(input.value);
    });
    const toSpans = el("button", "link small", t("prices.multBySpan"));
    toSpans.type = "button";
    toSpans.addEventListener("click", () => {
      const v = input.value === "" ? 1 : Number(input.value);
      const now = new Date();
      const first = new Date(now.getFullYear(), now.getMonth(), 1);
      priceDoc.multipliers.sources[src.id] = [{ value: v, from: localDate(first), to: localDate(nextMonth(first)) }, { value: v }];
      renderPrices();
    });
    lab.append(dot(src.id), el("span", "", src.label), el("span", "muted", "×"), input, toSpans);
    mult.append(lab);
  }
}

function nextMonth(d) { return new Date(d.getFullYear(), d.getMonth() + 1, d.getDate()); }
function parseLocalDate(s) { const [y, m, d] = s.split("-").map(Number); return new Date(y, m - 1, d); }

function localDate(d) {
  return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, "0")}-${String(d.getDate()).padStart(2, "0")}`;
}

// multSpanOverlap names the first two dated spans that overlap ("" when
// none). Bounds are local dates, so they compare as strings; "to" is
// exclusive, a missing bound is open.
function multSpanOverlap(spans) {
  const dated = spans.filter((x) => x.from || x.to);
  for (let i = 0; i < dated.length; i++) {
    for (const b of dated.slice(i + 1)) {
      const a = dated[i];
      if ((a.from || "") < (b.to || "\uffff") && (b.from || "") < (a.to || "\uffff")) {
        const name = (x) => `${x.from || "…"}–${x.to || "…"}`;
        return t("prices.multOverlap", { a: name(a), b: name(b) });
      }
    }
  }
  return "";
}

// multSpanEditor edits an agent's multipliers by date: one row a span,
// and the undated one as "other times".
function multSpanEditor(src, spans) {
  const box = el("div", "mult-spans");
  const head = el("label");
  const collapse = el("button", "link small", t("prices.multCollapse"));
  collapse.type = "button";
  const undated = spans.filter((x) => !x.from && !x.to);
  collapse.disabled = spans.length > 1 || undated.length !== 1;
  tipText(collapse, t("prices.multCollapseTip"));
  collapse.addEventListener("click", () => {
    priceDoc.multipliers.sources[src.id] = undated[0].value;
    renderPrices();
  });
  head.append(dot(src.id), el("span", "", src.label), el("span", "muted small", t("prices.multSpansLabel")), collapse);
  const list = el("div", "span-list");
  const err = el("p", "err");
  const check = () => {
    err.textContent = multSpanOverlap(spans);
    err.hidden = !err.textContent;
  };
  const changed = () => {
    priceDoc.multipliers.sources[src.id] = spans;
    check();
  };
  const value = (x) => {
    const v = el("input");
    v.type = "number";
    v.min = "0";
    v.step = "0.05";
    v.value = x.value ?? 1;
    v.setAttribute("aria-label", t("prices.multValue"));
    v.addEventListener("input", () => {
      x.value = v.value === "" ? 1 : Number(v.value);
      changed();
    });
    return v;
  };
  const remove = (x) => {
    const b = el("button", "x", "✕");
    b.type = "button";
    b.setAttribute("aria-label", t("prices.multRemove"));
    b.addEventListener("click", () => {
      spans.splice(spans.indexOf(x), 1);
      if (!spans.length) delete priceDoc.multipliers.sources[src.id];
      renderPrices();
    });
    return b;
  };
  const dated = spans.filter((x) => x.from || x.to).sort((a, b) => (b.from || "").localeCompare(a.from || ""));
  for (const x of dated) {
    const row = el("div", "span-row");
    const bound = (key, label) => {
      const d = el("input");
      d.type = "date";
      d.value = x[key] || "";
      d.setAttribute("aria-label", label);
      d.addEventListener("change", () => {
        if (d.value) x[key] = d.value;
        else delete x[key];
        changed();
      });
      return d;
    };
    row.append(bound("from", t("prices.multFrom")), el("span", "muted", t("prices.multTo")), bound("to", t("prices.multUntil")), value(x), remove(x));
    list.append(row);
  }
  for (const x of undated) {
    const row = el("div", "span-row");
    const other = el("span", "muted small", t("prices.multOther"));
    other.style.gridColumn = "1 / 4";
    row.append(other, value(x), remove(x));
    list.append(row);
  }
  const add = el("button", "link span-add", t("prices.multAdd"));
  add.type = "button";
  add.addEventListener("click", () => {
    // a month that starts where the latest span ends
    const ends = spans.map((x) => x.to || x.from).filter(Boolean).sort();
    const from = ends.length ? parseLocalDate(ends[ends.length - 1]) : new Date();
    spans.push({ value: 1, from: localDate(from), to: localDate(nextMonth(from)) });
    renderPrices();
  });
  box.append(head, list, add, err);
  check();
  return box;
}

function applySettingsView() {
  setLang(settingsView.settings.language);
  applyTheme(settingsView.settings.theme);
  NUMBERS = settingsView.settings.numbers || "metric";
  setCurrency(settingsView);
  applyPrivacy(!!settingsView.settings.privacy);
  applyI18n();
  renderSettings();
  if (snap) render(snap);
  renderStats();
  renderActivity();
  if (openSessionId && lastDetail) renderSessionDetail(lastDetail);
}

async function saveSettings(patch) {
  try {
    const r = await fetch("/api/settings?patch=1", { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(patch) });
    if (!r.ok) throw new Error(await r.text());
    settingsView = await r.json();
    if (--unsaved === 0) desired = null;
    applySettingsView();
    $("saved").textContent = t("settings.saved");
    setTimeout(() => ($("saved").textContent = ""), 1500);
  } catch (e) {
    unsaved--;
    desired = null;
    $("saved").textContent = String(e).replace(/^Error: /, "");
    refreshSettings();
  }
}

$("set-claude-quota").addEventListener("change", (e) => changeSetting({ claudeQuota: e.target.checked }));

$("set-alert-quota").addEventListener("change", (e) => {
  const q = e.target.value.split(/[,，\s]+/).map(Number).filter((x) => x > 0 && x <= 100);
  patchNested("alerts", { quota: q });
});
for (const [id, key] of [["set-alert-pace", "pace"], ["set-alert-budget", "budget"], ["set-alert-peak", "peak"], ["set-alert-slow", "slow"], ["set-alert-cost-jump", "costJump"], ["set-alert-expiring", "expiring"]]) {
  $(id).addEventListener("change", (e) => patchNested("alerts", { [key]: e.target.checked }));
}
for (const [id, key] of [["set-alert-cost-percent", "costJumpPercent"], ["set-alert-cost-usd", "costJumpUSD"], ["set-alert-expiring-percent", "expiringPercent"]]) {
  $(id).addEventListener("change", ({ target }) => {
    if (target.validity.valid && target.valueAsNumber > 0) patchNested("alerts", { [key]: target.valueAsNumber });
    else target.value = curSettings().alerts[key];
  });
}
$("set-currency").addEventListener("change", (e) => {
  const code = e.target.value;
  const old = (desired || settingsView.settings).currency || {};
  patchNested("currency", { code, rate: code === "USD" ? 1 : old.code === code ? old.rate : 1 });
});
$("set-rate").addEventListener("change", (e) => {
  const r = Number(e.target.value);
  if (r > 0) patchNested("currency", { rate: r });
});
for (const [id, key] of [["set-budget-daily", "daily"], ["set-budget-monthly", "monthly"]]) {
  $(id).addEventListener("change", (e) => {
    const rate = ((desired || settingsView.settings).currency || {}).rate || 1;
    const v = Number(e.target.value);
    patchNested("budget", { [key]: v > 0 ? +(v / rate).toFixed(6) : 0 });
  });
}
$("set-login").addEventListener("change", (e) => changeSetting({ launchAtLogin: e.target.checked }));
$("set-shortcut").addEventListener("change", (e) => changeSetting({ shortcut: e.target.value }));
$("set-updates").addEventListener("change", async (e) => {
  changeSetting({ updateCheck: e.target.checked });
  if (e.target.checked) {
    await saving;
    try { settingsView = await post("/api/update"); renderSettings(); } catch { /* shown on the next open */ }
  }
});
$("set-orb").addEventListener("change", (e) => patchNested("orb", { on: e.target.checked }));
$("set-auto-update").addEventListener("change", (e) => changeSetting({ autoUpdate: e.target.checked }));
$("update-install").addEventListener("click", async (e) => {
  e.target.disabled = true;
  try { settingsView = await post("/api/update/install"); renderSettings(); } catch (err) { $("update-status").textContent = String(err).replace(/^Error: /, ""); }
  e.target.disabled = false;
  // while it downloads, keep the step shown; the app restarts when done
  const poll = setInterval(async () => {
    try {
      settingsView = await (await fetch("/api/settings", { cache: "no-store" })).json();
      renderSettings();
      if (!(settingsView.updateState || {}).step) clearInterval(poll);
    } catch { clearInterval(poll); }
  }, 1000);
});
$("status-refresh").addEventListener("click", async (e) => {
  e.target.disabled = true;
  $("status-sub").textContent = t("status.checking");
  await refreshStatus(true);
  e.target.disabled = false;
});
$("set-status-check").addEventListener("change", async (e) => {
  changeSetting({ statusCheck: e.target.checked });
  await saving;
  refreshStatus(e.target.checked);
});
$("set-status-auto").addEventListener("change", async (e) => {
  const ids = ((statusView && statusView.providers) || []).map((p) => p.id);
  changeSetting(e.target.checked ? { statusCustom: false } : { statusCustom: true, statusProviders: ids });
  await saving;
  refreshStatus();
});
const sourceDialog = $("source-diagnostics");
let diagnosticsSource = null;
let diagnosticsUsage = null;
let diagnosticsRequest = null;

function openSourceDiagnostics(source) {
  diagnosticsSource = source;
  diagnosticsUsage = null;
  $("source-diagnostics-title").textContent = t("sourceDiag.title", { tool: source.label });
  $("source-diagnostics-status").hidden = false;
  $("source-diagnostics-status").textContent = t("sourceDiag.loading");
  $("source-diagnostics-result").hidden = true;
  sourceDialog.showModal();
  refreshSourceDiagnostics();
}

async function refreshSourceDiagnostics() {
  if (!sourceDialog.open || !diagnosticsSource || diagnosticsRequest) return;
  const source = diagnosticsSource;
  const controller = new AbortController();
  diagnosticsRequest = controller;
  const status = $("source-diagnostics-status");
  try {
    const response = await fetch("/api/sources/" + encodeURIComponent(source.id) + "/diagnostics", {
      cache: "no-store", signal: controller.signal,
    });
    if (!response.ok) throw new Error("collection status unavailable");
    const data = await response.json();
    if (controller.signal.aborted) return;
    diagnosticsUsage = data;
    const paths = $("source-diagnostics-paths");
    paths.replaceChildren(...(data.paths || []).map((path) => el("code", "mono", path)));
    if (!paths.hasChildNodes()) paths.textContent = t(source.online ? "sourceDiag.online" : "sourceDiag.noPath");
    $("source-diagnostics-success").textContent = data.successMs ?
      new Date(data.successMs).toLocaleString(LANG) : t("sourceDiag.noSuccess");
    $("source-diagnostics-requests").textContent = t("priceReview.diagnosisSummary", { n: data.requests.toLocaleString(LANG) });
    const failure = $("source-diagnostics-failure");
    failure.textContent = t(!data.enabled ? "sourceDiag.off" : data.failure ? "sourceDiag.reason." + data.failure :
      !data.detected && !data.successMs ? "sourceDiag.missingSource" : data.successMs ? "sourceDiag.ok" : "sourceDiag.waiting");
    if (data.enabled && data.failurePath) failure.append(el("code", "mono", data.failurePath));
    const prices = $("source-diagnostics-prices");
    prices.hidden = !data.ready || !data.missing;
    prices.textContent = t("priceReview.group.missing", { n: data.missing.toLocaleString(LANG) });
    status.textContent = data.ready ? "" : t("sourceDiag.loading");
    status.hidden = data.ready;
    $("source-diagnostics-result").hidden = false;
  } catch {
    if (!controller.signal.aborted) {
      status.hidden = false;
      status.textContent = t("sourceDiag.error");
    }
  } finally {
    if (diagnosticsRequest === controller) diagnosticsRequest = null;
  }
}

$("source-diagnostics-prices").addEventListener("click", () => {
  if (!diagnosticsUsage?.missing || !diagnosticsSource || !snap?.ready || priceSyncing || priceBinding || historyRepricing) return;
  const { date } = diagnosticsUsage;
  const source = diagnosticsSource.id;
  sourceDialog.close();
  openPriceReview({ from: date, through: date }, source);
});
sourceDialog.addEventListener("close", () => {
  diagnosticsRequest?.abort();
  diagnosticsRequest = null;
  diagnosticsSource = null;
  diagnosticsUsage = null;
});

let priceSyncing = false;
let historyRepricing = false;
let pricePreviewController = null;
let priceReview = null;
let priceDiagnosis = null;
let priceReviewSource = "";
let priceRefreshPending = false;
let priceBinding = false;
let bindingIssue = null;
function renderPriceActions() {
  const reviewing = pricePreviewController !== null;
  const unavailable = priceSyncing || priceBinding || historyRepricing || !snap?.ready;
  const changing = priceSyncing || priceBinding || historyRepricing;
  $("price-sync-now").disabled = changing;
  $("price-review-sync").disabled = changing || reviewing;
  $("price-reprice").disabled = unavailable;
  $("price-reprice-months").disabled = reviewing || changing;
  $("price-review-preview").disabled = reviewing || unavailable;
  $("price-review-confirm").disabled = reviewing || unavailable || !priceReview?.id;
  $("price-review-close").disabled = priceBinding || historyRepricing;
  $("price-bind-target").disabled = reviewing || changing;
  $("price-bind-cancel").disabled = priceBinding;
  $("price-bind-save").disabled = unavailable || !$("price-bind-target").value;
  for (const button of document.querySelectorAll(".price-bind-entry")) {
    button.disabled = reviewing || unavailable;
  }
}
$("set-price-sync").addEventListener("change", (e) => changeSetting({ priceSync: e.target.checked }));
$("price-sync-now").addEventListener("click", () => syncPrices(false));
$("price-review-sync").addEventListener("click", () => syncPrices(true));

function priceCatalog(version, updated) {
  $("price-review-catalog").textContent = version ?
    t("priceReview.catalog", { v: version, d: updated || "—" }) : "—";
}

function markPricesChanged() {
  if (snap) snap.ready = false;
  statsPricing = null;
  priceReview = null;
  resetPriceBinding();
  if (priceDialog.open) {
    priceRefreshPending = true;
    $("price-review-result").hidden = true;
    priceStatus.textContent = t("priceReview.reading");
  }
}

async function syncPrices(inDialog) {
  if (priceSyncing || priceBinding || historyRepricing || (inDialog && pricePreviewController)) return;
  priceSyncing = true;
  renderPriceActions();
  const status = $(inDialog ? "price-review-catalog-status" : "price-sync-status");
  status.hidden = false;
  status.textContent = t("priceSync.checking");
  try {
    const result = await post("/api/prices/sync");
    settingsView = { ...settingsView, ...result };
    const note = result.syncError ? t("priceSync.failed") : result.changed ? t("priceSync.updated") : t("priceSync.upToDate");
    renderPriceSync(settingsView, note);
    if (inDialog) {
      status.textContent = result.syncError ? `${note} · ${result.syncError}` : note;
      priceCatalog(result.priceTable.version, result.priceTable.updated);
    }
    if (result.changed) markPricesChanged();
  } catch (err) {
    status.textContent = err.message.trim();
  } finally {
    priceSyncing = false;
    renderPriceActions();
  }
}

const priceDialog = $("price-review");
const priceStatus = $("price-review-status");

function reviewItem(title, meta, reason) {
  const item = el("li");
  item.append(el("b", "", title), el("p", "price-review-note", meta), el("p", "", reason));
  return item;
}

function showPriceReview(review) {
  priceCatalog(review.pricesVersion, review.pricesUpdated);
  $("price-review-dates").textContent = `${review.from} – ${review.through}`;
  $("price-review-before").textContent = usdCents(review.beforeCostMicro);
  $("price-review-after").textContent = usdCents(review.afterCostMicro);
  const diff = review.afterCostMicro - review.beforeCostMicro;
  $("price-review-delta").textContent = usdCents(diff, true);
  $("price-review-summary").textContent = t("priceReview.summary", review);

  const unpriced = (review.unpriced || []).filter((issue) => !priceReviewSource || priceReviewSource === issue.source);
  const span = review.diagnosis;
  $("price-review-diagnosis-dates").textContent = span.from === span.through ? span.from : `${span.from} – ${span.through}`;
  const total = unpriced.reduce((sum, issue) => sum + issue.count, 0);
  const summary = $("price-review-diagnosis-summary");
  summary.hidden = total === 0;
  summary.textContent = t("priceReview.diagnosisSummary", { n: total.toLocaleString(LANG) });
  $("price-review-unpriced-empty").hidden = total > 0;

  const groups = {
    missing: unpriced.filter((issue) => issue.reason !== "priced_now" && issue.reason !== "no_public_rate"),
    backfill: unpriced.filter((issue) => issue.reason === "priced_now"),
    "no-public-rate": unpriced.filter((issue) => issue.reason === "no_public_rate"),
  };
  for (const [id, issues] of Object.entries(groups)) {
    const count = issues.reduce((sum, issue) => sum + issue.count, 0);
    $(`price-review-${id}-group`).hidden = count === 0;
    $(`price-review-${id}-title`).textContent = t(`priceReview.group.${id}`, { n: count.toLocaleString(LANG) });
    $(`price-review-${id}-list`).replaceChildren(...issues.map((issue) => {
      const autoReview = issue.reason === "no_public_rate" && issue.model === "codex-auto-review";
      const item = reviewItem(
        label(issue.source),
        t("priceReview.issueMeta", issue),
        autoReview ? t("priceReview.codexAutoReview") : issue.detail || t("priceReview.reason." + issue.reason),
      );
      item.insertBefore(el("p", "mono", issue.reason === "missing_model" || issue.model === "unknown" ? t("priceReview.noModel") :
        t("priceReview.rawModel", { id: issue.model })), item.lastChild);
      if (issue.canBind) {
        const bind = el("button", "link small-link price-bind-entry", t("priceBind.open"));
        bind.type = "button";
        bind.addEventListener("click", () => openPriceBinding(issue));
        item.append(bind);
      }
      return item;
    }));
  }
  const skips = review.skips || [];
  $("price-review-skip-section").hidden = skips.length === 0;
  $("price-review-skips").replaceChildren(...skips.map((skip) => reviewItem(
    label(skip.source),
    t("priceReview.skipMeta", { date: skip.date, archived: skip.archivedRequests, replayed: skip.replayedRequests }),
    t("priceReview.skip." + skip.reason),
  )));
  $("price-review-result").hidden = false;
}

function resetPriceBinding() {
  bindingIssue = null;
  $("price-bind").hidden = true;
  $("price-bind-target").replaceChildren();
}

async function openPriceBinding(issue) {
  bindingIssue = issue;
  $("price-bind-model").textContent = `${label(issue.source)} · ${t("priceReview.rawModel", { id: issue.model })}`;
  const target = $("price-bind-target");
  const status = $("price-bind-status");
  target.replaceChildren(new Option(t("priceBind.choose"), ""));
  $("price-bind").hidden = false;
  status.textContent = t("priceBind.loading");
  renderPriceActions();
  try {
    const response = await fetch("/api/prices/models", { cache: "no-store" });
    if (!response.ok) throw new Error(t("sourceDiag.error"));
    const models = await response.json();
    if (bindingIssue !== issue) return;
    for (const model of models) target.add(new Option(model, model));
    status.textContent = "";
    target.focus();
  } catch (err) {
    if (bindingIssue === issue) status.textContent = t("priceBind.failed", { error: err.message });
  }
}

$("price-bind-target").addEventListener("change", renderPriceActions);
$("price-bind-cancel").addEventListener("click", resetPriceBinding);
$("price-bind").addEventListener("submit", async (event) => {
  event.preventDefault();
  const target = $("price-bind-target").value;
  if (!bindingIssue || !target || priceSyncing || priceBinding || historyRepricing || pricePreviewController || !snap?.ready) return;
  priceBinding = true;
  renderPriceActions();
  const { source, model } = bindingIssue;
  try {
    const bindings = await post("/api/prices/bind", { source, model, target });
    if (priceDoc) priceDoc.bindings = bindings;
    const status = $("price-review-catalog-status");
    status.textContent = t("priceBind.saved");
    status.hidden = false;
    markPricesChanged();
  } catch (err) {
    $("price-bind-status").textContent = t("priceBind.failed", { error: err.message.trim() });
  } finally {
    priceBinding = false;
    renderPriceActions();
  }
});

async function loadPriceReview() {
  if (pricePreviewController || historyRepricing || priceSyncing || priceBinding || !snap?.ready) return;
  const controller = new AbortController();
  pricePreviewController = controller;
  resetPriceBinding();
  priceReview = null;
  $("price-review-backup").hidden = true;
  $("price-review-backup").open = false;
  $("price-review-result").hidden = true;
  priceStatus.textContent = t("priceReview.reading");
  renderPriceActions();
  try {
    const months = Number($("price-reprice-months").value);
    const review = await post("/api/prices/reprice/preview", { months, diagnosis: priceDiagnosis }, controller.signal);
    if (controller.signal.aborted) return;
    priceReview = review;
    showPriceReview(review);
    priceStatus.textContent = t(review.id ? "priceReview.ready" :
      review.unpriced?.length ? "priceReview.noBackfill" : "priceReview.noChanges");
  } catch (err) {
    if (!controller.signal.aborted) {
      priceStatus.textContent = err.status === 409 ? t("priceReview.stale") : t("priceReview.failed", { error: err.message.trim() });
    }
  } finally {
    if (pricePreviewController === controller) pricePreviewController = null;
    renderPriceActions();
  }
}

function openPriceReview(diagnosis, source = "") {
  if (priceDialog.open || priceSyncing || priceBinding || historyRepricing || !snap?.ready) return;
  priceDiagnosis = diagnosis;
  priceReviewSource = source;
  $("price-review-title").textContent = source ? `${t("priceReview.title")} · ${label(source)}` : t("priceReview.title");
  $("price-review-catalog-status").hidden = true;
  priceCatalog(snap.pricesVersion, snap.pricesUpdated);
  $("price-review-result").prepend($(priceDiagnosis ? "price-review-diagnosis" : "price-review-cost-section"));
  priceDialog.showModal();
  loadPriceReview();
}

for (const id of ["unpriced", "stats-unpriced", "price-reprice"]) {
  $(id).addEventListener("click", () => {
    const diagnosis = id === "stats-unpriced" ? { from: periodView.from, through: periodView.to } :
      id === "unpriced" ? { from: snap.today.date, through: snap.today.date } : null;
    openPriceReview(diagnosis);
  });
}
$("price-review-preview").addEventListener("click", loadPriceReview);
$("price-reprice-months").addEventListener("change", () => {
  priceReview = null;
  resetPriceBinding();
  $("price-review-result").hidden = true;
  $("price-review-backup").hidden = true;
  $("price-review-backup").open = false;
  priceStatus.textContent = t("priceReview.rangeChanged");
  renderPriceActions();
  refreshStatsPricing();
});
priceDialog.addEventListener("cancel", (event) => {
  if (historyRepricing || priceBinding) event.preventDefault();
});
priceDialog.addEventListener("close", () => {
  pricePreviewController?.abort();
  pricePreviewController = null;
  priceReview = null;
  priceDiagnosis = null;
  priceReviewSource = "";
  priceRefreshPending = false;
  resetPriceBinding();
  renderPriceActions();
});
$("price-review-confirm").addEventListener("click", async () => {
  if (!priceReview?.id || historyRepricing) return;
  const id = priceReview.id;
  priceReview = null;
  historyRepricing = true;
  priceStatus.textContent = t("priceReview.writing");
  renderPriceActions();
  try {
    const result = await post("/api/prices/reprice", { id });
    $("price-review-result").hidden = true;
    priceStatus.textContent = t("priceReview.saved", result);
    if (result.backup) {
      $("price-review-backup-path").textContent = result.backup;
      $("price-review-backup").hidden = false;
    }
    statsPricing = null;
    if (prefs.tab === "stats") await refreshPeriod(true);
  } catch (err) {
    priceStatus.textContent = err.status === 409 ? t("priceReview.stale") : t("priceReview.failed", { error: err.message.trim() });
  } finally {
    historyRepricing = false;
    renderPriceActions();
  }
});
$("set-archive").addEventListener("change", (e) => {
  $("set-archive-time").disabled = !e.target.checked;
  patchNested("archive", { off: !e.target.checked });
});
$("set-archive-time").addEventListener("change", (e) => {
  if (!e.target.validity.valid) {
    e.target.value = curSettings().archive?.time || "";
    return;
  }
  patchNested("archive", { time: e.target.value });
});
let icloudData = null;
let icloudPending = null;
let icloudRendered = "";
let icloudProblem = "";
let icloudQueued = false;

function icloudEnabled() {
  return !!(settingsView?.iCloudSupported && curSettings().iCloudSync);
}

function icloudRange() {
  if (prefs.tab === "settings") return "from=" + encodeURIComponent(snap?.today?.date || "");
  if (prefs.tab !== "stats" || periodView?.period !== prefs.period) return null;
  const from = prefs.period === "all" ? "" : periodView.from;
  return new URLSearchParams({ from, to: periodView.to }).toString();
}

function icloudStatus(data) {
  const parts = [];
  if (icloudQueued) parts.push(t("icloud.queued"));
  if (icloudProblem || data?.problem) parts.push(t("icloud." + (icloudProblem || data.problem)));
  if (data?.lastOKMs) parts.push(t("icloud.checked", { time: clock(data.lastOKMs, true) }));
  return parts.join(" · ") || t("icloud.waiting");
}

function icloudRow(name, totals, updatedMs) {
  const row = el("tr");
  const label = el("th", "", name);
  label.scope = "row";
  if (updatedMs && updatedMs > 0) {
    label.append(el("br"), el("small", "muted", t("icloud.updated", { time: clock(updatedMs, true) })));
  }
  row.append(label, el("td", "", totals.requests.toLocaleString(LANG)),
    el("td", "", tokens(totals.input + totals.output)), el("td", "", usd(totals.costMicro)));
  return row;
}

function renderICloud() {
  const supported = !!settingsView?.iCloudSupported;
  const enabled = icloudEnabled();
  const toggle = $("set-icloud");
  toggle.disabled = !supported;
  toggle.checked = enabled;
  $("icloud-note").textContent = settingsView ? t(supported ? "icloud.note" : "icloud.unsupported") : "";
  $("icloud-controls").hidden = !enabled;
  $("icloud-stats").hidden = !enabled;

  const data = icloudData?.query === icloudRange() ? icloudData.view : null;
  const status = icloudStatus(data);
  const settingsStatus = $("icloud-status");
  if (settingsStatus.textContent !== status) settingsStatus.textContent = status;
  $("icloud-stats-status").textContent = status;
  if (!enabled || prefs.tab !== "stats") return;

  const key = JSON.stringify([data?.devices, data?.totals, LANG, NUMBERS, CUR.code, CUR.rate]);
  if (key === icloudRendered) return;
  icloudRendered = key;
  const rows = (data?.devices || []).map((device) => {
    const name = device.local ? t("icloud.localDevice") : t("icloud.peer", { id: device.id.slice(0, 8) });
    return icloudRow(name, device, device.updatedMs);
  });
  $("icloud-device-rows").replaceChildren(...rows);
  $("icloud-device-total").replaceChildren(...(rows.length ? [icloudRow(t("icloud.total"), data.totals)] : []));
  $("icloud-device-rows").closest("table").hidden = !rows.length;
}

async function refreshICloud() {
  const query = icloudEnabled() ? icloudRange() : null;
  if (icloudPending && icloudPending.query !== query) icloudPending.controller.abort();
  if (query === null || icloudPending?.query === query) {
    if (!icloudEnabled()) {
      icloudData = null;
      icloudProblem = "";
      icloudQueued = false;
    }
    renderICloud();
    return;
  }

  const request = { query, controller: new AbortController() };
  icloudPending = request;
  try {
    const r = await fetch("/api/icloud/usage?" + query, { cache: "no-store", signal: request.controller.signal });
    if (!r.ok) throw new Error();
    const view = await r.json();
    if (request.controller.signal.aborted || !icloudEnabled()) return;
    icloudData = { query, view };
    icloudProblem = "";
    icloudQueued = false;
  } catch {
    if (!request.controller.signal.aborted) icloudProblem = "network";
  } finally {
    if (icloudPending === request) {
      icloudPending = null;
      renderICloud();
    }
  }
}

$("set-icloud").addEventListener("change", (e) => {
  changeSetting({ iCloudSync: e.target.checked });
  renderICloud();
  saving.then(refreshICloud);
});
$("icloud-sync-now").addEventListener("click", async ({ currentTarget: button }) => {
  button.disabled = true;
  try {
    await saving;
    await post("/api/icloud/sync");
    icloudQueued = true;
    icloudProblem = "";
  } catch {
    icloudProblem = "network";
  } finally {
    button.disabled = false;
    renderICloud();
  }
});

let archiveManagement = null;
let archiveManagementPending = false;
let archiveManagementAt = 0;
let archiveCleanupBusy = false;
let archiveCleanupPlan = null;
let archiveRetentionChoice = null;

function archiveBytes(value) {
  const bytes = Math.max(0, Number(value) || 0);
  if (bytes < 1024) return bytes.toLocaleString() + " B";
  const unit = bytes < 1024 ** 2 ? 1 : bytes < 1024 ** 3 ? 2 : 3;
  return (bytes / 1024 ** unit).toLocaleString(LANG, { maximumFractionDigits: 1 }) + " " + ["B", "KB", "MB", "GB"][unit];
}

function archiveManageError(status) {
  return t(status === 503 ? "archive.loading" : status === 409 ? "archiveManage.stale" : status === 400 ? "archiveManage.invalid" : "archiveManage.failed");
}

function renderArchiveManagement() {
  const data = archiveManagement;
  $("archive-cleanup-preview").disabled = archiveCleanupBusy || !snap?.ready || !data;
  $("set-archive-retention").disabled = archiveCleanupBusy || !snap?.ready;
  if (!data) return;
  $("archive-size").textContent = t(data.days ? "archiveManage.stats" : "archiveManage.empty", {
    size: archiveBytes(data.bytes), days: data.days.toLocaleString(), from: data.from, through: data.through,
  });
  $("archive-source-sizes").replaceChildren(...(data.sources || []).map((row) => el("li", "", t("archiveManage.source", {
    tool: label(row.source), size: archiveBytes(row.bytes), days: row.days.toLocaleString(),
  }))));
  const select = $("archive-cleanup-source");
  const sourceList = [...new Set([...(snap?.sources || []).map((row) => row.id), ...(data.sources || []).map((row) => row.source)])].sort();
  const sourceOptionsKey = LANG + JSON.stringify(sourceList);
  if (select.dataset.sources !== sourceOptionsKey) {
    const selected = select.value;
    select.replaceChildren(new Option(t("archiveManage.allTools"), ""), ...sourceList.map((source) => new Option(label(source), source)));
    select.value = sourceList.includes(selected) ? selected : "";
    select.dataset.sources = sourceOptionsKey;
  }
  const status = data.retentionStatus || {};
  const node = $("archive-retention-status");
  node.hidden = !status.error && !status.atMs;
  node.classList.toggle("sensitive", !!status.backup);
  node.title = status.error || "";
  node.textContent = status.error ? t("archiveManage.retentionFailed") : status.atMs ? t("archiveManage.retentionDone", {
    time: clock(status.atMs, true), path: PRIVATE ? "•••" : status.backup || "—",
  }) : "";
}

async function refreshArchiveManagement() {
  if (archiveManagementPending || !snap?.ready) return;
  archiveManagementPending = true;
  archiveManagementAt = Date.now();
  try {
    const response = await fetch("/api/archive/manage", { cache: "no-store" });
    if (!response.ok) {
      archiveManagement = null;
      renderArchiveManagement();
      $("archive-size").textContent = archiveManageError(response.status);
      return;
    }
    archiveManagement = await response.json();
    renderArchiveManagement();
  } catch {
    archiveManagement = null;
    renderArchiveManagement();
    $("archive-size").textContent = t("archiveManage.failed");
  } finally {
    archiveManagementPending = false;
  }
}

function archiveCleanupDates() {
  const custom = $("archive-cleanup-range").value === "custom";
  $("archive-cleanup-dates").hidden = !custom;
  $("archive-cleanup-through").required = custom;
  const yesterday = new Date();
  yesterday.setDate(yesterday.getDate() - 1);
  for (const id of ["archive-cleanup-from", "archive-cleanup-through"]) {
    $(id).max = localDate(yesterday);
    $(id).disabled = !custom;
  }
}
$("archive-cleanup-range").addEventListener("change", archiveCleanupDates);

const archiveCleanupDialog = $("archive-cleanup-dialog");
function showArchiveCleanupDialog() {
  $("archive-cleanup-dialog-status").textContent = "";
  $("archive-cleanup-dialog-status").classList.remove("sensitive");
  $("archive-cleanup-confirm").hidden = false;
  $("archive-cleanup-confirm").disabled = false;
  if (!archiveCleanupDialog.open) archiveCleanupDialog.showModal();
}

$("archive-cleanup-form").addEventListener("submit", async (event) => {
  event.preventDefault();
  if (archiveCleanupBusy || !snap?.ready) return;
  archiveCleanupDates();
  if (!event.currentTarget.reportValidity()) return;
  const custom = $("archive-cleanup-range").value === "custom";
  const query = { source: $("archive-cleanup-source").value };
  if (custom) {
    query.from = $("archive-cleanup-from").value;
    query.through = $("archive-cleanup-through").value;
    if (query.from && query.from > query.through) {
      $("archive-cleanup-status").textContent = t("archiveManage.invalid");
      return;
    }
  } else query.months = Number($("archive-cleanup-range").value);
  archiveCleanupBusy = true;
  archiveCleanupPlan = null;
  archiveRetentionChoice = null;
  $("archive-cleanup-status").textContent = t("archiveManage.loading");
  renderArchiveManagement();
  try {
    await saving;
    const result = await post("/api/archive/cleanup/preview", query);
    archiveCleanupPlan = result;
    $("archive-cleanup-status").textContent = "";
    $("archive-cleanup-title").textContent = t("archiveManage.preview");
    $("archive-cleanup-summary").textContent = result.requests ? t("archiveManage.summary", {
      requests: result.requests.toLocaleString(), days: result.days.toLocaleString(), size: archiveBytes(result.bytes),
    }) : t("archiveManage.noMatch");
    $("archive-cleanup-scope").textContent = t("archiveManage.scope", {
      tool: query.source ? label(query.source) : t("archiveManage.allTools"),
      from: result.from || t("archiveManage.beginning"), through: result.through,
    });
    $("archive-cleanup-confirm").textContent = t("archiveManage.confirm");
    showArchiveCleanupDialog();
    $("archive-cleanup-confirm").disabled = !result.requests;
  } catch (error) {
    $("archive-cleanup-status").textContent = archiveManageError(error.status);
  } finally {
    archiveCleanupBusy = false;
    renderArchiveManagement();
  }
});

$("set-archive-retention").addEventListener("change", ({ target }) => {
  const months = Number(target.value);
  const current = curSettings().archive?.retentionMonths || 0;
  target.value = String(current);
  if (months === current) return;
  if (!months) {
    patchNested("archive", { retentionMonths: 0 });
    return;
  }
  archiveRetentionChoice = months;
  archiveCleanupPlan = null;
  $("archive-cleanup-title").textContent = t("archiveManage.retention");
  $("archive-cleanup-summary").textContent = t("archiveManage.retentionConfirm", { months });
  $("archive-cleanup-scope").textContent = t("archiveManage.restoreRetention");
  $("archive-cleanup-confirm").textContent = t("archiveManage.enable");
  showArchiveCleanupDialog();
});

archiveCleanupDialog.addEventListener("cancel", (event) => {
  if (archiveCleanupBusy) event.preventDefault();
});
archiveCleanupDialog.addEventListener("close", () => {
  archiveCleanupPlan = null;
  archiveRetentionChoice = null;
});

$("archive-cleanup-confirm").addEventListener("click", async ({ currentTarget }) => {
  if (archiveCleanupBusy) return;
  if (archiveRetentionChoice != null) {
    const months = archiveRetentionChoice;
    patchNested("archive", { retentionMonths: months });
    archiveCleanupDialog.close();
    return;
  }
  const plan = archiveCleanupPlan;
  if (!plan?.id || !plan.requests) return;
  archiveCleanupBusy = true;
  currentTarget.disabled = true;
  const closeButton = archiveCleanupDialog.querySelector("form button");
  closeButton.disabled = true;
  $("archive-cleanup-dialog-status").textContent = t("archiveManage.working");
  renderArchiveManagement();
  try {
    await saving;
    const result = await post("/api/archive/cleanup/apply", { id: plan.id });
    archiveCleanupPlan = null;
    const message = t("archiveManage.done", { requests: result.requests.toLocaleString(), path: PRIVATE ? "•••" : result.backup });
    $("archive-cleanup-dialog-status").textContent = message;
    $("archive-cleanup-dialog-status").classList.add("sensitive");
    $("archive-cleanup-status").textContent = message;
    $("archive-cleanup-status").classList.add("sensitive");
    currentTarget.hidden = true;
    lastPeriodText = "";
    await refreshArchiveManagement();
  } catch (error) {
    $("archive-cleanup-dialog-status").textContent = archiveManageError(error.status);
    if (error.status === 409) archiveCleanupPlan = null;
  } finally {
    archiveCleanupBusy = false;
    closeButton.disabled = false;
    currentTarget.disabled = !archiveCleanupPlan;
    renderArchiveManagement();
  }
});
archiveCleanupDates();

let archiveReview = null;
let archiveReading;
let archiveBusy = false;
let archiveVisibleRows = 20;

function archiveErrorMessage(status) {
  if (status === 503) return t("archive.loading");
  return t(status === 409 ? "backup.stale" : status === 400 || status === 413 ? "backup.invalid" : "backup.failed");
}

function showArchiveReview() {
  const review = archiveReview;
  $("archive-review-data").hidden = !review;
  $("archive-review-confirm").disabled = archiveBusy || !review?.hasAdd;
  $("archive-review-settings").hidden = !review?.preferences;
  $("archive-review-settings").disabled = archiveBusy;
  $("archive-review-settings-note").hidden = !review?.preferences;
  if (!review) return;
  const entries = review.entries;
  const counts = { add: 0, duplicate: 0, conflict: 0, open: 0 };
  for (const r of entries) counts[r.status] += r.requests;
  $("archive-review-range").textContent = entries.length ? t("backup.range", {
    from: entries[0].date, to: entries[entries.length - 1].date,
  }) : t("backup.noHistory");
  $("archive-review-counts").textContent = t("backup.counts",
    Object.fromEntries(Object.entries(counts).map(([k, n]) => [k, n.toLocaleString()])));
  $("archive-review-details").hidden = !entries.length;
  $("archive-review-rows").replaceChildren(...entries.slice(0, archiveVisibleRows).map((r) => el("li", "", t("backup.row", {
    date: r.date, tool: label(r.source), requests: r.requests.toLocaleString(), status: t("backup." + r.status),
  }))));
  $("archive-review-more").hidden = archiveVisibleRows >= entries.length;
  $("archive-review-more").textContent = t("table.more", { n: entries.length });
}

$("archive-export").addEventListener("click", async ({ currentTarget: button }) => {
  button.disabled = true;
  const status = $("archive-transfer-status");
  status.textContent = "";
  try {
    await saving;
    const result = await post("/api/archive/export");
    status.textContent = t("export.saved", { p: result.path });
  } catch (e) {
    status.textContent = archiveErrorMessage(e.status);
  } finally {
    button.disabled = false;
  }
});
$("archive-import").addEventListener("click", () => $("archive-file").click());
$("archive-file").addEventListener("change", async ({ target }) => {
  const file = target.files[0];
  target.value = "";
  if (!file) return;
  archiveReading?.abort();
  const reading = new AbortController();
  archiveReading = reading;
  archiveReview = null;
  archiveVisibleRows = 20;
  const status = $("archive-review-status");
  status.textContent = t("backup.reading");
  $("archive-review-details").open = false;
  showArchiveReview();
  const dialog = $("archive-review");
  if (!dialog.open) dialog.showModal();
  try {
    await saving;
    const r = await fetch("/api/archive/preview", {
      method: "POST", headers: { "Content-Type": "application/json" }, signal: reading.signal, body: file,
    });
    if (!r.ok) {
      status.textContent = archiveErrorMessage(r.status);
      return;
    }
    const data = await r.json();
    if (reading.signal.aborted) return;
    archiveReview = { ...data, hasAdd: data.entries.some((r) => r.status === "add") };
    status.textContent = "";
    showArchiveReview();
  } catch {
    if (!reading.signal.aborted) status.textContent = t("backup.invalid");
  }
});
$("archive-review").addEventListener("close", ({ currentTarget }) => {
  if (!currentTarget.open) archiveReading?.abort();
});
$("archive-review-more").addEventListener("click", () => {
  archiveVisibleRows += 20;
  showArchiveReview();
});

async function applyArchive(preferences) {
  if (!archiveReview || archiveBusy) return;
  const review = archiveReview;
  archiveBusy = true;
  showArchiveReview();
  const status = $("archive-review-status");
  try {
    const result = await post("/api/archive/" + (preferences ? "preferences" : "restore"), { id: review.id });
    if (preferences) {
      review.preferences = false;
      desired = null;
      await refreshSettings(true);
    } else {
      review.hasAdd = false;
      lastPeriodText = "";
    }
    const message = t(preferences ? "backup.settingsApplied" : "backup.applied");
    status.textContent = result?.backup ? message + " " + t("export.saved", { p: result.backup }) : message;
    $("archive-transfer-status").textContent = message;
  } catch (e) {
    status.textContent = archiveErrorMessage(e.status);
    if (e.status === 409) archiveReview = null;
  } finally {
    archiveBusy = false;
    showArchiveReview();
  }
}
$("archive-review-confirm").addEventListener("click", () => applyArchive(false));
$("archive-review-settings").addEventListener("click", () => applyArchive(true));

$("set-wsl").addEventListener("change", (e) => changeSetting({ wsl: e.target.checked }));
$("set-homes").addEventListener("change", (e) => changeSetting({ homes: lines(e.target.value) }));
$("update-get").addEventListener("click", () => post("/api/open", { target: "releases" }).catch(() => {}));
$("open-plugins").addEventListener("click", () => post("/api/open", { target: "plugins" }).catch(() => {}));
$("open-data").addEventListener("click", () => post("/api/open", { target: "data" }).catch(() => {}));
$("open-library").addEventListener("click", () => post("/api/library/open").catch(() => {}));
$("prices-editor").addEventListener("toggle", (e) => { if (e.target.open) loadPrices(); });
$("price-add").addEventListener("click", () => { priceDoc.models.push({ id: "", prices: {} }); renderPrices(); });
for (const r of document.querySelectorAll('input[name="cost-mode"]')) {
  r.addEventListener("change", () => {
    if (r.value === "calculate") delete priceDoc.costMode;
    else priceDoc.costMode = r.value;
  });
}
$("prices-save").addEventListener("click", async () => {
  priceDoc.models = priceDoc.models.filter((m) => m.id);
  try {
    priceDoc = await post("/api/prices", priceDoc);
    priceDoc.models ||= [];
    priceDoc.multipliers ||= {};
    priceDoc.multipliers.sources ||= {};
    renderPrices();
    $("prices-status").textContent = t("prices.saved");
    refreshSettings();
  } catch (e) {
    $("prices-status").textContent = String(e).replace(/^Error: /, "");
  }
});
for (const fmtName of ["csv", "json"]) {
  $("export-" + fmtName).addEventListener("click", async () => {
    const st = $("export-status");
    if (PRIVATE && !(await ask(t("privacy.exportConfirm"), { ok: t("share.export") }))) return;
    try {
      const r = await post("/api/export", { period: prefs.period, format: fmtName });
      st.replaceChildren(document.createTextNode(t("export.saved", { p: r.path }) + " "));
      const show = el("button", "link", t("export.reveal"));
      show.type = "button";
      show.addEventListener("click", () => post("/api/open", { target: "export" }).catch(() => {}));
      st.append(show);
    } catch (e) {
      st.textContent = String(e).replace(/^Error: /, "");
    }
  });
}

$("reload").addEventListener("click", async () => {
  try {
    const r = await fetch("/api/reload", { method: "POST" });
    if (!r.ok) throw new Error(await r.text());
    settingsView = await r.json();
    renderSettings();
    $("saved").textContent = t("plugins.reloaded");
    setTimeout(() => ($("saved").textContent = ""), 1500);
  } catch (e) {
    $("saved").textContent = String(e);
  }
});

for (const [id, key] of [["set-language", "language"], ["set-menubar", "menuBar"], ["set-theme", "theme"], ["set-numbers", "numbers"]]) {
  $(id).addEventListener("change", (e) => {
    changeSetting({ [key]: e.target.value });
    if (key === "menuBar") renderMenuBarPreview();
  });
}
$("set-menubar-source").addEventListener("change", (e) => {
  changeSetting({ menuQuotaSource: e.target.value });
  renderMenuBarPreview();
});

// --- loop -----------------------------------------------------------------------

function render(s) {
  for (const src of s.sources || []) sourceInfo[src.id] = { label: src.label, color: src.color };
  syncPrivacy(!!s.privacy);
  $("loading").hidden = s.ready;
  renderPriceActions();
  if (prefs.tab === "settings") {
    renderArchiveStatus(s.archiveStatus);
    renderArchiveManagement();
    renderMenuBarPreview();
  }
  if (!s.ready) {
    $("loading-text").textContent = t("loading", { done: s.seedDone, total: s.seedTotal || "…" });
    return;
  }
  renderOverview(s);
  renderSessions(s);
  retip();
}

let ticks = 0;
async function tick() {
  try {
    const r = await fetch("/api/snapshot", { cache: "no-store" });
    snap = await r.json();
    render(snap);
    if (priceRefreshPending && snap.ready && priceDialog.open && !priceSyncing && !priceBinding) {
      priceRefreshPending = false;
      loadPriceReview();
    }
    if (quotaDialog.open && ticks % 15 === 0) refreshQuotaHistory(false);
    if (sourceDialog.open && ticks % 5 === 0) refreshSourceDiagnostics();
    if (prefs.tab === "stats" && ticks % 5 === 0) { refreshPeriod(); refreshActivity(); }
    if (prefs.tab === "settings" && ticks % 5 === 0) refreshICloud();
    if (prefs.tab === "settings" && prefs.settingsSection === "data" && Date.now() - archiveManagementAt > 30_000) refreshArchiveManagement();
    if (prefs.tab === "overview" && ticks % 10 === 0) refreshAlerts();
    if (ticks % 30 === 0) refreshStatus();
    if (prefs.tab === "sessions" && ticks % 5 === 0) refreshSessions();
    ticks++;
  } catch (e) {
    $("loading").hidden = false;
    $("loading-text").textContent = t("err.backend", { e });
  }
}

async function start() {
  setLang("auto");
  try {
    const r = await fetch("/api/settings", { cache: "no-store" });
    settingsView = await r.json();
    setLang(settingsView.settings.language);
    applyTheme(settingsView.settings.theme);
    NUMBERS = settingsView.settings.numbers || "metric";
    setCurrency(settingsView);
    applyPrivacy(!!settingsView.settings.privacy);
  } catch { /* defaults */ }
  applyI18n();
  fetch("/api/locale", { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ lang: navigator.language || "" }) }).catch(() => {});
  seg("period", prefs.period, (v) => {
    prefs.period = v;
    focus = "";
    costAttribution.all = costAttribution.error = false;
    save("prefs", prefs);
    renderCostAttribution();
    refreshPeriod(true);
  });
  seg("cost-attribution-dim", costAttribution.dim, (v) => {
    costAttribution.dim = v;
    costAttribution.all = false;
    renderCostAttribution();
  });
  $("d-cost").addEventListener("click", () => {
    costAttribution.open = !costAttribution.open;
    costAttribution.error = false;
    hideTip();
    renderCostAttribution();
    refreshPeriod(true);
  });
  $("cost-attribution-more").addEventListener("click", () => {
    costAttribution.all = !costAttribution.all;
    renderCostAttribution();
  });
  seg("sessions-range", sessionsRange, setSessionsRange);
  $("session-search").addEventListener("submit", searchSessions);
  $("sd-conversation").addEventListener("click", toggleConversation);
  $("sd-message-prev").addEventListener("click", showEarlierMessages);
  $("sd-message-more").addEventListener("click", showMoreMessages);
  $("sd-export").addEventListener("click", (e) => sessionAction("export", e.currentTarget));
  $("sd-project").addEventListener("click", (e) => sessionAction("project", e.currentTarget));
  $("dim-filter").addEventListener("input", (e) => { dimFilter = e.target.value.trim().toLowerCase(); renderStats(); });
  $("dim-more").addEventListener("click", () => { dimAll = !dimAll; renderStats(); });
  $("speed-more").addEventListener("click", () => { speedAll = !speedAll; renderStats(); });
  $("sd-more").addEventListener("click", () => { sdAll = !sdAll; renderRequestRows(); });
  $("session-back").addEventListener("click", closeSession);
  seg("chart-by", prefs.chartBy || "source", (v) => { prefs.chartBy = v; save("prefs", prefs); renderStats(); });
  seg("today-by", prefs.todayBy || "source", (v) => { prefs.todayBy = v; save("prefs", prefs); if (snap) renderTodayRows(snap.today); });
  seg("metric", prefs.metric, (v) => { prefs.metric = v; save("prefs", prefs); renderStats(); });
  seg("dim", prefs.dim, (v) => { prefs.dim = v; dimAll = false; save("prefs", prefs); renderStats(); });
  $("to-sessions").addEventListener("click", () => showTab("sessions"));
  $("overview-cost-link").addEventListener("click", showCostAlert);
  $("overview-quota-link").addEventListener("click", openQuotaHistory);
  quotaWindow.addEventListener("change", renderQuotaHistory);
  quotaDetails.addEventListener("toggle", () => {
    if (quotaDialog.open && !$("quota-history-data").hidden) renderQuotaHistory();
  });
  quotaDialog.addEventListener("close", () => {
    quotaHistoryRequest?.abort();
    quotaHistoryRequest = undefined;
  });
  $("quit").addEventListener("click", () => fetch("/api/quit", { method: "POST" }));
  startFeatures();
  showSettingsSection(prefs.settingsSection || "general");
  showTab(prefs.tab || "overview");
  window.addEventListener("hashchange", openCostAlertLink);
  openCostAlertLink();
  openMenuBarLink();
  // the app may have changed settings while the panel was hidden (the
  // tray's orb item, the orb's position): read them again when shown
  document.addEventListener("visibilitychange", async () => {
    if (document.hidden) return;
    await saving; // every change made here is saved by then
    desired = null;
    refreshSettings();
  });
  refreshAlerts();
  renderSettings();
  restorePlace();
  tick();
  setInterval(tick, 1000);
}
// start() runs from features.js, the last script

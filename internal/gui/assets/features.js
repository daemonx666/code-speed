"use strict";

// Specs 2–4 in the panel: speed against usual, the mode dimension and
// concurrency; privacy mode, the custom menu bar and speed titles; the
// year in review, the GitHub card and the activity export.
// app.js calls in here; everything shared (t, el, $, usd, changeSetting…)
// comes from there.

// --- privacy -----------------------------------------------------------------

// applyPrivacy shows the panel as privacy mode is: the app's answers are
// masked already; here amounts typed by hand, the bar and the blurring.
let privacyKnown = false;
function applyPrivacy(on) {
  if (privacyKnown && on !== PRIVATE) startOver();
  privacyKnown = true;
  PRIVATE = on;
  document.documentElement.classList.toggle("privacy", on);
  $("privacy-bar").hidden = !on;
}

// syncPrivacy catches privacy mode turned on or off from the tray or the
// shortcut: the next snapshot says so.
function syncPrivacy(on) {
  if (on === PRIVATE) return;
  applyPrivacy(on);
}

// startOver loads the page again when privacy mode changes. What the page
// has shown is in many places (an open conversation, search hits, dialogs,
// tooltips, the answers it keeps): this way none of it stays on screen.
let startingOver = false;
async function startOver() {
  if (startingOver) return;
  startingOver = true;
  const place = JSON.stringify({ y: scrollY, focus: document.activeElement?.id || "" });
  document.documentElement.classList.add("starting-over"); // hidden at once
  await saving;
  try { sessionStorage.setItem("cs.place", place); } catch { /* it opens at the top */ }
  location.reload();
}

// restorePlace puts the page back where startOver left it.
function restorePlace() {
  let place = null;
  try {
    place = JSON.parse(sessionStorage.getItem("cs.place"));
    sessionStorage.removeItem("cs.place");
  } catch { /* opened fresh */ }
  if (!place || prefs.tab !== "settings") return;
  window.scrollTo(0, place.y);
  if (place.focus) $(place.focus)?.focus({ preventScroll: true });
}

// --- speed against usual --------------------------------------------------------

// "all" has no days before it to compare with
function hasVs(v) { return v.period !== "all" && (v.speeds || []).length > 0; }

// renderTodayUsual is the overview's line: today's busiest model against
// its usual speed.
function renderTodayUsual(u) {
  const p = $("t-usual");
  p.hidden = !(u && u.base > 0 && u.p50 > 0);
  if (p.hidden) return;
  const v = versus(u.p50, u.base, false);
  p.textContent = t("vs.today", { m: u.model + (u.fast ? " · " + t("mode.fast") : ""), v: v.text, now: speed(u.p50, false), b: speed(u.base, false) });
}

// versus is how now compares with base, as the command line puts it:
// within 5 % is as usual; for a time, lower is better.
function versus(now, base, lowerBetter) {
  if (!(now > 0) || !(base > 0)) return null;
  const d = lowerBetter ? 1 - now / base : now / base - 1;
  if (Math.abs(d) < 0.05) return { cls: "flat", text: t("vs.flat") };
  const p = Math.round(Math.abs(d) * 100);
  return d > 0 ? { cls: "up", text: t("vs.faster", { p }) } : { cls: "down", text: t("vs.slower", { p }) };
}

function vsCell(r) {
  const b = r.base;
  if (!b || b.n < 30 || !b.p50) {
    const e = el("span", "vs-chip na", t("vs.none"));
    return { el: e, tip: [t("vs.tipNone", { n: (b && b.n) || 0 })] };
  }
  const v = versus(r.p50, b.p50, false) || { cls: "na", text: "—" };
  const tip = [t("vs.tip", { b: speed(b.p50), n: b.n.toLocaleString() })];
  const f = versus(r.first50, b.first50, true);
  if (f) tip.push(t("vs.tipFirst", { now: secs(r.first50), b: secs(b.first50), v: f.text }));
  return { el: el("span", "vs-chip " + v.cls, v.text), tip };
}

// --- mode dimension -----------------------------------------------------------

function modeRows(v) {
  return (v.byMode || []).map((r) => ({ ...r, label: `${label(r.source)} · ${t("mode." + r.name)}` }));
}

function renderModeNote(v) {
  const n = $("mode-note");
  n.hidden = !(prefs.dim === "mode" && v.modeSince);
  if (!n.hidden) n.textContent = t("mode.since", { d: dayLabel(v.modeSince, { year: "numeric", month: "short", day: "numeric" }) });
}

// --- what the cost was paid for ------------------------------------------------

// the four kinds of tokens a request is charged for, everywhere in these
// colours: how many of a row's are of the kind, and its part of the cost
const KINDS = [
  { label: "split.input", color: "#6366f1", tokens: (r) => Math.max(0, r.input - r.cachedInput - r.cacheWrite), cost: "inMicro" },
  { label: "mix.cacheRead", color: "#a5b4fc", tokens: (r) => r.cachedInput, cost: "readMicro" },
  { label: "mix.cacheWrite", color: "#f59e0b", tokens: (r) => r.cacheWrite, cost: "writeMicro" },
  { label: "mix.output", color: "#10b981", tokens: (r) => r.output, cost: "outMicro" },
];
const splitSum = (s) => KINDS.reduce((a, k) => a + (s[k.cost] || 0), 0);
// a rounding's worth of estimate isn't worth a sign
const estimated = (s) => (s.estMicro || 0) > splitSum(s) * 0.01;

// renderMix draws the period's tokens, or its cost, by kind.
function renderMix(v) {
  const byCost = prefs.mixBy === "cost" && !!v.split && !PRIVATE;
  $("mix-by").hidden = !v.split || PRIVATE;
  for (const b of $("mix-by").querySelectorAll("button")) b.setAttribute("aria-checked", String((b.dataset.v === "cost") === byCost));
  $("mix-title").textContent = t(byCost ? "split.title" : "stats.breakdown");
  $("s-cache").textContent = v.input > 0 ? `${t("cacheHit")} ${hitRate(v.cachedInput, v.input)}` : "";
  const parts = KINDS.map((k) => ({ k, n: byCost ? v.split[k.cost] || 0 : k.tokens(v) }));
  const all = parts.reduce((a, p) => a + p.n, 0) || 1;
  const show = (n) => (byCost ? (estimated(v.split) ? "≈" : "") + usd(n) : tokens(n));
  $("mix").replaceChildren(...parts.map(({ k, n }) => {
    const seg = el("i");
    seg.style.width = ((n / all) * 100).toFixed(2) + "%";
    seg.style.background = k.color;
    tipText(seg, `${t(k.label)} ${show(n)} (${((n / all) * 100).toFixed(1)}%)`);
    return seg;
  }));
  $("mix-legend").replaceChildren(...parts.map(({ k, n }) => {
    const item = el("span"), d = el("span", "dot");
    d.style.setProperty("--c", k.color);
    item.append(d, document.createTextNode(`${t(k.label)} ${show(n)} (${((n / all) * 100).toFixed(0)}%)`));
    return item;
  }));
}

// costBar is a row's share of the table's cost, in the kinds' colours when
// they are known.
function costBar(r, total) {
  const bar = el("span", "pct");
  const width = (n) => ((n / total) * 100).toFixed(2) + "%";
  if (!r.split || PRIVATE) {
    const fill = el("i");
    fill.style.width = width(r.costMicro);
    fill.style.setProperty("--c", color(r.source));
    bar.append(fill);
    return bar;
  }
  bar.classList.add("kinds");
  const scale = r.costMicro / (splitSum(r.split) || 1);
  for (const k of KINDS) {
    const fill = el("i");
    fill.style.width = width((r.split[k.cost] || 0) * scale);
    fill.style.setProperty("--c", k.color);
    bar.append(fill);
  }
  return bar;
}

const splitOpen = new Set();

// splitRow makes a row of the table open into its cost by kind; null for
// one without.
function splitRow(r, tr, name) {
  if (!r.split) return null;
  const key = [prefs.dim, r.source, r.name].join("|");
  const open = splitOpen.has(key);
  const toggle = () => {
    if (!splitOpen.delete(key)) splitOpen.add(key);
    hideTip();
    renderStats();
  };
  const button = el("button", "split-toggle");
  button.type = "button";
  button.dataset.split = key;
  button.setAttribute("aria-expanded", String(open));
  button.append(el("span", "arrow", open ? "▼" : "▶"), dot(r.source), document.createTextNode(r.label));
  name.append(button);
  tr.classList.add("opens");
  tr.addEventListener("click", (e) => {
    if (e.target.closest("input, .rename")) return;
    toggle();
  });
  if (!open) return { open };

  const s = r.split, sum = splitSum(s), about = estimated(s) ? "≈" : "";
  const table = el("table", "split");
  const head = el("tr");
  for (const h of ["", "split.tokens", "split.rate", "split.cost", "split.share"]) head.append(el("th", "", h ? t(h) : ""));
  table.append(head);
  for (const k of KINDS) {
    const n = k.tokens(r), cost = s[k.cost] || 0;
    if (!n) continue;
    const line = el("tr"), kind = el("td"), d = el("span", "dot");
    d.style.setProperty("--c", k.color);
    kind.append(d, document.createTextNode(t(k.label)));
    line.append(kind, el("td", "", tokens(n)), el("td", "muted", PRIVATE ? "—" : about + usdCents((cost / n) * 1e6)),
      el("td", "", about + usdCents(cost)), el("td", "muted", PRIVATE || !sum ? "—" : ((cost / sum) * 100).toFixed(0) + "%"));
    table.append(line);
  }
  const notes = [];
  if (!PRIVATE && s.fullMicro > sum) notes.push(t("split.saved", { full: usd(s.fullMicro), p: ((1 - sum / s.fullMicro) * 100).toFixed(0) }));
  if (about) notes.push(t("split.estimated"));
  if (!PRIVATE && sum < r.costMicro * 0.99) notes.push(t("split.rest", { c: usd(r.costMicro - sum) }));
  if (r.unpriced) notes.push(t("unpriced", { n: r.unpriced }));
  const row = el("tr", "split-row"), cell = el("td");
  cell.colSpan = 5;
  cell.append(table);
  if (notes.length) cell.append(el("p", "muted small", notes.join(" ")));
  row.append(cell);
  return { open, row };
}

// --- messages the user sent ----------------------------------------------------

// axisEnds writes the first, middle and last label under a bar chart.
function axisEnds(ax, labels) {
  ax.replaceChildren(...(labels.length ? [0, Math.floor(labels.length / 2), labels.length - 1] : []).map((i) => el("span", "", labels[i])));
}

function renderMessages(v) {
  const m = v.messages;
  $("msg-card").hidden = !m;
  if (!m) return;
  $("msg-count").textContent = m.count.toLocaleString();
  $("msg-perday").textContent = m.days ? Math.round(m.count / m.days).toLocaleString() : "—";
  $("msg-perday").parentElement.hidden = v.period === "day";
  $("msg-steps").textContent = m.count ? Math.round(m.requests / m.count).toLocaleString() : "—";

  const pts = v.series || [];
  const name = (p) => (v.period === "day" ? p.label + ":00" : pointLabel(p, v.period));
  const top = Math.max(1, ...m.series);
  $("msg-bars").replaceChildren(...m.series.map((n, i) => {
    const bar = el("i", "solid");
    bar.style.height = ((n / top) * 100).toFixed(1) + "%";
    tipText(bar, `${pointTitle(pts[i], v.period)} · ${t("msg.n", { n: n.toLocaleString() })}`);
    return bar;
  }));
  $("msg-bars").setAttribute("aria-label", `${t("msg.title")}: ${t("msg.n", { n: m.count.toLocaleString() })}`);
  axisEnds($("msg-axis"), pts.map(name));

  const byProject = prefs.msgBy === "project";
  const rows = (byProject ? m.byProject : m.bySource).slice(0, 5);
  $("msg-rows").replaceChildren(...rows.map((r) => {
    const row = el("div", "share-row");
    const title = el("div", "name");
    const text = byProject ? projName(r.name) : r.name;
    title.append(dot(r.source), el("span", "", text));
    row.append(title, el("span", "muted", t("msg.n", { n: r.count.toLocaleString() })));
    tipText(row, `${text}${byProject ? " · " + label(r.source) : ""}\n${t("msg.row", { n: r.count.toLocaleString(), r: r.requests.toLocaleString() })}`);
    const bar = el("div", "bar"), fill = el("i");
    fill.style.width = ((r.count / (m.count || 1)) * 100).toFixed(1) + "%";
    fill.style.setProperty("--c", color(r.source));
    bar.append(fill);
    row.append(bar);
    return row;
  }));

  const notes = [];
  if (m.missing) notes.push(t(m.counting ? "msg.counting" : "msg.missing", { n: m.missing }));
  if (m.uncounted) notes.push(t("msg.uncounted", { list: m.uncounted.map(label).join(LANG === "zh-CN" ? "、" : ", ") }));
  $("msg-note").textContent = notes.join(" ");
}

// --- concurrency --------------------------------------------------------------

let concSrc = load("concSrc") || "";
function hm(min) {
  const h = Math.floor(min / 60), m = min % 60;
  return `${h}:${String(m).padStart(2, "0")}`;
}

function renderConcurrency(v) {
  const card = $("conc-card");
  const all = v.concurrency || {};
  const by = v.concurrencyBy || {};
  card.hidden = !(all.busyMin > 0 || all.untimed > 0);
  if (card.hidden) return;
  const pick = $("conc-source");
  const srcs = byOrder(Object.keys(by).filter(shown), (s) => s);
  if (concSrc && !by[concSrc]) concSrc = "";
  const key = JSON.stringify([LANG, srcs]);
  if (pick.dataset.key !== key) {
    pick.dataset.key = key;
    pick.replaceChildren(new Option(t("conc.all"), ""), ...srcs.map((s) => new Option(label(s), s)));
  }
  pick.value = concSrc;
  const c = concSrc ? by[concSrc] : all;
  $("conc-busy").textContent = hm(c.busyMin || 0);
  $("conc-parallel").textContent = hm(c.parallelMin || 0);
  $("conc-max").textContent = String(c.max || 0);
  $("conc-avg").textContent = (c.avg || 0).toFixed(1);

  const day = v.period === "day";
  const pts = c.series || [];
  const top = Math.max(1, ...pts.map((p) => (day ? p.max : p.busyMin)));
  const bars = $("conc-bars");
  bars.replaceChildren();
  for (const p of pts) {
    const light = day ? p.max : p.busyMin, dark = day ? p.avg || 0 : p.parallelMin;
    const i = el("i");
    i.style.height = ((light / top) * 100).toFixed(1) + "%";
    const b = el("b");
    b.style.height = light ? ((dark / light) * 100).toFixed(1) + "%" : "0";
    i.append(b);
    tipText(i, day
      ? t("conc.dayTip", { h: p.label, m: p.max, a: (p.avg || 0).toFixed(1), b: p.busyMin })
      : t("conc.daysTip", { d: dayLabel(p.label, { month: "short", day: "numeric" }), b: hm(p.busyMin), p: hm(p.parallelMin) }));
    bars.append(i);
  }
  bars.setAttribute("aria-label", t("conc.title"));
  axisEnds($("conc-axis"), pts.map((p) => (day ? p.label + ":00" : dayLabel(p.label, { month: "numeric", day: "numeric" }))));
  const notes = [t(day ? "conc.dayNote" : "conc.daysNote")];
  if (c.untimed) notes.push(t("conc.untimed", { n: c.untimed.toLocaleString() }));
  $("conc-note").textContent = notes.join(" ");
}

// --- custom menu bar -------------------------------------------------------------

const MENU_KINDS = ["live", "cost", "tokens", "avg", "tightest", "cache", "usual"];
const MAX_MENU_ITEMS = 3;

function itemValue(it) { return it.kind === "quota" ? `quota:${it.source}:${it.window}` : it.kind; }
function itemOf(v) {
  if (!v.startsWith("quota:")) return { kind: v };
  const [, source, window] = v.split(":");
  return { kind: "quota", source, window };
}
function quotaChoices() {
  const out = [];
  for (const q of (snap && snap.quotas) || []) {
    for (const w of q.windows || []) {
      if (!w.kind) continue;
      out.push({ v: `quota:${q.source}:${w.kind}`, name: t("menubar.item.quota", { a: label(q.source), w: windowName(w) }) });
    }
  }
  return out;
}

function renderMenuBarCustom(mode) {
  const box = $("menubar-custom");
  box.hidden = mode !== "custom";
  if (box.hidden) return;
  const slots = $("menubar-slots");
  if (slots.contains(document.activeElement)) return; // a choice is being made
  const items = curSettings().menuItems || [];
  const choices = quotaChoices();
  const enabled = new Set(((settingsView && settingsView.sources) || []).filter((s) => s.enabled).map((s) => s.id));
  const key = JSON.stringify([LANG, items, choices.map((c) => c.v), [...enabled]]);
  if (slots.dataset.key === key) return;
  slots.dataset.key = key;
  slots.replaceChildren();
  items.forEach((it, idx) => {
    const row = el("div", "slot");
    row.draggable = true;
    row.dataset.i = idx;
    const sel = el("select");
    sel.setAttribute("aria-label", `${idx + 1}`);
    for (const k of MENU_KINDS) sel.append(new Option(t("menubar.item." + k), k));
    for (const c of choices) sel.append(new Option(c.name, c.v));
    const v = itemValue(it);
    if (![...sel.options].some((o) => o.value === v)) {
      const off = it.kind === "quota" && !enabled.has(it.source);
      sel.append(new Option(off ? t("menubar.item.off", { a: label(it.source) }) : t("menubar.item.quota", { a: label(it.source), w: it.window }), v));
      if (off) row.classList.add("off");
    }
    sel.value = v;
    sel.addEventListener("change", () => {
      const next = items.slice();
      next[idx] = itemOf(sel.value);
      changeSetting({ menuItems: next });
    });
    const x = el("button", "x", "×");
    x.type = "button";
    x.setAttribute("aria-label", t("menubar.remove"));
    x.disabled = items.length <= 1;
    x.addEventListener("click", () => changeSetting({ menuItems: items.filter((_, i) => i !== idx) }));
    row.append(el("span", "grip", "⋮⋮"), sel, x);
    row.addEventListener("dragstart", (e) => { row.classList.add("dragging"); e.dataTransfer.setData("text/plain", String(idx)); });
    row.addEventListener("dragend", () => row.classList.remove("dragging"));
    row.addEventListener("dragover", (e) => e.preventDefault());
    row.addEventListener("drop", (e) => {
      e.preventDefault();
      const from = Number(e.dataTransfer.getData("text/plain"));
      if (!(from >= 0) || from === idx) return;
      const next = items.slice();
      const [moved] = next.splice(from, 1);
      next.splice(idx, 0, moved);
      changeSetting({ menuItems: next });
    });
    slots.append(row);
  });
  $("menubar-add").hidden = items.length >= MAX_MENU_ITEMS;
}

// renderMenuBarRoom says when macOS has no room for the icon's text, or
// for the icon.
function renderMenuBarRoom(status) {
  const room = status?.room === "hidden" ? "hidden" : status?.moved ? "moved" : status?.room || "";
  const box = $("menubar-room");
  box.hidden = !room;
  if (!room) return;
  const text = t("menubar.room." + room);
  if (box.firstElementChild.textContent !== text) box.firstElementChild.textContent = text;
  $("menubar-move").hidden = room !== "hidden";
}

async function moveMenuBarIcon() {
  const b = $("menubar-move");
  b.disabled = true;
  try {
    const { shown } = await post("/api/tray/move");
    toast(t(shown ? "menubar.moved" : "menubar.notMoved"));
  } catch (e) {
    toast(String(e).replace(/^Error: /, ""));
  }
  b.disabled = false;
}

// openMenuBarLink answers the notification about the hidden icon.
function openMenuBarLink() {
  if (location.hash !== "#menu-bar") return;
  history.replaceState(null, "", location.pathname + location.search);
  showTab("settings");
  showSettingsSection("general");
  $("set-menubar").scrollIntoView({ block: "center" });
}

function customPreview(status) { return status?.labels?.custom ?? ""; }

// --- titles and privacy in settings --------------------------

function renderFeatureSettings(st) {
  $("set-privacy").checked = !!st.privacy;
  $("set-privacy-shortcut").value = st.privacyShortcut || "";
  $("set-speed-titles").checked = !!st.speedTitles;
  $("menubar-automove").hidden = !settingsView.menuBarMoves;
  $("set-menubar-move").checked = !!st.menuBarMove;
  renderCardSettings(st);
}

// --- saving pictures ----------------------------------------------------------------

let toastTimer;
function toast(text, reveal) {
  let box = $("toast");
  if (!box) {
    box = el("div", "toast");
    box.id = "toast";
    box.setAttribute("role", "status");
    document.body.append(box);
  }
  box.replaceChildren(el("span", "", text));
  if (reveal) {
    const b = el("button", "toast-link", t("share.show"));
    b.type = "button";
    b.addEventListener("click", () => post("/api/open", { target: "export" }).catch(() => {}));
    box.append(b);
  }
  box.hidden = false;
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => (box.hidden = true), 5000);
}

function panelTheme() {
  return document.documentElement.dataset.theme === "dark" ? "dark" : "light";
}

async function fetchSVG(url) {
  const r = await fetch(url, { cache: "no-store" });
  if (!r.ok) throw new Error(await r.text());
  return { text: await r.text(), res: r };
}

// pngOf draws an SVG at scale times its size.
function pngOf(svgText, scale) {
  return new Promise((resolve, reject) => {
    const url = URL.createObjectURL(new Blob([svgText], { type: "image/svg+xml" }));
    const img = new Image();
    img.onload = () => {
      const c = document.createElement("canvas");
      c.width = Math.round(img.naturalWidth * scale);
      c.height = Math.round(img.naturalHeight * scale);
      c.getContext("2d").drawImage(img, 0, 0, c.width, c.height);
      URL.revokeObjectURL(url);
      c.toBlob((b) => (b ? resolve(b) : reject(new Error("canvas"))), "image/png");
    };
    img.onerror = () => { URL.revokeObjectURL(url); reject(new Error("svg")); };
    img.src = url;
  });
}

function base64(blob) {
  return new Promise((resolve, reject) => {
    const r = new FileReader();
    r.onload = () => resolve(String(r.result).split(",")[1] || "");
    r.onerror = () => reject(r.error);
    r.readAsDataURL(blob);
  });
}

async function saveShare(name, kind, blob) {
  try {
    const res = await post("/api/share/save", { name, kind, data: await base64(blob) });
    toast(t("share.saved", { p: res.path }), true);
    return res.path;
  } catch (e) {
    toast(t("share.failed", { e: String(e).replace(/^Error: /, "") }));
    return "";
  }
}

// --- activity export ------------------------------------------------------------------

function activityMenu(open) {
  const m = $("activity-menu");
  m.hidden = !open;
  $("activity-export").setAttribute("aria-expanded", String(open));
  const metric = prefs.shareMetric || "tokens";
  for (const b of m.querySelectorAll("[data-metric]")) b.setAttribute("aria-checked", String(b.dataset.metric === metric));
  if (open) m.querySelector("button").focus();
}

async function exportActivity(kind) {
  const metric = prefs.shareMetric || "tokens";
  try {
    const { text } = await fetchSVG(`/api/share/activity?metric=${metric}&theme=${panelTheme()}`);
    const blob = kind === "png" ? await pngOf(text, 2) : new Blob([text], { type: "image/svg+xml" });
    await saveShare("code-speed-activity", kind, blob);
  } catch (e) {
    toast(t("share.failed", { e: String(e).replace(/^Error: /, "") }));
  }
}

// --- year in review ------------------------------------------------------------------------

const yearDialog = $("year-review");
let yearSVG = "";
let yearReq = 0;

async function openYear() {
  $("year-status").textContent = "";
  yearDialog.showModal();
  let years = [];
  try { years = await (await fetch("/api/share/years", { cache: "no-store" })).json(); } catch { /* this year only */ }
  const now = new Date().getFullYear();
  if (!years.length) years = [now];
  const pick = $("year-pick");
  const cur = Number(pick.value) || years[0];
  pick.replaceChildren(...years.map((y) => new Option(String(y), String(y))));
  pick.value = String(years.includes(cur) ? cur : years[0]);
  const cost = $("year-cost");
  cost.disabled = PRIVATE;
  if (PRIVATE) cost.checked = false;
  $("year-cost-label").title = PRIVATE ? t("year.costPrivate") : "";
  loadYear();
}

async function loadYear() {
  const n = ++yearReq;
  const year = $("year-pick").value;
  const cost = $("year-cost").checked && !PRIVATE ? "1" : "0";
  try {
    const { text, res } = await fetchSVG(`/api/share/year?year=${year}&cost=${cost}&theme=${panelTheme()}`);
    if (n !== yearReq) return;
    yearSVG = text;
    $("year-preview").src = URL.createObjectURL(new Blob([text], { type: "image/svg+xml" }));
    $("year-few").hidden = Number(res.headers.get("X-Active-Days") || 0) >= 7;
  } catch (e) {
    $("year-status").textContent = String(e).replace(/^Error: /, "");
  }
}

async function saveYear() {
  if (!yearSVG) return;
  try {
    await saveShare(`code-speed-${$("year-pick").value}`, "png", await pngOf(yearSVG, 1));
  } catch (e) {
    $("year-status").textContent = t("share.failed", { e: String(e) });
  }
}

async function copyYear() {
  if (!yearSVG) return;
  try {
    const png = pngOf(yearSVG, 1);
    await navigator.clipboard.write([new ClipboardItem({ "image/png": png })]);
    $("year-status").textContent = t("share.copied");
  } catch (e) {
    $("year-status").textContent = t("share.failed", { e: String(e).replace(/^\w*Error: /, "") });
  }
}

// --- GitHub card -----------------------------------------------------------------------------

const CARD_ITEMS = ["tokens30", "tokensAll", "streak", "top", "fastest", "heat30", "cost30"];
const CARD_DEFAULT = ["tokensAll", "streak", "fastest", "heat30"];
const MAX_CARD_ITEMS = 4;
let cardKey = "";

function cardOf(st) {
  const c = st.card || {};
  return { items: c.items && c.items.length ? c.items : CARD_DEFAULT, theme: c.theme || "light", cost: !!c.cost };
}
function cardURL(c) {
  const cost = c.items.includes("cost30") && !PRIVATE ? 1 : 0;
  return `/api/share/card?items=${c.items.join(",")}&theme=${c.theme}&cost=${cost}`;
}

function renderCardSettings(st) {
  const c = cardOf(st);
  const box = $("card-items");
  const key = JSON.stringify([LANG, c, PRIVATE]);
  if (key === cardKey) return;
  cardKey = key;
  box.replaceChildren();
  for (const k of CARD_ITEMS) {
    const lb = el("label");
    const cb = el("input");
    cb.type = "checkbox";
    cb.checked = c.items.includes(k);
    cb.disabled = (!cb.checked && c.items.length >= MAX_CARD_ITEMS) || (k === "cost30" && PRIVATE && !cb.checked);
    if (cb.disabled) lb.classList.add("off");
    cb.addEventListener("change", () => {
      const items = cb.checked ? [...c.items, k] : c.items.filter((x) => x !== k);
      if (!items.length) { cb.checked = true; return; }
      changeSetting({ card: { ...c, items: CARD_ITEMS.filter((x) => items.includes(x)), cost: items.includes("cost30") } });
    });
    lb.append(cb, document.createTextNode(t("card.item." + k)));
    box.append(lb);
  }
  for (const b of $("card-theme").querySelectorAll("button")) b.setAttribute("aria-checked", String(b.dataset.v === c.theme));
  $("card-preview").src = cardURL(c);
}

async function exportCard() {
  const c = cardOf(curSettings());
  try {
    const { text } = await fetchSVG(cardURL(c));
    const path = await saveShare("code-speed-card", "svg", new Blob([text], { type: "image/svg+xml" }));
    if (path) $("card-snippet").textContent = `![code-speed](./${path.split(/[\\/]/).pop()})`;
  } catch (e) {
    $("card-status").textContent = t("share.failed", { e: String(e).replace(/^Error: /, "") });
  }
}

// --- wiring ------------------------------------------------------------------------------------

function startFeatures() {
  $("privacy-off").addEventListener("click", () => changeSetting({ privacy: false }));
  $("set-privacy").addEventListener("change", (e) => changeSetting({ privacy: e.target.checked }));
  $("set-privacy-shortcut").addEventListener("change", (e) => changeSetting({ privacyShortcut: e.target.value }));
  $("set-menubar-move").addEventListener("change", (e) => changeSetting({ menuBarMove: e.target.checked }));
  $("set-speed-titles").addEventListener("change", (e) => changeSetting({ speedTitles: e.target.checked }));
  // a custom bar needs its readings before it is chosen: the app falls
  // back to the speed for one with none
  $("set-menubar").addEventListener("change", (e) => {
    if (e.target.value === "custom" && !(curSettings().menuItems || []).length) changeSetting({ menuItems: [{ kind: "live" }, { kind: "cost" }] });
  }, true);
  $("menubar-move").addEventListener("click", moveMenuBarIcon);
  window.addEventListener("hashchange", openMenuBarLink);
  $("menubar-add").addEventListener("click", () => {
    const items = curSettings().menuItems || [];
    if (items.length >= MAX_MENU_ITEMS) return;
    const next = MENU_KINDS.find((k) => !items.some((it) => it.kind === k)) || "cost";
    changeSetting({ menuItems: [...items, { kind: next }] });
  });
  seg("mix-by", prefs.mixBy || "tokens", (v) => { prefs.mixBy = v; save("prefs", prefs); if (periodView) renderMix(periodView); });
  seg("msg-by", prefs.msgBy || "source", (v) => { prefs.msgBy = v; save("prefs", prefs); if (periodView) renderMessages(periodView); });
  $("conc-source").addEventListener("change", (e) => {
    concSrc = e.target.value;
    save("concSrc", concSrc);
    if (periodView) renderConcurrency(periodView);
  });

  $("activity-export").addEventListener("click", (e) => { e.stopPropagation(); activityMenu($("activity-menu").hidden); });
  $("activity-menu").addEventListener("click", (e) => {
    e.stopPropagation();
    const b = e.target.closest("button");
    if (!b) return;
    if (b.dataset.metric) {
      prefs.shareMetric = b.dataset.metric;
      save("prefs", prefs);
      activityMenu(true);
      return;
    }
    activityMenu(false);
    exportActivity(b.dataset.kind);
  });
  $("activity-menu").addEventListener("keydown", (e) => {
    if (e.key === "Escape") { activityMenu(false); $("activity-export").focus(); }
  });
  document.addEventListener("click", () => { if (!$("activity-menu").hidden) activityMenu(false); });

  $("year-open").addEventListener("click", openYear);
  $("year-pick").addEventListener("change", loadYear);
  $("year-cost").addEventListener("change", loadYear);
  $("year-save").addEventListener("click", saveYear);
  $("year-copy").addEventListener("click", copyYear);

  $("card-theme").addEventListener("click", (e) => {
    const b = e.target.closest("button");
    if (b) changeSetting({ card: { ...cardOf(curSettings()), theme: b.dataset.v } });
  });
  $("card-export").addEventListener("click", exportCard);
  $("card-copy").addEventListener("click", async () => {
    try {
      await navigator.clipboard.writeText($("card-snippet").textContent);
      $("card-status").textContent = t("share.copied");
    } catch (e) {
      $("card-status").textContent = String(e);
    }
  });
}

start();

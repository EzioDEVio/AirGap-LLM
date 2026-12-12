"use strict";
// AirGap-LLM UI — vanilla JS, no external assets (works fully offline).

const TOKEN = document.querySelector('meta[name="airgap-token"]').content;
const $ = (s, r = document) => r.querySelector(s);
const $$ = (s, r = document) => [...r.querySelectorAll(s)];
const esc = (s) => String(s ?? "").replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c]));
const GiB = 1024 ** 3;
const fmtB = (b) => !b ? "–" : b >= GiB ? (b / GiB).toFixed(b >= 10 * GiB ? 0 : 1) + " GB" : (b / 1024 ** 2).toFixed(0) + " MB";
const fmtN = (n) => n >= 1e6 ? (n / 1e6).toFixed(1) + "M" : n >= 1e3 ? (n / 1e3).toFixed(1) + "k" : String(n ?? 0);
const fmtP = (b) => !b ? "" : b < 1 ? Math.round(b * 1000) + "M" : (Math.round(b * 10) / 10) + "B";

async function api(path, opts = {}) {
  const o = { ...opts, headers: { "X-AirGap-Token": TOKEN, ...(opts.headers || {}) } };
  if (o.body && typeof o.body !== "string") { o.body = JSON.stringify(o.body); o.headers["Content-Type"] = "application/json"; }
  const r = await fetch(path, o);
  if (!r.ok) {
    let msg = r.statusText;
    try { msg = (await r.json()).error || msg; } catch { try { msg = await r.text(); } catch {} }
    throw new Error(msg);
  }
  return r.headers.get("content-type")?.includes("json") ? r.json() : r.text();
}

let toastT;
function toast(msg, err = false) {
  const t = $("#toast");
  t.textContent = msg; t.className = "toast" + (err ? " err" : ""); t.hidden = false;
  clearTimeout(toastT); toastT = setTimeout(() => (t.hidden = true), err ? 7000 : 3500);
}

const S = { sys: null, cfg: null, online: null, models: [], instances: [], engines: null, jobs: [], results: [], limit: 40, filter: "all", detail: {}, tray: new Map() };

// ------------------------------------------------------------------ navigation
function show(view) {
  $$("#nav a").forEach((a) => a.classList.toggle("active", a.dataset.view === view));
  $$(".view").forEach((v) => v.classList.toggle("active", v.id === "view-" + view));
  hidePop(true);
  if (view === "discover" && !S.results.length) search();
  if (view === "library") refreshLibrary();
  if (view === "engines") refreshEngines();
  if (view === "chat") enterChat();
  if (view === "drive") renderDrive();
  if (view === "settings") renderSettings();
  if (view === "home") renderHome();
  location.hash = view;
}
$("#nav").addEventListener("click", (e) => { const a = e.target.closest("a[data-view]"); if (a) show(a.dataset.view); });

// ------------------------------------------------------------------ system status
async function refreshSystem() {
  try { S.sys = await api("/api/system"); } catch { return; }
  const s = S.sys;
  const used = s.ram_total ? 1 - s.ram_free / s.ram_total : 0;
  $("#ramBar").style.width = (used * 100).toFixed(0) + "%";
  $("#ramTxt").textContent = `${fmtB(s.ram_total - s.ram_free)} / ${fmtB(s.ram_total)}`;
  const dUsed = s.drive.total ? 1 - s.drive.free / s.drive.total : 0;
  $("#diskBar").style.width = (dUsed * 100).toFixed(0) + "%";
  $("#diskTxt").textContent = `${fmtB(s.drive.free)} free · ${s.drive.fs || "?"}`;
}
async function refreshOnline() {
  try { S.online = (await api("/api/online")).online; } catch { S.online = false; }
  const n = $("#netState");
  n.className = "net " + (S.online ? "on" : "off");
  n.textContent = S.online ? "Online — Discover available" : "Offline — local models only";
  $("#offlineNote").hidden = S.online !== false;
}

// ------------------------------------------------------------------ home
async function renderHome() {
  await Promise.all([refreshSystem(), loadEngines(), loadModels(), loadInstances()]);
  const s = S.sys;
  const fat = /fat32/i.test(s.drive.fs);
  const steps = [
    { t: "Check the drive", ok: !fat && s.drive.free > 6 * GiB, p: fat ? "Your stick is FAT32 — reformat as exFAT so large models fit." : `${s.drive.fs}, ${fmtB(s.drive.free)} free.`, b: ["Drive guide", "drive"] },
    { t: "Install an engine", ok: S.engines.installed.length > 0, p: S.engines.installed.length ? S.engines.installed.map((e) => e.kind).join(", ") + " ready." : "One click: llama.cpp runs the newest models.", b: ["Engines", "engines"] },
    { t: "Download a model", ok: S.models.length > 0, p: S.models.length ? `${S.models.length} model(s) on the drive.` : "Browse Hugging Face, hover for advice, pick one or several.", b: ["Discover", "discover"] },
    { t: "Run & chat", ok: S.instances.some((i) => i.status === "ready"), p: "Start a model from the Library and chat offline.", b: ["Library", "library"] },
  ];
  let cur = steps.findIndex((x) => !x.ok);
  $("#steps").innerHTML = steps.map((x, i) => `<div class="step ${x.ok ? "done" : i === cur ? "cur" : ""}"><div class="n">STEP ${i + 1}</div><b>${x.t}</b><p>${esc(x.p)}</p><button class="btn ${i === cur ? "primary" : "ghost"} sm" data-go="${x.b[1]}">${x.b[0]} →</button></div>`).join("");
  $("#homeSys").innerHTML = `
    <b>System</b><span>${esc(s.os)} / ${esc(s.arch)} · ${s.cpus} CPU threads</span>
    <b>Memory</b><span>${fmtB(s.ram_total)} total, ${fmtB(s.ram_free)} free</span>
    <b>Drive</b><span>${esc(s.drive.fs)} · ${fmtB(s.drive.total)} · ${fmtB(s.drive.free)} free ${s.drive.removable ? "(removable)" : ""}</span>
    <b>Suggested</b><span>${ramAdvice(s.ram_total)}</span>
    ${s.warnings.map((w) => `<b class="warn">Warning</b><span class="warn">${esc(w)}</span>`).join("")}`;
}
$("#steps").addEventListener("click", (e) => { const b = e.target.closest("[data-go]"); if (b) show(b.dataset.go); });

function ramAdvice(ram) {
  const g = ram / GiB;
  if (!g) return "unknown";
  if (g < 7) return "Models up to ~3–4B parameters (Q4).";
  if (g < 12) return "Up to ~8B dense at Q4 (e.g. 7–8B chat models).";
  if (g < 20) return "Up to ~14B dense at Q4.";
  if (g < 28) return "Up to ~24B dense, or a 30B-A3B MoE at Q4.";
  if (g < 48) return "Up to ~32B dense, or 30B-class MoE comfortably.";
  return "Large models: 70B at Q4, big MoE models.";
}

// ------------------------------------------------------------------ discover
async function search(more = false) {
  if (!more) S.limit = 40; else S.limit += 40;
  const q = $("#q").value, sort = $("#sort").value;
  $("#results").innerHTML = more ? $("#results").innerHTML : `<div class="empty">Searching Hugging Face…</div>`;
  try {
    S.results = await api(`/api/hf/search?q=${encodeURIComponent(q)}&sort=${sort}&limit=${S.limit}`);
    renderResults();
    $("#moreBtn").hidden = S.results.length < S.limit || S.limit >= 100;
  } catch (e) {
    $("#results").innerHTML = `<div class="notice bad">${esc(e.message)}</div>`;
    refreshOnline();
  }
}

function guessFit(m) {
  const ram = S.sys?.ram_total; if (!ram || !m.params_b_guess) return ["unk", "?"];
  const need = (m.params_b_guess * 0.6 + 1.2) * GiB;
  if (need <= ram * 0.7) return ["good", "● fits"];
  if (need <= ram * 0.92) return ["tight", "● tight"];
  return ["no", "● too big"];
}

function passFilter(m) {
  const p = m.params_b_guess || 0, f = S.filter;
  switch (f) {
    case "all": return true;
    case "fits": return guessFit(m)[0] === "good" || guessFit(m)[0] === "tight";
    case "small": return p > 0 && p <= 4.5;
    case "medium": return p > 4.5 && p <= 15.5;
    case "large": return p > 15.5;
    case "moe": return m.moe;
    default: return (m.uses || []).includes(f);
  }
}

function renderResults() {
  const list = S.results.filter(passFilter);
  if (!list.length) { $("#results").innerHTML = `<div class="empty">No models match. Try another search or filter.</div>`; return; }
  $("#results").innerHTML = list.map((m) => {
    const [owner, name] = m.id.split("/");
    const [fc, ft] = guessFit(m);
    const sel = [...S.tray.values()].some((t) => t.repo === m.id);
    const tags = [];
    if (m.params_b_guess) tags.push(`<span class="tag">${fmtP(m.params_b_guess)}</span>`);
    if (m.moe) tags.push(`<span class="tag info">MoE${m.active_b_guess ? " · " + fmtP(m.active_b_guess) + " active" : ""}</span>`);
    (m.uses || []).forEach((u) => tags.push(`<span class="tag ${["Embeddings", "Base model", "Speech"].includes(u) ? "warn" : "acc"}">${esc(u)}</span>`));
    return `<div class="card ${sel ? "sel" : ""}" data-id="${esc(m.id)}">
      <span class="fitdot fit-${fc}" title="Quick estimate from the name — hover for exact numbers">${ft}</span>
      <div class="own">${esc(owner)}</div><div class="nm">${esc(name)}</div>
      <div class="tags">${tags.join("")}</div>
      <div class="meta"><span>↓ ${fmtN(m.downloads)}</span><span>♥ ${fmtN(m.likes)}</span><span>${esc((m.lastModified || "").slice(0, 10))}</span></div>
    </div>`;
  }).join("");
}

$("#searchBtn").onclick = () => search();
$("#q").addEventListener("keydown", (e) => { if (e.key === "Enter") search(); });
$("#sort").onchange = () => search();
$("#moreBtn").onclick = () => search(true);
$("#chips").addEventListener("click", (e) => {
  const b = e.target.closest("button"); if (!b) return;
  $$("#chips button").forEach((x) => x.classList.toggle("on", x === b));
  S.filter = b.dataset.f; renderResults();
});

async function getDetail(id) {
  if (!S.detail[id]) S.detail[id] = api(`/api/hf/model?id=${encodeURIComponent(id)}`).catch((e) => { delete S.detail[id]; throw e; });
  return S.detail[id];
}

// --- hover advice popover
let popTimer, popHideTimer, popFor = null;
const pop = $("#pop");
function hidePop(now = false) {
  clearTimeout(popTimer);
  clearTimeout(popHideTimer);
  const go = () => { pop.hidden = true; popFor = null; };
  now ? go() : (popHideTimer = setTimeout(go, 220));
}
function placePop(card) {
  const r = card.getBoundingClientRect(), w = 430;
  let x = r.right + 10;
  if (x + w > innerWidth - 10) x = Math.max(10, r.left - w - 10);
  let y = Math.min(r.top, innerHeight - Math.min(pop.offsetHeight || 420, innerHeight * 0.72) - 12);
  pop.style.left = x + "px"; pop.style.top = Math.max(10, y) + "px";
}
$("#results").addEventListener("mouseover", (e) => {
  const card = e.target.closest(".card"); if (!card) return;
  clearTimeout(popHideTimer);
  if (popFor === card.dataset.id && !pop.hidden) return;
  clearTimeout(popTimer);
  popTimer = setTimeout(() => showPop(card), 280);
});
$("#results").addEventListener("mouseout", (e) => {
  const card = e.target.closest(".card");
  if (card && !card.contains(e.relatedTarget) && !pop.contains(e.relatedTarget)) { clearTimeout(popTimer); hidePop(); }
});
pop.addEventListener("mouseenter", () => clearTimeout(popHideTimer));
pop.addEventListener("mouseleave", () => hidePop());

async function showPop(card) {
  const id = card.dataset.id; popFor = id;
  pop.innerHTML = `<h4>${esc(id)}</h4><div class="loading">Reading model files and checking this PC…</div>`;
  pop.hidden = false; placePop(card);
  try {
    const d = await getDetail(id);
    if (popFor !== id) return;
    pop.innerHTML = adviceHTML(d, true);
    placePop(card);
  } catch (e) { if (popFor === id) pop.innerHTML = `<h4>${esc(id)}</h4><div class="notice bad">${esc(e.message)}</div>`; }
}

function fitLabel(f) { return { good: "✔ fits", tight: "▲ tight", no: "✘ too big" }[f] || f; }

function adviceHTML(d, compact) {
  const ctx = d.context ? (d.context >= 1024 ? Math.round(d.context / 1024) + "k" : d.context) : "?";
  let rows = d.variants;
  if (compact && rows.length > 9) {
    const rec = rows.findIndex((v) => v.name === d.recommended);
    const lo = Math.max(0, Math.min(rec < 0 ? 0 : rec - 4, rows.length - 9));
    rows = rows.slice(lo, lo + 9);
  }
  return `${compact ? `<h4>${esc(d.id)}</h4>` : ""}
    <div class="sum ${d.recommended ? "" : "no"}">${esc(d.summary)}</div>
    <div class="kvs">
      <b>Parameters</b><span>${fmtP(d.params_b) || "?"}${d.moe ? ` (MoE${d.active_b ? ", " + fmtP(d.active_b) + " active" : ""})` : ""}</span>
      <b>Good for</b><span>${esc((d.uses || []).join(", "))}</span>
      <b>Architecture</b><span>${esc(d.arch || "?")} · context ${ctx}</span>
      <b>License</b><span>${esc(d.license || "see model page")}${d.gated ? " · gated" : ""}</span>
    </div>
    ${d.variants.length ? `<table class="vt"><tr><th>Quant</th><th>File</th><th>RAM</th><th>Fit</th><th>~tok/s</th></tr>
      ${rows.map((v) => `<tr class="${v.name === d.recommended ? "rec" : ""}"><td>${esc(v.quant || v.name)}${v.installed ? " ✓" : ""}</td><td>${fmtB(v.size)}</td><td>${fmtB(v.ram_needed)}</td><td class="fit-${v.fit}">${fitLabel(v.fit)}${v.fat_block ? " (FAT32!)" : !v.disk_ok ? " (no space)" : ""}</td><td>${v.tok_s ? v.tok_s.toFixed(0) : "–"}</td></tr>`).join("")}
    </table>` : ""}
    ${d.notes.length ? `<ul>${d.notes.map((n) => `<li>${esc(n)}</li>`).join("")}</ul>` : ""}
    ${compact ? `<p class="hint" style="margin:10px 0 0">★ recommended for this PC · speeds are rough CPU estimates · click the card to choose files</p>` : ""}`;
}

// --- click: variant picker
$("#results").addEventListener("click", (e) => { const c = e.target.closest(".card"); if (c) openPicker(c.dataset.id); });

async function openPicker(id) {
  hidePop(true);
  $("#mTitle").textContent = id;
  $("#mBody").innerHTML = `<div class="loading">Loading files…</div>`;
  $("#modal").hidden = false;
  try {
    const d = await getDetail(id);
    if (!d.variants.length) { $("#mBody").innerHTML = `<div class="notice bad">No GGUF files in this repository.</div>`; return; }
    const inTray = (v) => S.tray.has(id + "::" + v);
    const preselect = ![...S.tray.values()].some((t) => t.repo === id);
    $("#mBody").innerHTML = `${adviceHTML(d, false).replace(/<table class="vt">[\s\S]*?<\/table>/, "")}
      <table class="vpick"><tr><th></th><th>File / quant</th><th>Size</th><th>RAM needed</th><th>Fit here</th><th>~tok/s</th></tr>
      ${d.variants.map((v) => {
        const blocked = v.fat_block || !v.disk_ok || v.installed;
        const checked = inTray(v.name) || (preselect && v.name === d.recommended && !blocked);
        return `<tr class="${v.name === d.recommended ? "rec" : ""} ${blocked ? "dis" : ""}">
          <td><input type="checkbox" data-v="${esc(v.name)}" data-size="${v.size}" ${checked ? "checked" : ""} ${blocked ? "disabled" : ""}></td>
          <td><b>${esc(v.quant || v.name)}</b>${v.name === d.recommended ? ' <span class="tag acc">recommended</span>' : ""}${v.installed ? ' <span class="tag info">on drive</span>' : ""}${v.files.length > 1 ? ` <span class="tag">${v.files.length} parts</span>` : ""}
            <div class="qn">${esc(v.quant_note || v.name)}</div></td>
          <td>${fmtB(v.size)}</td><td>${fmtB(v.ram_needed)}</td>
          <td class="fit-${v.fit}">${fitLabel(v.fit)}<div class="qn">${esc(v.fat_block ? "File > 4 GB: FAT32 can't store it" : !v.disk_ok ? "Not enough space on the drive" : v.fit_why)}</div></td>
          <td>${v.tok_s ? v.tok_s.toFixed(0) : "–"}</td></tr>`;
      }).join("")}</table>
      <div class="row" style="margin-top:16px"><span class="hint">Tick several to compare quants. Selections from different models collect in the tray below, then download together.</span>
        <button class="btn primary" id="addSel">Add to selection</button></div>`;
    $("#addSel").onclick = () => {
      $$("#mBody input[data-v]").forEach((cb) => {
        const key = id + "::" + cb.dataset.v;
        if (cb.checked) S.tray.set(key, { repo: id, variant: cb.dataset.v, size: +cb.dataset.size });
        else S.tray.delete(key);
      });
      $("#modal").hidden = true; renderTray(); renderResults();
    };
  } catch (e) { $("#mBody").innerHTML = `<div class="notice bad">${esc(e.message)}</div>`; }
}
$("#mClose").onclick = () => ($("#modal").hidden = true);
$("#modal").addEventListener("click", (e) => { if (e.target.id === "modal") $("#modal").hidden = true; });
document.addEventListener("keydown", (e) => { if (e.key === "Escape") { $("#modal").hidden = true; hidePop(true); } });

function renderTray() {
  const items = [...S.tray.entries()];
  $("#tray").hidden = !items.length;
  const total = items.reduce((a, [, t]) => a + t.size, 0);
  const free = S.sys?.drive.free || 0;
  $("#trayItems").innerHTML = items.map(([k, t]) => `<span class="tag acc" data-k="${esc(k)}" title="Click to remove">${esc(t.variant)} · ${fmtB(t.size)} ✕</span>`).join("");
  $("#trayTotal").innerHTML = `${items.length} file set(s) · ${fmtB(total)}${free ? ` of ${fmtB(free)} free` : ""}${free && total > free ? ' <span class="fit-no">— not enough space</span>' : ""}`;
  $("#trayGo").disabled = free && total > free;
}
$("#trayItems").addEventListener("click", (e) => { const t = e.target.closest("[data-k]"); if (t) { S.tray.delete(t.dataset.k); renderTray(); renderResults(); } });
$("#trayClear").onclick = () => { S.tray.clear(); renderTray(); renderResults(); };
$("#trayGo").onclick = async () => {
  const items = [...S.tray.values()].map(({ repo, variant }) => ({ repo, variant }));
  try {
    const r = await api("/api/downloads", { method: "POST", body: { items } });
    if (r.problems?.length) toast(r.problems.join(" · "), true);
    if (r.started?.length) { toast(`Downloading ${r.started.length} model file set(s)`); S.tray.clear(); renderTray(); renderResults(); show("downloads"); }
    const eng = await loadEngines();
    if (!eng.installed.length) setTimeout(() => toast("Tip: you also need an engine to run models — see the Engines tab."), 3800);
  } catch (e) { toast(e.message, true); }
};

// ------------------------------------------------------------------ downloads
async function refreshDownloads() {
  try { S.jobs = await api("/api/downloads"); } catch { return; }
  const active = S.jobs.filter((j) => ["queued", "downloading", "verifying", "installing"].includes(j.status));
  $("#dlBadge").hidden = !active.length; $("#dlBadge").textContent = active.length;
  if (!$("#view-downloads").classList.contains("active")) return;
  if (!S.jobs.length) { $("#dlList").innerHTML = `<div class="empty">No downloads yet. Pick models in Discover.</div>`; return; }
  $("#dlList").innerHTML = S.jobs.map((j) => {
    const pct = j.total ? (j.done / j.total) * 100 : 0;
    const eta = j.speed > 0 && j.total ? Math.round((j.total - j.done) / j.speed) : 0;
    const st = { queued: "Queued", downloading: `${fmtB(j.done)} / ${fmtB(j.total)} · ${fmtB(j.speed)}/s${eta ? " · " + fmtEta(eta) + " left" : ""}`, installing: "Installing…", done: "Done" + (j.verified ? " · SHA-256 verified ✔" : ""), error: "Failed: " + j.error, canceled: "Canceled" }[j.status] || j.status;
    const ind = !j.total && j.status === "downloading";
    return `<div class="item"><div class="grow"><div class="t">${esc(j.title)} <span class="tag">${j.kind}</span></div>
      <div class="s ${j.status === "error" ? "fit-no" : j.status === "done" ? "fit-good" : ""}">${esc(st)}</div>
      <div class="prog ${j.status === "error" ? "err" : ""} ${ind ? "ind" : ""}"><i style="width:${j.status === "done" ? 100 : pct}%"></i></div></div>
      ${["queued", "downloading"].includes(j.status) ? `<button class="btn danger sm" data-cancel="${j.id}">Cancel</button>` : ""}
      ${j.status === "done" && j.kind === "model" ? `<button class="btn sm" data-go="library">Library →</button>` : ""}</div>`;
  }).join("");
}
function fmtEta(s) { return s > 3600 ? Math.floor(s / 3600) + "h " + Math.round((s % 3600) / 60) + "m" : s > 60 ? Math.round(s / 60) + " min" : s + " s"; }
$("#dlList").addEventListener("click", async (e) => {
  const c = e.target.closest("[data-cancel]"); if (c) { await api("/api/downloads/" + c.dataset.cancel, { method: "DELETE" }).catch((x) => toast(x.message, true)); refreshDownloads(); }
  const g = e.target.closest("[data-go]"); if (g) show(g.dataset.go);
});
$("#clearDl").onclick = async () => { await api("/api/downloads/clear", { method: "POST" }); refreshDownloads(); };

// ------------------------------------------------------------------ library & running
async function loadModels() { try { S.models = await api("/api/models"); } catch { S.models = []; } return S.models; }
async function loadInstances() {
  try { S.instances = await api("/api/instances"); } catch { S.instances = []; }
  const ready = S.instances.filter((i) => i.status === "ready").length;
  $("#runBadge").hidden = !S.instances.length; $("#runBadge").textContent = ready + (S.instances.length > ready ? "…" : "");
  return S.instances;
}

async function refreshLibrary() {
  await Promise.all([loadModels(), loadInstances(), loadEngines()]);
  renderRunning();
  if (!S.models.length) { $("#libList").innerHTML = `<div class="empty">No models on the drive yet. <a href="#" data-go="discover">Discover models →</a></div>`; return; }
  const running = new Map(S.instances.filter((i) => ["loading", "ready"].includes(i.status)).map((i) => [i.model_id, i]));
  $("#libList").innerHTML = S.models.map((m) => {
    const r = running.get(m.id);
    return `<div class="card" data-mid="${esc(m.id)}">
      <span class="fitdot fit-${m.fit}">${fitLabel(m.fit)}</span>
      <div class="own">${esc(m.repo || "imported file")}</div><div class="nm">${esc(m.name)}</div>
      <div class="tags">${m.quant ? `<span class="tag">${esc(m.quant)}</span>` : ""}${m.params_b ? `<span class="tag">${fmtP(m.params_b)}</span>` : ""}${m.moe ? '<span class="tag info">MoE</span>' : ""}
        ${m.verified ? '<span class="tag acc">SHA-256 ✔</span>' : '<span class="tag">unverified</span>'}${m.parts > 1 ? `<span class="tag">${m.parts} parts</span>` : ""}</div>
      <div class="meta"><span>${fmtB(m.size)}</span><span>RAM ~${fmtB(m.ram_needed)}</span><span>~${m.tok_s ? m.tok_s.toFixed(0) : "?"} tok/s</span></div>
      <div class="act">${r ? `<button class="btn primary sm" data-chat="${r.id}">${r.status === "ready" ? "Chat" : "Loading…"}</button><button class="btn danger sm" data-stop="${r.id}">Stop</button>`
        : `<button class="btn primary sm" data-run="${esc(m.id)}" ${S.engines?.installed.length ? "" : "disabled title='Install an engine first'"}>▶ Run</button>`}
        <button class="btn ghost sm" data-launcher="${esc(m.id)}" title="Create a double-click launcher on the stick">Launcher</button>
        <button class="btn ghost sm" data-del="${esc(m.id)}" ${r ? "disabled" : ""}>Delete</button></div></div>`;
  }).join("");
  if (!S.engines?.installed.length) $("#libList").insertAdjacentHTML("afterbegin", `<div class="notice" style="grid-column:1/-1">No engine installed for this computer yet. <a href="#" data-go="engines">Install one in Engines →</a></div>`);
}

function renderRunning() {
  if (!S.instances.length) { $("#runList").innerHTML = `<div class="empty">Nothing running. Press ▶ Run on a model below.</div>`; return; }
  $("#runList").innerHTML = S.instances.map((i) => `<div class="item" style="flex-wrap:wrap"><div class="grow"><div class="t">${esc(i.model_name)}</div>
    <div class="s">${esc(i.engine)} · port ${i.port} · ctx ${i.ctx} · <span class="${i.status === "ready" ? "fit-good" : i.status === "error" ? "fit-no" : "fit-tight"}">${i.status === "loading" ? "loading into RAM… " + Math.round((Date.now() - new Date(i.started)) / 1000) + " s" : i.status === "ready" ? `ready (loaded in ${i.load_secs.toFixed(0)} s)` : esc(i.status)}</span></div>
    ${i.warning ? `<div class="s fit-tight">${esc(i.warning)}</div>` : ""}${i.error ? `<div class="s fit-no">${esc(i.error)}</div>` : ""}
    <div class="prog ${i.status === "loading" ? "ind" : ""}" ${i.status === "loading" ? "" : "hidden"}><i></i></div></div>
    ${i.status === "ready" ? `<button class="btn primary sm" data-chat="${i.id}">Chat</button>` : ""}
    <button class="btn ghost sm" data-log="${i.id}">Log</button>
    <button class="btn danger sm" data-stop="${i.id}">${i.status === "error" ? "Remove" : "Stop"}</button>
    <div class="logbox" id="log-${i.id}" hidden style="flex-basis:100%"></div></div>`).join("");
}

document.addEventListener("click", async (e) => {
  const t = e.target.closest("[data-run],[data-stop],[data-chat],[data-del],[data-launcher],[data-log],a[data-go]");
  if (!t || t.closest("#steps") || t.closest("#dlList")) return;
  e.preventDefault();
  try {
    if (t.dataset.go) return show(t.dataset.go);
    if (t.dataset.run) {
      t.disabled = true;
      const r = await api("/api/instances", { method: "POST", body: { model_id: t.dataset.run } });
      if (r.warning) toast(r.warning, true); else toast("Loading model into RAM…");
      S.pendingChat = r.id; refreshLibrary();
    }
    if (t.dataset.stop) { await api("/api/instances/" + t.dataset.stop, { method: "DELETE" }); toast("Model stopped"); refreshLibrary(); refreshChatModels(); }
    if (t.dataset.chat) { S.chatInstance = t.dataset.chat; show("chat"); }
    if (t.dataset.del) {
      const m = S.models.find((x) => x.id === t.dataset.del);
      if (!confirm(`Delete ${m?.name} (${fmtB(m?.size)}) from the drive? This cannot be undone.`)) return;
      await api("/api/models?id=" + encodeURIComponent(t.dataset.del), { method: "DELETE" }); toast("Deleted"); refreshLibrary(); refreshSystem();
    }
    if (t.dataset.launcher) { const r = await api("/api/models/launcher", { method: "POST", body: { id: t.dataset.launcher } }); toast(`Created ${r.file} on the stick — double-click it to run this model without the UI.`); }
    if (t.dataset.log) {
      const box = $("#log-" + t.dataset.log); box.hidden = !box.hidden;
      if (!box.hidden) { box.textContent = (await api(`/api/instances/${t.dataset.log}/log`)).join("\n"); box.scrollTop = 1e9; }
    }
  } catch (x) { toast(x.message, true); t.disabled = false; }
});
$("#refreshLib").onclick = refreshLibrary;

// ------------------------------------------------------------------ engines
async function loadEngines() { try { S.engines = await api("/api/engines"); } catch { S.engines = { installed: [], platform: "?" }; } return S.engines; }
async function refreshEngines() {
  await Promise.all([loadEngines(), loadCfg()]);
  const e = S.engines, has = (k, v) => e.installed.some((x) => x.kind === k && (!v || x.variant === v));
  const mac = e.os === "darwin";
  const card = (title, kind, variant, desc, rec) => `<div class="card"><div class="nm">${title} ${rec ? '<span class="tag acc">recommended</span>' : ""}</div>
    <p>${desc}</p><div class="row">${has(kind, variant) ? '<span class="tag acc">✔ installed</span>' : "<span></span>"}
    <button class="btn ${has(kind, variant) ? "ghost" : "primary"} sm" data-install="${kind}" data-variant="${variant}">${has(kind, variant) ? "Update" : "Install"}</button></div></div>`;
  $("#engineCards").innerHTML =
    card(`llama.cpp · ${mac ? "Metal (Apple GPU)" : "CPU"}`, "llamacpp", mac ? "metal" : "cpu", `Official llama.cpp server for <b>${esc(e.platform)}</b>. Supports the newest model architectures. About 10–40 MB. Install once per OS you use.`, true) +
    (mac ? "" : card("llama.cpp · Vulkan GPU", "llamacpp", "vulkan", "Uses your graphics card (NVIDIA, AMD or Intel) through Vulkan. Faster if you have a GPU; set GPU layers to 999 in Settings.", false)) +
    card("llamafile · portable", "llamafile", "portable", "Mozilla's single file that runs on Windows, macOS and Linux (the method from the original video). About 300 MB. Older llama.cpp: some new models won't load.", false);
  $("#engineList").innerHTML = e.installed.length ? e.installed.map((x) => `<div class="item"><div class="grow"><div class="t">${esc(x.kind)} · ${esc(x.variant)}</div><div class="s">${esc(x.version)} · ${esc(x.platform)} · data/${esc(x.rel)}</div></div>
      ${S.cfg.engine === x.kind && (x.kind !== "llamacpp" || S.cfg.engine_variant === x.variant || x.variant === "metal") ? '<span class="tag acc">in use</span>' : `<button class="btn ghost sm" data-use="${x.kind}" data-variant="${x.variant}">Use this</button>`}</div>`).join("")
    : `<div class="empty">No engine for ${esc(e.platform)} yet.</div>`;
}
$("#view-engines").addEventListener("click", async (e) => {
  const b = e.target.closest("[data-install]");
  if (b) {
    b.disabled = true;
    try { await api("/api/engines/install", { method: "POST", body: { kind: b.dataset.install, variant: b.dataset.variant } }); toast("Engine download started"); show("downloads"); }
    catch (x) { toast(x.message, true); b.disabled = false; }
  }
  const u = e.target.closest("[data-use]");
  if (u) {
    const c = { ...S.cfg, engine: u.dataset.use };
    if (u.dataset.use === "llamacpp" && u.dataset.variant !== "metal") c.engine_variant = u.dataset.variant;
    try { S.cfg = await api("/api/config", { method: "PUT", body: c }); toast("Engine selected for new model runs"); refreshEngines(); } catch (x) { toast(x.message, true); }
  }
});

// ------------------------------------------------------------------ drive guide
async function renderDrive() {
  await refreshSystem();
  const s = S.sys, d = s.drive;
  const pct = d.total ? Math.round((1 - d.free / d.total) * 100) : 0;
  $("#driveNow").innerHTML = `<div class="kv"><b>Location</b><span><code>${esc(d.path)}</code></span>
    <b>Format</b><span>${esc(d.fs || "unknown")} ${/exfat/i.test(d.fs) ? '<span class="tag acc">recommended</span>' : /fat32/i.test(d.fs) ? '<span class="tag bad">4 GB file limit</span>' : ""}</span>
    <b>Size</b><span>${fmtB(d.total)} total · ${fmtB(d.free)} free (${pct}% used)</span>
    <b>Type</b><span>${d.removable ? "Removable drive" : "Fixed drive / SSD"}${d.label ? " · label " + esc(d.label) : ""}</span></div>
    ${s.warnings.map((w) => `<div class="notice" style="margin-top:10px">${esc(w)}</div>`).join("")}
    <ul class="tips">${s.tips.map((t) => `<li>${esc(t)}</li>`).join("")}</ul>`;
  const g = s.ram_total / GiB;
  const rows = [[8, "≤ 4B dense (Q4)", "Qwen 4B, Phi mini, Gemma 4B, Llama 3B"], [16, "7–8B dense, or small MoE", "8B chat/coder models"], [32, "14B dense, or 30B-A3B MoE", "the fast 30B MoE from the video"], [64, "32B dense, larger MoE", "32B reasoning models"], [128, "70B dense (Q4), big MoE", "frontier-size open models"]];
  $("#ramGuide").innerHTML = `<table class="tbl"><tr><th>RAM</th><th>Comfortable model size</th><th>Example</th></tr>${rows.map(([r, a, b], i) => `<tr class="${g >= (rows[i - 1]?.[0] ?? 0) * 0.9 && g < r * 0.95 ? "you" : ""}"><td>${r} GB${g >= (rows[i - 1]?.[0] ?? 0) * 0.9 && g < r * 0.95 ? " ← this PC" : ""}</td><td>${a}</td><td>${b}</td></tr>`).join("")}</table>`;
}

// ------------------------------------------------------------------ settings
async function loadCfg() { S.cfg = await api("/api/config"); return S.cfg; }
async function renderSettings() {
  await loadCfg();
  const f = $("#cfgForm");
  for (const [k, v] of Object.entries(S.cfg)) if (f.elements[k]) f.elements[k].value = v;
}
$("#cfgForm").addEventListener("submit", async (e) => {
  e.preventDefault();
  const f = e.target, c = {};
  for (const k of Object.keys(S.cfg)) if (f.elements[k]) c[k] = f.elements[k].type === "number" ? +f.elements[k].value : f.elements[k].value;
  try { S.cfg = await api("/api/config", { method: "PUT", body: c }); $("#cfgMsg").textContent = "Saved ✔ (applies to models started from now on)"; } catch (x) { $("#cfgMsg").textContent = x.message; }
});
$("#quitBtn").onclick = async () => {
  if (!confirm("Stop all models and downloads and quit AirGap-LLM?")) return;
  await api("/api/quit", { method: "POST" }).catch(() => {});
  document.body.innerHTML = `<div style="margin:auto;text-align:center;color:#8fa39d"><h1 style="color:#e6efec">AirGap-LLM stopped</h1><p>All models were unloaded. You can close this tab and safely eject the drive.</p></div>`;
};

// ------------------------------------------------------------------ chat
const C = { chat: null, abort: null, chats: [] };
const newId = () => Array.from(crypto.getRandomValues(new Uint8Array(9)), (b) => (b % 36).toString(36)).join("");

async function enterChat() {
  await refreshChatModels();
  await loadChatList();
  if (!C.chat) newChat();
  renderMsgs();
  $("#input").focus();
}

async function refreshChatModels() {
  await loadInstances();
  const sel = $("#chatModel"), cur = S.chatInstance || sel.value;
  const ready = S.instances.filter((i) => i.status === "ready" || i.status === "loading");
  sel.innerHTML = ready.length ? ready.map((i) => `<option value="${i.id}" ${i.id === cur ? "selected" : ""} ${i.status !== "ready" ? "disabled" : ""}>${esc(i.model_name)}${i.status !== "ready" ? " (loading…)" : ""}</option>`).join("")
    : `<option value="">No model running — start one in the Library</option>`;
  if (S.chatInstance && ready.some((i) => i.id === S.chatInstance && i.status === "ready")) sel.value = S.chatInstance;
  const none = !S.instances.some((i) => i.status === "ready");
  $("#sendBtn").disabled = none;
  $("#chatEmpty") && ($("#chatEmpty").innerHTML = none
    ? `No model is running. <a href="#" data-go="library">Open the Library</a> and press ▶ Run, then come back.`
    : `Ready. Everything stays on this computer. Ask anything.`);
}
$("#chatModel").onchange = () => (S.chatInstance = $("#chatModel").value);

async function loadChatList() {
  try { C.chats = await api("/api/chats"); } catch { C.chats = []; }
  $("#chatList").innerHTML = C.chats.map((c) => `<a data-cid="${c.id}" class="${C.chat?.id === c.id ? "on" : ""}"><span>${esc(c.title)}</span><i data-cdel="${c.id}" title="Delete">✕</i></a>`).join("") || `<p class="hint">No saved chats yet.</p>`;
}
$("#chatList").addEventListener("click", async (e) => {
  const d = e.target.closest("[data-cdel]");
  if (d) { e.stopPropagation(); if (!confirm("Delete this chat?")) return; await api("/api/chats/" + d.dataset.cdel, { method: "DELETE" }); if (C.chat?.id === d.dataset.cdel) newChat(); loadChatList(); return; }
  const a = e.target.closest("[data-cid]");
  if (a) { C.chat = await api("/api/chats/" + a.dataset.cid); $("#sysPrompt").value = C.chat.system || ""; renderMsgs(); loadChatList(); }
});
function newChat() { C.chat = { id: newId(), title: "New chat", model: "", system: $("#sysPrompt").value, messages: [] }; renderMsgs(); loadChatList(); }
$("#newChat").onclick = () => { if (C.abort) return; newChat(); $("#input").focus(); };
$("#sysToggle").onclick = () => ($("#sysPrompt").hidden = !$("#sysPrompt").hidden);

function md(src) {
  // minimal, safe markdown: everything is escaped first
  const blocks = [];
  let s = esc(src).replace(/```([\w+-]*)\n?([\s\S]*?)(```|$)/g, (_, lang, code) => { blocks.push(`<pre><code>${code.replace(/\n$/, "")}</code></pre>`); return `\u0000${blocks.length - 1}\u0000`; });
  s = s.replace(/`([^`\n]+)`/g, "<code>$1</code>").replace(/\*\*([^*\n]+)\*\*/g, "<b>$1</b>").replace(/(^|[\s(])\*([^*\n]+)\*/g, "$1<i>$2</i>");
  const out = [];
  for (const para of s.split(/\n{2,}/)) {
    const lines = para.split("\n");
    if (lines.every((l) => /^\s*([-*•]|\d+[.)])\s+/.test(l) || !l.trim())) {
      const ordered = /^\s*\d/.test(lines[0]);
      out.push(`<${ordered ? "ol" : "ul"}>${lines.filter((l) => l.trim()).map((l) => `<li>${l.replace(/^\s*([-*•]|\d+[.)])\s+/, "")}</li>`).join("")}</${ordered ? "ol" : "ul"}>`);
    } else if (/^#{1,4}\s/.test(para)) out.push(`<p><b>${para.replace(/^#{1,4}\s/, "")}</b></p>`);
    else if (/^\u0000\d+\u0000$/.test(para.trim())) out.push(para.trim());
    else out.push(`<p>${lines.join("<br>")}</p>`);
  }
  return out.join("").replace(/\u0000(\d+)\u0000/g, (_, i) => blocks[i]);
}

function splitThink(text, reasoning) {
  let think = reasoning || "", answer = text || "";
  const m = answer.match(/^\s*<think>([\s\S]*?)(<\/think>|$)/);
  if (m) { think += m[1]; answer = answer.slice(m[0].length); }
  return { think: think.trim(), answer, thinking: !!m && !m[2] };
}

function msgHTML(m, streaming) {
  if (m.role === "user") return `<div class="msg user"><div class="who">You</div><div class="body">${esc(m.content)}</div></div>`;
  const { think, answer, thinking } = splitThink(m.content, m.reasoning);
  return `<div class="msg assistant"><div class="who">AI</div><div class="body">
    ${think ? `<details class="think" ${thinking ? "open" : ""}><summary>${thinking ? "Thinking…" : "Show reasoning"}</summary><div>${esc(think)}</div></details>` : ""}
    <div class="${streaming ? "cursor" : ""}">${md(answer)}</div>${m.meta ? `<div class="meta">${esc(m.meta)}</div>` : ""}</div></div>`;
}

function renderMsgs() {
  const box = $("#msgs");
  if (!C.chat?.messages.length) { box.innerHTML = `<div class="empty" id="chatEmpty"></div>`; refreshChatModels(); return; }
  box.innerHTML = C.chat.messages.map((m) => msgHTML(m, false)).join("");
  box.scrollTop = box.scrollHeight;
}

const input = $("#input");
input.addEventListener("input", () => { input.style.height = "auto"; input.style.height = Math.min(input.scrollHeight, 220) + "px"; });
input.addEventListener("keydown", (e) => { if (e.key === "Enter" && !e.shiftKey) { e.preventDefault(); $("#composer").requestSubmit(); } });
$("#stopBtn").onclick = () => C.abort?.abort();

$("#composer").addEventListener("submit", async (e) => {
  e.preventDefault();
  const text = input.value.trim(), inst = $("#chatModel").value;
  if (!text || C.abort) return;
  if (!inst) return toast("Start a model in the Library first", true);
  const instInfo = S.instances.find((i) => i.id === inst);
  input.value = ""; input.style.height = "auto";
  C.chat.system = $("#sysPrompt").value;
  C.chat.model = instInfo?.model_name || "";
  C.chat.messages.push({ role: "user", content: text });
  if (C.chat.title === "New chat") C.chat.title = text.slice(0, 60);
  const reply = { role: "assistant", content: "", reasoning: "" };
  C.chat.messages.push(reply);
  renderMsgs();
  const box = $("#msgs");
  const history = C.chat.messages.slice(0, -1).map(({ role, content }) => ({ role, content: role === "assistant" ? splitThink(content).answer : content }));
  if (C.chat.system.trim()) history.unshift({ role: "system", content: C.chat.system });

  C.abort = new AbortController();
  $("#sendBtn").hidden = true; $("#stopBtn").hidden = false;
  const t0 = performance.now(); let tFirst = 0, nTok = 0, timings = null;
  try {
    const r = await fetch("/api/chat/" + inst, {
      method: "POST", signal: C.abort.signal,
      headers: { "X-AirGap-Token": TOKEN, "Content-Type": "application/json" },
      body: JSON.stringify({ messages: history, stream: true, temperature: +$("#temp").value, max_tokens: +$("#maxTok").value }),
    });
    if (!r.ok) { let m = r.statusText; try { m = (await r.json()).error?.message || m; } catch {} throw new Error(m); }
    const reader = r.body.getReader(), dec = new TextDecoder();
    let buf = "", last = 0;
    for (;;) {
      const { value, done } = await reader.read();
      if (done) break;
      buf += dec.decode(value, { stream: true });
      let i;
      while ((i = buf.indexOf("\n")) >= 0) {
        const line = buf.slice(0, i).trim(); buf = buf.slice(i + 1);
        if (!line.startsWith("data:")) continue;
        const data = line.slice(5).trim();
        if (data === "[DONE]") continue;
        try {
          const j = JSON.parse(data);
          if (j.timings) timings = j.timings;
          const d = j.choices?.[0]?.delta || {};
          if (d.content || d.reasoning_content) { if (!tFirst) tFirst = performance.now(); nTok++; }
          if (d.content) reply.content += d.content;
          if (d.reasoning_content) reply.reasoning += d.reasoning_content;
        } catch {}
      }
      if (performance.now() - last > 60) {
        last = performance.now();
        box.lastElementChild.outerHTML = msgHTML(reply, true);
        box.scrollTop = box.scrollHeight;
      }
    }
  } catch (err) {
    if (err.name !== "AbortError") { reply.content += (reply.content ? "\n\n" : "") + "⚠ " + err.message; toast(err.message, true); }
    else reply.content += " …(stopped)";
  } finally {
    const secs = (performance.now() - (tFirst || t0)) / 1000;
    const tps = timings?.predicted_per_second || (nTok && secs > 0 ? nTok / secs : 0);
    reply.meta = `${C.chat.model} · ${tps ? tps.toFixed(1) + " tok/s" : ""}${timings?.predicted_n ? " · " + timings.predicted_n + " tokens" : ""}`;
    $("#chatStat").textContent = tps ? `last reply: ${tps.toFixed(1)} tok/s` : "";
    C.abort = null; $("#sendBtn").hidden = false; $("#stopBtn").hidden = true;
    renderMsgs();
    api("/api/chats/" + C.chat.id, { method: "PUT", body: C.chat }).then(loadChatList).catch(() => {});
  }
});

// ------------------------------------------------------------------ boot & polling
(async function boot() {
  await Promise.all([refreshSystem(), loadCfg().catch(() => {})]);
  refreshOnline();
  const v = location.hash.slice(1);
  show($("#view-" + v) ? v : "home");
  setInterval(refreshDownloads, 1000);
  setInterval(async () => {
    const before = JSON.stringify(S.instances.map((i) => i.status));
    await loadInstances();
    const after = JSON.stringify(S.instances.map((i) => i.status));
    if ($("#view-library").classList.contains("active")) { if (before !== after) refreshLibrary(); else renderRunning(); }
    if (before !== after) {
      if ($("#view-chat").classList.contains("active") && !C.abort) refreshChatModels();
      const nowReady = S.instances.find((i) => i.id === S.pendingChat && i.status === "ready");
      if (nowReady) {
        S.pendingChat = null; S.chatInstance = nowReady.id;
        if (!$("#view-chat").classList.contains("active")) toast(`${nowReady.model_name} is ready — press Chat to talk to it`);
      }
    }
  }, 1500);
  setInterval(refreshSystem, 5000);
  setInterval(refreshOnline, 60000);
})();

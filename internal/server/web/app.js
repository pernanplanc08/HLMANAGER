let currentConfig = null;
let configLoadedOnce = false;
let latestAccounts = [];
let latestGroups = [];
let latestSecurity = { unlocked: false, needsSetup: false, needsMigration: false, legacyCount: 0 };
let selectedIDs = new Set();
let statusFilter = "all";
let activeGroupFilter = "__all__"; // "__all__", "__ungrouped__", or exact group name
let bulkMatchIDs = null; // null = off, Set<string> = active bulk search filter
let lastBulkResult = null;
let groupedView = true;
let collapsedGroups = new Set();
let moveTargetIDs = [];
let ghostActive = false;
let mutexActive = false;

const GROUP_COLORS = ["#38bdf8", "#4ade80", "#c084fc", "#fbbf24", "#f472b6", "#818cf8", "#fb923c", "#2dd4bf"];

let toastTimer = null;
function toast(msg, isErr = false) {
  const el = document.getElementById("toast");
  el.textContent = msg;
  el.style.borderColor = isErr ? "#ef4444" : "#6366f1";
  el.classList.remove("hidden");
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => el.classList.add("hidden"), 4000);
}

async function api(url, body = null) {
  try {
    const opts = body !== null
      ? { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(body) }
      : { method: "GET" };
    const r = await fetch(url, opts);
    const data = await r.json();
    if (r.status === 423 || data.locked) {
      updateLockOverlay({ unlocked: false, needsSetup: latestSecurity.needsSetup });
    }
    if (!data.ok && data.error) toast(data.error, true);
    return data;
  } catch (e) {
    toast("Koneksi ke server lokal terputus: " + e.message, true);
    return { ok: false, error: e.message };
  }
}

function escapeHtml(s) {
  return String(s ?? "").replace(/[&<>"']/g, (m) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[m]));
}

function escapeJs(s) {
  return String(s ?? "").replace(/\\/g, "\\\\").replace(/'/g, "\\'");
}

function formatUptime(sec) {
  if (!sec || sec < 0) return "0m";
  const h = Math.floor(sec / 3600);
  const m = Math.floor((sec % 3600) / 60);
  if (h > 0) return `${h}j ${m}m`;
  if (m > 0) return `${m}m`;
  return `${sec}d`;
}

// Modals
function openModal(id, subTab = null) {
  if (id === "modalAddAccount") {
    refreshGroupDatalist();
    const inp = document.getElementById("inputCookieGroup");
    if (inp && activeGroupFilter !== "__all__" && activeGroupFilter !== "__ungrouped__") {
      inp.value = activeGroupFilter;
    }
  }
  document.getElementById(id).classList.remove("hidden");
  if (subTab) switchModalTab(subTab);
}
function closeModal(id) {
  document.getElementById(id).classList.add("hidden");
}
function closeModalOnBg(e, id) {
  if (e.target.id === id) closeModal(id);
}
function switchModalTab(tabId) {
  document.querySelectorAll(".m-tab").forEach((b) => b.classList.toggle("active", b.dataset.mtab === tabId));
  document.querySelectorAll(".m-panel").forEach((p) => p.classList.toggle("active", p.id === tabId));
}

function getGroupObj(name) {
  const low = String(name || "").toLowerCase();
  return latestGroups.find((g) => g.name.toLowerCase() === low) || null;
}

function getGroupColor(name) {
  const g = getGroupObj(name);
  return g && g.color ? g.color : "#64748b";
}

function refreshGroupDatalist() {
  const dl = document.getElementById("groupNameDatalist");
  if (!dl) return;
  dl.innerHTML = latestGroups.map((g) => `<option value="${escapeHtml(g.name)}"></option>`).join("");
}

// Group Filters & View Mode
function selectGroupFilter(groupName) {
  activeGroupFilter = groupName;
  if (groupName !== "__all__" && groupName !== "__ungrouped__") {
    const g = getGroupObj(groupName);
    if (g && g.defaultPlaceId) {
      document.getElementById("placeIdInput").value = g.defaultPlaceId;
    }
    if (g && g.defaultJobId) {
      document.getElementById("jobIdInput").value = g.defaultJobId;
    }
  }
  renderGroupBar();
  renderAccountsTable();
}

function toggleGroupedView() {
  groupedView = !groupedView;
  const btn = document.getElementById("btnToggleGroupView");
  if (btn) btn.textContent = groupedView ? "▾ Grouped: ON" : "≡ Grouped: OFF";
  renderAccountsTable();
}

function toggleGroupCollapse(groupKey) {
  if (collapsedGroups.has(groupKey)) collapsedGroups.delete(groupKey);
  else collapsedGroups.add(groupKey);
  renderAccountsTable();
}

function renderGroupBar() {
  const box = document.getElementById("groupTabs");
  if (!box) return;

  const ungroupedAccs = latestAccounts.filter((a) => !a.group);
  const ungroupedRun = ungroupedAccs.filter((a) => a.status === "running" || a.status === "sleep").length;
  const totalRun = latestAccounts.filter((a) => a.status === "running" || a.status === "sleep").length;

  const pills = [];
  pills.push(`<button class="grp-pill ${activeGroupFilter === "__all__" ? "active" : ""}" style="--grp-color:#818cf8" onclick="selectGroupFilter('__all__')">
    <span>Semua</span>
    <span class="grp-cnt">${latestAccounts.length}</span>
    ${totalRun > 0 ? `<span class="grp-run">${totalRun}▶</span>` : ""}
  </button>`);

  latestGroups.forEach((g) => {
    const isAct = activeGroupFilter.toLowerCase() === g.name.toLowerCase();
    pills.push(`<button class="grp-pill ${isAct ? "active" : ""}" style="--grp-color:${escapeHtml(g.color)}" onclick="selectGroupFilter('${escapeJs(g.name)}')" ondblclick="openGroupModal('${escapeJs(g.id)}')" title="Klik untuk filter • Double-klik untuk edit grup">
      <span class="grp-dot" style="background:${escapeHtml(g.color)}"></span>
      <span>${escapeHtml(g.name)}</span>
      <span class="grp-cnt">${g.total}</span>
      ${g.running > 0 ? `<span class="grp-run">${g.running}▶</span>` : ""}
    </button>`);
  });

  if (ungroupedAccs.length > 0 && latestGroups.length > 0) {
    pills.push(`<button class="grp-pill ${activeGroupFilter === "__ungrouped__" ? "active" : ""}" style="--grp-color:#64748b" onclick="selectGroupFilter('__ungrouped__')">
      <span class="grp-dot" style="background:#64748b"></span>
      <span>Tanpa Grup</span>
      <span class="grp-cnt">${ungroupedAccs.length}</span>
      ${ungroupedRun > 0 ? `<span class="grp-run">${ungroupedRun}▶</span>` : ""}
    </button>`);
  }

  box.innerHTML = pills.join("");
}

// Filters
function toggleFilter(st) {
  statusFilter = (statusFilter === st) ? "all" : st;
  ["active", "running", "sleep", "warning", "dead"].forEach((k) => {
    const el = document.getElementById("kpi-" + k);
    if (el) el.classList.toggle("selected", statusFilter === k);
  });
  const pill = document.getElementById("activeFilterPill");
  if (statusFilter === "all") {
    pill.classList.add("hidden");
  } else {
    const labelMap = { active: "OFFLINE", running: "ONLINE", sleep: "SLEEP", warning: "WARNING", dead: "DEAD" };
    pill.textContent = `Filter: ${labelMap[statusFilter] || statusFilter.toUpperCase()} ×`;
    pill.classList.remove("hidden");
  }
  renderAccountsTable();
}

function clearSingleSearch() {
  document.getElementById("searchInput").value = "";
  renderAccountsTable();
}

function toggleSelectAll(checked) {
  const visible = getFilteredAccounts();
  if (checked) {
    visible.forEach((a) => selectedIDs.add(a.id));
  } else {
    visible.forEach((a) => selectedIDs.delete(a.id));
  }
  renderAccountsTable();
}

function toggleRowSelect(id, checked) {
  if (checked) selectedIDs.add(id);
  else selectedIDs.delete(id);
  document.getElementById("cntSelected").textContent = selectedIDs.size;
}

function getFilteredAccounts() {
  const q = (document.getElementById("searchInput").value || "").trim().toLowerCase();
  return latestAccounts.filter((a) => {
    if (bulkMatchIDs !== null && !bulkMatchIDs.has(a.id)) return false;
    if (activeGroupFilter === "__ungrouped__") {
      if (a.group) return false;
    } else if (activeGroupFilter !== "__all__") {
      if (String(a.group || "").toLowerCase() !== activeGroupFilter.toLowerCase()) return false;
    }
    if (statusFilter !== "all" && a.status !== statusFilter) return false;
    if (q) {
      const hay = `${a.username} ${a.displayName || ""} ${a.note || ""} ${a.group || ""} ${a.userId || ""} ${a.pid || ""}`.toLowerCase();
      if (!hay.includes(q)) return false;
    }
    return true;
  });
}

function fmtNum(v) {
  return Math.round(Number(v) || 0).toLocaleString("en-US");
}

function buildAccountRowHTML(a, idx, showGroupTag) {
  const isSel = selectedIDs.has(a.id);
  let stClass = "st-" + (a.status || "active");
  if (a.statusLabel === "OFFLINE") stClass = "st-offline";
  else if (a.statusLabel === "ONLINE WEB") stClass = "st-web";
  const stIcon = a.status === "warning" ? "⚠ " : (a.statusLabel === "OFFLINE" ? "○ " : (a.status === "running" ? "● " : ""));
  const t = a.telemetry || null;

  const parts = [];
  const noteLabel = a.note ? escapeHtml(a.note) : "Not set • Main account";
  parts.push(`<span class="d-item d-muted">✉ ${noteLabel}</span>`);

  if (t) {
    if (t.description) {
      parts.push(`<span class="d-item d-white">${escapeHtml(t.description)}</span>`);
    }
    if (t.hasCurrency) {
      const curLbl = t.currencyLabel ? ` ${escapeHtml(t.currencyLabel)}` : "";
      parts.push(`<span class="d-item d-gold">💰 ${fmtNum(t.currency)}${curLbl}</span>`);
      if (t.ratePerHour > 0 || t.gained !== 0) {
        const gainSign = t.gained >= 0 ? "+" : "";
        const gainTxt = t.gained !== 0 ? ` <span class="d-green">(${gainSign}${fmtNum(t.gained)})</span>` : "";
        parts.push(`<span class="d-item d-gold">💰 ${fmtNum(t.ratePerHour)}/h${gainTxt}</span>`);
      }
    }
    if (t.hasLevel) {
      const pctTxt = t.levelPct > 0 ? ` (${Math.round(t.levelPct)}%)` : "";
      parts.push(`<span class="d-item d-white">⭐ ${t.level}<span class="d-muted">${pctTxt}</span></span>`);
    }
    if (t.eta) {
      const pctTxt = (t.levelPct > 0 && !t.eta.includes("%")) ? ` (${Math.round(t.levelPct)}%)` : "";
      parts.push(`<span class="d-item d-cyan">⏳ ${escapeHtml(t.eta)}<span class="d-muted">${pctTxt}</span></span>`);
    }
    if (t.fps > 0) {
      const avgTxt = t.avgFps > 0 ? ` <span class="d-muted">(avg ${Math.round(t.avgFps)})</span>` : "";
      const fpsCls = t.fps >= 30 ? "d-green" : "d-gold";
      parts.push(`<span class="d-item ${fpsCls}">⚡ ${Math.round(t.fps)}${avgTxt}</span>`);
    }
    if (t.quest) {
      parts.push(`<span class="d-item d-purple">🎯 ${escapeHtml(t.quest)}</span>`);
    }
    if (t.presenceType === 2 && t.lastLocation) {
      parts.push(`<span class="d-item d-green">● ${escapeHtml(t.lastLocation)}</span>`);
    } else if (t.placeId && !a.pid) {
      parts.push(`<span class="d-item d-muted">Place ${escapeHtml(t.placeId)}</span>`);
    }
    if (t.logError) {
      parts.push(`<span class="d-item d-err">⚠ ${escapeHtml(t.logError)}</span>`);
    }
  }

  if (a.pid) {
    parts.push(`<span class="d-sep">|</span>`);
    parts.push(`<span class="d-item d-cyan">PID ${a.pid}</span>`);
    parts.push(`<span class="d-item d-muted">💾 ${a.workingMB.toFixed(0)} MB</span>`);
    if (a.cpuCapped) parts.push(`<span class="d-item d-green">Cap ${a.cpuCapPct}%</span>`);
    if (a.ecoQos) parts.push(`<span class="d-item d-green">EcoQoS</span>`);
    parts.push(`<span class="d-item d-muted">⏱ ${formatUptime(a.uptimeSec)}</span>`);
  } else if (!t || (!t.hasCurrency && !t.description)) {
    if (a.userId) parts.push(`<span class="d-item d-muted">ID ${a.userId}</span>`);
    if (t && t.presenceUpdatedAt) parts.push(`<span class="d-item d-muted">Live ${escapeHtml(t.presenceUpdatedAt)}</span>`);
    else if (a.lastChecked) parts.push(`<span class="d-item d-muted">Cek ${escapeHtml(a.lastChecked)}</span>`);
  }
  if (a.lastError) {
    parts.push(`<span class="d-item d-err">${escapeHtml(a.lastError)}</span>`);
  }

  const grpBadge = (showGroupTag && a.group)
    ? `<span class="grp-tag" style="border-color:${escapeHtml(getGroupColor(a.group))}55"><span class="grp-dot" style="width:6px;height:6px;background:${escapeHtml(getGroupColor(a.group))}"></span>${escapeHtml(a.group)}</span>`
    : "";

  const actions = a.pid
    ? `
      <button class="btn-xs" onclick="focusPid(${a.pid})">Fokus</button>
      <button class="btn-xs" onclick="trimPid(${a.pid})">Trim</button>
      <button class="btn-xs" onclick="openMoveGroupModal(['${a.id}'])">Grup</button>
      <button class="btn-xs danger" onclick="closePid(${a.pid})">Tutup</button>
    `
    : `
      <button class="btn-xs play" onclick="launchSingle('${a.id}')">Launch</button>
      <button class="btn-xs" onclick="openMoveGroupModal(['${a.id}'])">Grup</button>
      <button class="btn-xs" onclick="editNote('${a.id}', '${escapeJs(a.note || "")}')">Note</button>
      <button class="btn-xs" onclick="checkSingle('${a.id}')">Cek</button>
    `;

  return `<tr class="${isSel ? "row-selected" : ""}">
    <td class="col-cb"><input type="checkbox" ${isSel ? "checked" : ""} onchange="toggleRowSelect('${a.id}', this.checked)" /></td>
    <td class="col-num">${idx}</td>
    <td class="col-user" title="${escapeHtml(a.displayName || a.username)}">${escapeHtml(a.username)}${grpBadge}</td>
    <td class="col-status"><span class="st-badge ${stClass}">${stIcon}${escapeHtml(a.statusLabel || a.status.toUpperCase())}</span></td>
    <td class="col-desc"><div class="desc-line">${parts.join("")}</div></td>
    <td class="col-act"><div class="row-actions">${actions}</div></td>
  </tr>`;
}

function renderAccountsTable() {
  const rows = getFilteredAccounts();
  document.getElementById("cntSelected").textContent = selectedIDs.size;
  const tbody = document.getElementById("accountsBody");

  if (rows.length === 0) {
    tbody.innerHTML = `<tr><td colspan="6" class="empty-cell">${
      latestAccounts.length === 0
        ? 'Belum ada akun tersimpan. Klik <b>+ Add Account</b> di kiri bawah untuk memasukkan cookie <code>.ROBLOSECURITY</code>.'
        : 'Tidak ada akun yang cocok dengan filter / grup saat ini.'
    }</td></tr>`;
    return;
  }

  // Collapsible Grouped View when viewing "All" and at least 1 group exists
  const useSections = groupedView && activeGroupFilter === "__all__" && latestGroups.length > 0;
  if (!useSections) {
    tbody.innerHTML = rows.map((a, i) => buildAccountRowHTML(a, i + 1, activeGroupFilter === "__all__")).join("");
    return;
  }

  // Bucket rows by group
  const buckets = new Map();
  latestGroups.forEach((g) => buckets.set(g.name.toLowerCase(), { name: g.name, id: g.id, color: g.color, placeId: g.defaultPlaceId || "", items: [] }));
  const ungrouped = { name: "Tanpa Grup", id: "", color: "#64748b", placeId: "", items: [], isUngrouped: true };

  rows.forEach((a) => {
    const k = String(a.group || "").toLowerCase();
    if (k && buckets.has(k)) {
      buckets.get(k).items.push(a);
    } else if (k) {
      buckets.set(k, { name: a.group, id: "", color: getGroupColor(a.group), placeId: "", items: [a] });
    } else {
      ungrouped.items.push(a);
    }
  });

  const sections = [];
  buckets.forEach((b) => { if (b.items.length > 0) sections.push(b); });
  if (ungrouped.items.length > 0) sections.push(ungrouped);

  const html = [];
  let rowNum = 1;
  sections.forEach((sec) => {
    const secKey = sec.isUngrouped ? "__ungrouped__" : sec.name.toLowerCase();
    const isCollapsed = collapsedGroups.has(secKey);
    const runCnt = sec.items.filter((x) => x.status === "running" || x.status === "sleep").length;
    const allChecked = sec.items.every((x) => selectedIDs.has(x.id));
    const placeHint = sec.placeId ? ` &bull; Place ${escapeHtml(sec.placeId)}` : "";
    const editBtn = sec.id
      ? `<button class="btn-xs" onclick="event.stopPropagation(); openGroupModal('${escapeJs(sec.id)}')">Edit</button>`
      : "";

    html.push(`<tr class="grp-header-row" style="--grp-color:${escapeHtml(sec.color)}" onclick="toggleGroupCollapse('${escapeJs(secKey)}')">
      <td colspan="6" class="grp-header-cell">
        <div class="grp-header-wrap">
          <div class="grp-header-left">
            <span class="grp-chevron">${isCollapsed ? "▸" : "▾"}</span>
            <span class="grp-dot" style="background:${escapeHtml(sec.color)}"></span>
            <span>${escapeHtml(sec.name)}</span>
            <span class="grp-meta">(${sec.items.length} akun${runCnt > 0 ? ` &bull; ${runCnt} running` : ""}${placeHint})</span>
          </div>
          <div class="grp-header-actions">
            <button class="btn-xs" onclick="event.stopPropagation(); selectGroupAccounts('${escapeJs(secKey)}', ${!allChecked})">${allChecked ? "Batal Pilih" : "Pilih Grup"}</button>
            <button class="btn-xs play" onclick="event.stopPropagation(); launchGroup('${escapeJs(secKey)}')">▶ Launch Grup</button>
            ${editBtn}
          </div>
        </div>
      </td>
    </tr>`);

    if (!isCollapsed) {
      sec.items.forEach((a) => {
        html.push(buildAccountRowHTML(a, rowNum++, false));
      });
    } else {
      rowNum += sec.items.length;
    }
  });

  tbody.innerHTML = html.join("");
}

function hydrateConfigForm(cfg) {
  currentConfig = cfg;
  document.getElementById("cfgAutoOptimize").checked = !!cfg.autoOptimize;
  document.getElementById("cfgCpuCapEnabled").checked = !!cfg.cpuCapEnabled;
  document.getElementById("cfgCpuCapPercent").value = cfg.cpuCapPercent || 15;
  document.getElementById("lblCpuPct").textContent = (cfg.cpuCapPercent || 15) + "%";
  document.getElementById("cfgEcoQoS").checked = !!cfg.ecoQosEnabled;
  document.getElementById("cfgPriorityMode").value = cfg.priorityMode || "idle";
  document.getElementById("cfgECorePin").checked = !!cfg.eCorePinEnabled;
  document.getElementById("cfgAutoTrim").checked = !!cfg.autoTrimEnabled;
  document.getElementById("cfgAutoTrimSec").value = cfg.autoTrimSec || 25;
  document.getElementById("cfgWasapiMute").checked = !!cfg.wasapiMuteEnabled;
  document.getElementById("cfgAutoArrange").checked = !!cfg.autoArrangeOnNew;
  document.getElementById("cfgWindowMode").value = cfg.windowMode || "ultra_micro";
  document.getElementById("cfgFreezeWatchdog").checked = !!cfg.freezeWatchdog;
  document.getElementById("cfgLeakMB").value = cfg.leakThresholdMB || 0;
  document.getElementById("gfxFpsCap").value = cfg.fpsCap || 15;
  document.getElementById("gfxQuality").value = cfg.graphicsQuality || 1;
  document.getElementById("gfxApi").value = cfg.graphicsApi || "d3d11";
  document.getElementById("waveDelay").value = cfg.waveDelaySec || 8;
  document.getElementById("waveMaxCpu").value = cfg.waveMaxCpuPct || 80;
  document.getElementById("waveMaxRam").value = cfg.waveMaxRamPct || 90;
  const arCb = document.getElementById("cfgAutoRejoin");
  if (arCb) arCb.checked = !!cfg.autoRejoinEnabled;
  document.getElementById("placeIdInput").value = cfg.defaultPlaceId || "";
  document.getElementById("jobIdInput").value = cfg.defaultJobId || "";
  const tf = document.getElementById("cfgTelemetryFolder");
  if (tf) tf.value = cfg.telemetryFolder || "";
}

function collectConfigFromForm() {
  const c = Object.assign({}, currentConfig || {});
  c.autoOptimize = document.getElementById("cfgAutoOptimize").checked;
  c.cpuCapEnabled = document.getElementById("cfgCpuCapEnabled").checked;
  c.cpuCapPercent = parseInt(document.getElementById("cfgCpuCapPercent").value, 10) || 15;
  c.ecoQosEnabled = document.getElementById("cfgEcoQoS").checked;
  c.priorityMode = document.getElementById("cfgPriorityMode").value;
  c.eCorePinEnabled = document.getElementById("cfgECorePin").checked;
  c.autoTrimEnabled = document.getElementById("cfgAutoTrim").checked;
  c.autoTrimSec = parseInt(document.getElementById("cfgAutoTrimSec").value, 10) || 25;
  c.wasapiMuteEnabled = document.getElementById("cfgWasapiMute").checked;
  c.autoArrangeOnNew = document.getElementById("cfgAutoArrange").checked;
  c.windowMode = document.getElementById("cfgWindowMode").value;
  c.freezeWatchdog = document.getElementById("cfgFreezeWatchdog").checked;
  c.leakThresholdMB = parseInt(document.getElementById("cfgLeakMB").value, 10) || 0;
  c.fpsCap = parseInt(document.getElementById("gfxFpsCap").value, 10) || 15;
  c.graphicsQuality = parseInt(document.getElementById("gfxQuality").value, 10) || 1;
  c.graphicsApi = document.getElementById("gfxApi").value;
  c.waveDelaySec = parseInt(document.getElementById("waveDelay").value, 10) || 8;
  c.waveMaxCpuPct = parseInt(document.getElementById("waveMaxCpu").value, 10) || 80;
  c.waveMaxRamPct = parseInt(document.getElementById("waveMaxRam").value, 10) || 90;
  const arCb = document.getElementById("cfgAutoRejoin");
  if (arCb) c.autoRejoinEnabled = !!arCb.checked;
  c.defaultPlaceId = document.getElementById("placeIdInput").value.trim();
  c.defaultJobId = document.getElementById("jobIdInput").value.trim();
  const tf = document.getElementById("cfgTelemetryFolder");
  if (tf) c.telemetryFolder = tf.value.trim();
  return c;
}

async function pollStatus() {
  const data = await api("/api/status");
  if (!data.ok) return;

  if (data.security) {
    updateLockOverlay(data.security);
  }

  const sys = data.system || {};
  const mem = sys.memory || {};
  const mx = data.mutex || {};
  const gfx = data.graphics || {};
  const counts = data.accountCounts || {};
  const dw = data.directWave || {};
  const ck = data.cookieCheck || {};
  const tele = data.telemetry || {};

  if (!configLoadedOnce && data.config) {
    hydrateConfigForm(data.config);
    configLoadedOnce = true;
  }

  const alSel = document.getElementById("secAutoLockMin");
  if (alSel && data.security && document.activeElement !== alSel) {
    alSel.value = String(data.security.autoLockMinutes || 0);
  }
  const ciEl = document.getElementById("lblCipherInfo");
  if (ciEl && data.security && data.security.cipherInfo) {
    ciEl.textContent = data.security.cipherInfo;
  }
  const sdEl = document.getElementById("lblStorageDir");
  if (sdEl && data.security && data.security.storageDir) {
    sdEl.textContent = data.security.storageDir;
  }
  const smEl = document.getElementById("lblStorageMode");
  const migBtn = document.getElementById("btnMigratePortable");
  if (smEl && data.security) {
    if (data.security.isPortable) {
      smEl.textContent = "Portable Mode (.\\data\\)";
      smEl.className = "mini-pill ok";
      if (migBtn) migBtn.classList.add("hidden");
    } else {
      smEl.textContent = "AppData Mode";
      smEl.className = "mini-pill muted";
      if (migBtn) migBtn.classList.remove("hidden");
    }
  }
  const arLive = document.getElementById("cfgAutoRejoin");
  if (arLive && data.security && document.activeElement !== arLive) {
    arLive.checked = !!data.security.autoRejoinEnabled;
  }

  const teleEl = document.getElementById("lblTeleFolderStatus");
  if (teleEl) {
    teleEl.textContent = tele.folder
      ? `Aktif memantau: ${tele.folder} (${tele.hits || 0} entri terbaca, scan terakhir: ${tele.lastScan || "-"})`
      : "Status: Belum disetel (tetap menerima POST /api/telemetry & membaca log resmi Roblox)";
  }

  // System strip
  document.getElementById("topSysCpu").textContent = `CPU ${(sys.cpuPercent || 0).toFixed(0)}%`;
  document.getElementById("topSysRam").textContent = `RAM ${((mem.usedPhysMB || 0) / 1024).toFixed(1)}/${((mem.totalPhysMB || 0) / 1024).toFixed(0)} GB`;
  document.getElementById("topSysCommit").textContent = `Commit ${(mem.commitLoadPct || 0).toFixed(0)}%`;
  document.getElementById("topRobloxRam").textContent = `Roblox ${(sys.totalRobloxRamMB || 0).toFixed(0)} MB (${sys.clientCount || 0})`;

  // Badges
  const bAdmin = document.getElementById("badgeAdmin");
  if (sys.isAdmin) {
    bAdmin.textContent = "Admin";
    bAdmin.className = "mini-pill ok";
  } else {
    bAdmin.textContent = "User Mode";
    bAdmin.className = "mini-pill warn";
  }

  mutexActive = !!mx.active;
  const bMutex = document.getElementById("badgeMutex");
  bMutex.textContent = mx.active ? (mx.conflict ? "Mutex: Shared" : "Mutex: ON") : "Mutex: Off";
  bMutex.className = mx.active ? (mx.conflict ? "mini-pill warn" : "mini-pill ok") : "mini-pill muted";

  // KPI counters
  document.getElementById("cntActive").textContent = counts.active || 0;
  document.getElementById("cntRunning").textContent = counts.running || 0;
  document.getElementById("cntSleep").textContent = counts.sleep || 0;
  document.getElementById("cntWarning").textContent = counts.warning || 0;
  document.getElementById("cntDead").textContent = counts.dead || 0;
  document.getElementById("cntTotal").textContent = counts.total || 0;

  // Check card live state
  document.getElementById("checkSub").textContent = ck.running ? ck.phase : "Check Cookies";
  document.getElementById("checkVal").textContent = ck.running ? `${ck.done}/${ck.total}` : "Check";

  // Preset indicator
  const presetName = (data.config && data.config.preset) ? data.config.preset : "custom";
  document.getElementById("optPresetSub").textContent = `Preset: ${presetName}`;

  // Commit RAM warning
  const commitEl = document.getElementById("commitAlert");
  if ((mem.commitLoadPct || 0) >= 85) {
    commitEl.textContent = `PERINGATAN: Commit RAM / Pagefile sudah ${mem.commitLoadPct.toFixed(1)}%! Rawan layar putih/crash. Klik Trim RAM atau perbesar Pagefile di menu Optimizer.`;
    commitEl.classList.remove("hidden");
  } else {
    commitEl.classList.add("hidden");
  }

  // Wave banner
  const wb = document.getElementById("waveBanner");
  if (dw.running) {
    document.getElementById("waveBannerText").textContent = `[Wave-Launch ${dw.completed}/${dw.total}] ${dw.phase}`;
    wb.classList.remove("hidden");
  } else {
    wb.classList.add("hidden");
  }

  // Ghost toggle
  ghostActive = !!sys.ghostModeActive;
  document.getElementById("btnGhostBottom").textContent = ghostActive ? "Wake All" : "Ghost AFK";

  // Modal live details
  const topo = sys.cpuTopology || {};
  document.getElementById("lblCpuTopo").textContent = topo.isHybrid
    ? `${topo.pCoreCount}P/${topo.eCoreCount}E`
    : `${topo.totalLogical || 0}T`;
  document.getElementById("lblCoolMode").textContent = sys.coolMode && sys.coolMode.active ? `Aktif (Max ${sys.coolMode.maxCpuPct}%)` : "Nonaktif";
  document.getElementById("lblSmoothStatus").textContent = gfx.smoothPlasticActive ? "AKTIF" : "Default";
  document.getElementById("mutexDetail").textContent = mx.active
    ? (mx.conflict ? `Aktif (Shared): ${mx.conflictReason}` : "Aktif — RoScale64 memegang ROBLOX_singletonEvent & ROBLOX_singletonMutex.")
    : "Nonaktif — otomatis dinyalakan saat kamu klik Launch banyak akun.";
  const pfList = (gfx.pagefileConfig || []).join(", ") || "Otomatis";
  document.getElementById("pagefileDetail").textContent =
    `Pagefile aktif: ${((mem.pagefileSizeMB || 0) / 1024).toFixed(1)} GB | Registry: ${pfList}`;

  // Accounts & Groups
  latestGroups = data.groups || [];
  latestAccounts = data.accounts || [];
  // Reset activeGroupFilter if group was deleted
  if (activeGroupFilter !== "__all__" && activeGroupFilter !== "__ungrouped__") {
    if (!getGroupObj(activeGroupFilter)) {
      activeGroupFilter = "__all__";
    }
  }
  // Prune stale selected IDs
  const aliveIds = new Set(latestAccounts.map((a) => a.id));
  for (const id of Array.from(selectedIDs)) {
    if (!aliveIds.has(id)) selectedIDs.delete(id);
  }
  renderGroupBar();
  renderAccountsTable();

  // Raw process list inside logs tab
  const procs = sys.clients || [];
  document.getElementById("lblProcCount").textContent = procs.length;
  document.getElementById("procListBox").innerHTML = procs.length === 0
    ? `<div class="muted">Belum ada proses RobloxPlayerBeta.exe aktif.</div>`
    : procs.map((c) => `<div class="proc-row">
        <span><b>PID ${c.pid}</b> &bull; ${escapeHtml(c.title || "Roblox")} &bull; ${c.workingMB.toFixed(0)} MB (${c.width}&times;${c.height})</span>
        <span class="row-actions">
          <button class="btn-xs" onclick="focusPid(${c.pid})">Fokus</button>
          <button class="btn-xs" onclick="trimPid(${c.pid})">Trim</button>
          <button class="btn-xs danger" onclick="closePid(${c.pid})">Tutup</button>
        </span>
      </div>`).join("");

  // Logs
  const logs = (data.logs || []).slice().reverse();
  document.getElementById("logBox").innerHTML = logs.map((l) =>
    `<div class="log-line ${l.level}"><span class="t">[${l.time}]</span>${escapeHtml(l.message)}</div>`
  ).join("");
}

// Account Actions
async function submitImportCookies() {
  const cookies = document.getElementById("inputCookies").value.trim();
  if (!cookies) return toast("Masukkan minimal 1 cookie .ROBLOSECURITY!", true);
  const note = document.getElementById("inputCookieNote").value.trim();
  const group = (document.getElementById("inputCookieGroup")?.value || "").trim();
  const verify = document.getElementById("inputCookieVerify").checked;
  const r = await api("/api/accounts/import", { cookies, note, group, verify });
  if (r.ok) {
    const res = r.result || {};
    toast(`Impor selesai: +${res.added || 0} baru, ${res.updated || 0} diperbarui${res.invalid ? `, ${res.invalid} invalid` : ""}.`);
    document.getElementById("inputCookies").value = "";
    closeModal("modalAddAccount");
    pollStatus();
  }
}

// Group CRUD, Move & Launch Handlers
function renderColorSwatches(selectedColor) {
  const box = document.getElementById("colorSwatches");
  if (!box) return;
  document.getElementById("editGroupColor").value = selectedColor || GROUP_COLORS[0];
  box.innerHTML = GROUP_COLORS.map((c) =>
    `<button type="button" class="swatch ${c === selectedColor ? "selected" : ""}" style="background:${c}" onclick="renderColorSwatches('${c}')"></button>`
  ).join("");
}

function openGroupModal(groupId) {
  const g = groupId ? latestGroups.find((x) => x.id === groupId) : null;
  document.getElementById("modalGroupTitle").textContent = g ? `Edit Group: ${g.name}` : "Buat Group Baru";
  document.getElementById("editGroupId").value = g ? g.id : "";
  document.getElementById("editGroupName").value = g ? g.name : "";
  document.getElementById("editGroupPlaceId").value = g ? (g.defaultPlaceId || "") : "";
  document.getElementById("editGroupJobId").value = g ? (g.defaultJobId || "") : "";
  renderColorSwatches(g ? g.color : GROUP_COLORS[latestGroups.length % GROUP_COLORS.length]);
  document.getElementById("btnDeleteGroup").classList.toggle("hidden", !g);
  openModal("modalGroup");
}

async function submitSaveGroup() {
  const id = document.getElementById("editGroupId").value.trim();
  const name = document.getElementById("editGroupName").value.trim();
  const color = document.getElementById("editGroupColor").value.trim();
  const defaultPlaceId = document.getElementById("editGroupPlaceId").value.trim();
  const defaultJobId = document.getElementById("editGroupJobId").value.trim();
  if (!name) return toast("Nama group wajib diisi!", true);

  const r = await api("/api/groups/save", { id, name, color, defaultPlaceId, defaultJobId });
  if (r.ok) {
    toast(id ? `Group "${name}" diperbarui.` : `Group "${name}" dibuat!`);
    closeModal("modalGroup");
    pollStatus();
  }
}

async function submitDeleteGroup() {
  const id = document.getElementById("editGroupId").value.trim();
  const name = document.getElementById("editGroupName").value.trim();
  if (!id) return;
  if (!confirm(`Hapus group "${name}"? Akun di dalamnya TIDAK dihapus, hanya dipindahkan ke Tanpa Grup.`)) return;
  const r = await api("/api/groups/delete", { id });
  if (r.ok) {
    toast(`Group "${name}" dihapus.`);
    closeModal("modalGroup");
    pollStatus();
  }
}

function openMoveGroupModal(explicitIDs = null) {
  const ids = Array.isArray(explicitIDs) ? explicitIDs : Array.from(selectedIDs);
  if (ids.length === 0) return toast("Centang minimal 1 akun yang ingin dipindahkan ke group.", true);
  moveTargetIDs = ids;
  document.getElementById("moveGroupCount").textContent = ids.length;
  const sel = document.getElementById("moveGroupSelect");
  sel.innerHTML = `<option value="">-- Tanpa Grup (Ungrouped) --</option>` +
    latestGroups.map((g) => `<option value="${escapeHtml(g.name)}">${escapeHtml(g.name)} (${g.total})</option>`).join("");
  if (ids.length === 1) {
    const acc = latestAccounts.find((a) => a.id === ids[0]);
    if (acc && acc.group) sel.value = acc.group;
  }
  document.getElementById("moveGroupNewInput").value = "";
  openModal("modalMoveGroup");
}

async function submitMoveGroup() {
  const newGrp = document.getElementById("moveGroupNewInput").value.trim();
  const group = newGrp || document.getElementById("moveGroupSelect").value;
  const r = await api("/api/accounts/assign-group", { ids: moveTargetIDs, group });
  if (r.ok) {
    toast(`${r.updated} akun dipindahkan ke "${group || "Tanpa Grup"}".`);
    closeModal("modalMoveGroup");
    pollStatus();
  }
}

function selectGroupAccounts(secKey, checkVal) {
  latestAccounts.forEach((a) => {
    const match = secKey === "__ungrouped__" ? !a.group : String(a.group || "").toLowerCase() === secKey;
    if (match) {
      if (checkVal) selectedIDs.add(a.id);
      else selectedIDs.delete(a.id);
    }
  });
  renderAccountsTable();
}

async function launchGroup(secKey) {
  const members = latestAccounts.filter((a) => {
    const match = secKey === "__ungrouped__" ? !a.group : String(a.group || "").toLowerCase() === secKey;
    return match && a.status === "active";
  });
  if (members.length === 0) return toast("Tidak ada akun berstatus OFFLINE (siap launch) di grup ini.", true);

  const g = secKey === "__ungrouped__" ? null : latestGroups.find((x) => x.name.toLowerCase() === secKey);
  const placeId = (g && g.defaultPlaceId) ? g.defaultPlaceId : document.getElementById("placeIdInput").value.trim();
  const jobOrPriv = (g && g.defaultJobId) ? g.defaultJobId : document.getElementById("jobIdInput").value.trim();
  if (!placeId) return toast("Isi Place ID di bar bawah atau di Edit Group terlebih dahulu!", true);

  const payload = { accountIds: members.map((a) => a.id), placeId };
  if (jobOrPriv.includes("privateServerLinkCode") || jobOrPriv.includes("linkCode")) {
    payload.privateCode = jobOrPriv;
  } else {
    payload.jobId = jobOrPriv;
  }
  const r = await api("/api/accounts/launch", payload);
  if (r.ok) toast(`Wave-Launch grup "${g ? g.name : "Tanpa Grup"}" dimulai (${members.length} akun)!`);
  pollStatus();
}

async function actionRemoveSelected() {
  const ids = Array.from(selectedIDs);
  if (ids.length === 0) return toast("Centang minimal 1 akun yang ingin dihapus.", true);
  if (!confirm(`Hapus ${ids.length} akun terpilih dari brankas RoScale64?`)) return;
  const r = await api("/api/accounts/remove", { ids });
  if (r.ok) {
    selectedIDs.clear();
    toast(`${r.removed} akun dihapus.`);
    pollStatus();
  }
}

async function editNote(id, curNote) {
  const next = prompt("Ubah catatan / label akun:", curNote || "");
  if (next === null) return;
  const r = await api("/api/accounts/note", { id, note: next });
  if (r.ok) {
    toast("Catatan diperbarui.");
    pollStatus();
  }
}

async function checkSingle(id) {
  const r = await api("/api/accounts/check", { ids: [id] });
  if (r.ok) toast("Memeriksa cookie akun...");
}

async function actionCheckAllCookies() {
  const ids = Array.from(selectedIDs);
  const r = await api("/api/accounts/check", { ids });
  if (r.ok) toast(`Memeriksa ${r.count} cookie...`);
}

function actionExportCookies() {
  document.getElementById("exportPassInput").value = "";
  openModal("modalExportAuth");
  setTimeout(() => document.getElementById("exportPassInput").focus(), 50);
}

async function submitExportWithPasscode(e) {
  e.preventDefault();
  const passcode = document.getElementById("exportPassInput").value;
  if (!passcode) return;
  const ids = Array.from(selectedIDs);
  const r = await api("/api/accounts/export", { ids, onlyValid: ids.length === 0, passcode });
  if (r.ok) {
    document.getElementById("exportPassInput").value = "";
    closeModal("modalExportAuth");
    document.getElementById("exportCount").textContent = r.count || 0;
    document.getElementById("exportBox").value = r.cookies || "";
    openModal("modalExport");
  }
}

// Vault Lock / Setup / Change Passcode / Auto-Lock Handlers
function updateLockOverlay(sec) {
  latestSecurity = Object.assign({}, latestSecurity, sec);
  const screen = document.getElementById("vaultLockScreen");
  if (!screen) return;

  if (latestSecurity.unlocked) {
    screen.classList.add("hidden");
    return;
  }

  const wasHidden = screen.classList.contains("hidden");
  screen.classList.remove("hidden");

  const isSetup = !!latestSecurity.needsSetup;
  document.getElementById("lockTitle").textContent = isSetup ? "Buat Kode Enkripsi Lokal" : "Brankas Terkunci";
  document.getElementById("lockSubtitle").textContent = isSetup
    ? "Seluruh cookie akun akan dienkripsi memakai PBKDF2-SHA256 + AES-256-GCM sebelum disimpan ke disk."
    : "Masukkan kode enkripsi lokal untuk membuka brankas cookie HLMANAGER.";
  document.getElementById("lockSubmitBtn").textContent = isSetup ? "Buat Kode & Enkripsi Brankas" : "Buka Brankas";
  document.getElementById("lockConfirmWrap").classList.toggle("hidden", !isSetup);

  const mig = document.getElementById("lockMigrateBanner");
  if (isSetup && latestSecurity.needsMigration && latestSecurity.legacyCount > 0) {
    mig.textContent = `Ditemukan ${latestSecurity.legacyCount} akun dari versi sebelumnya — akan otomatis dimigrasi & dienkripsi ke AES-256-GCM tanpa kehilangan data.`;
    mig.classList.remove("hidden");
  } else {
    mig.classList.add("hidden");
  }

  if (wasHidden) {
    document.getElementById("lockPassInput").value = "";
    document.getElementById("lockPassConfirm").value = "";
    document.getElementById("lockError").classList.add("hidden");
    setTimeout(() => document.getElementById("lockPassInput").focus(), 60);
  }
}

async function submitVaultLockForm(e) {
  e.preventDefault();
  const pass = document.getElementById("lockPassInput").value;
  const errEl = document.getElementById("lockError");
  errEl.classList.add("hidden");

  if (latestSecurity.needsSetup) {
    const confirmPass = document.getElementById("lockPassConfirm").value;
    if (pass.length < 4) {
      errEl.textContent = "Kode enkripsi minimal 4 karakter.";
      errEl.classList.remove("hidden");
      return;
    }
    if (pass !== confirmPass) {
      errEl.textContent = "Konfirmasi kode enkripsi tidak cocok.";
      errEl.classList.remove("hidden");
      return;
    }
    const r = await api("/api/vault/setup", { passcode: pass });
    if (r.ok) {
      document.getElementById("lockPassInput").value = "";
      document.getElementById("lockPassConfirm").value = "";
      toast(r.migrated > 0 ? `Brankas terenkripsi dibuat (${r.migrated} akun dimigrasi aman)!` : "Brankas terenkripsi AES-256-GCM siap digunakan!");
      pollStatus();
    } else if (r.error) {
      errEl.textContent = r.error;
      errEl.classList.remove("hidden");
    }
    return;
  }

  const r = await api("/api/vault/unlock", { passcode: pass });
  if (r.ok) {
    document.getElementById("lockPassInput").value = "";
    toast("Brankas berhasil dibuka.");
    pollStatus();
  } else {
    errEl.textContent = r.error || "Kode enkripsi salah.";
    errEl.classList.remove("hidden");
    document.getElementById("lockPassInput").select();
  }
}

async function actionLockVault() {
  const r = await api("/api/vault/lock", {});
  if (r.ok) {
    selectedIDs.clear();
    clearBulkFilter();
    closeModal("modalOptimizer");
    updateLockOverlay(r.security || { unlocked: false, needsSetup: false });
    toast("Brankas dikunci (kunci AES dihapus dari RAM).");
  }
}

async function submitChangePasscode() {
  const oldPasscode = document.getElementById("secOldPass").value;
  const newPasscode = document.getElementById("secNewPass").value;
  const confirmPass = document.getElementById("secNewPassConfirm").value;
  if (!oldPasscode || !newPasscode) return toast("Isi kode lama dan kode baru.", true);
  if (newPasscode.length < 4) return toast("Kode baru minimal 4 karakter.", true);
  if (newPasscode !== confirmPass) return toast("Konfirmasi kode baru tidak cocok.", true);

  const r = await api("/api/vault/change-passcode", { oldPasscode, newPasscode });
  if (r.ok) {
    document.getElementById("secOldPass").value = "";
    document.getElementById("secNewPass").value = "";
    document.getElementById("secNewPassConfirm").value = "";
    toast("Kode enkripsi berhasil diubah & brankas dienkripsi ulang!");
  }
}

async function submitAutoLockSetting() {
  const minutes = parseInt(document.getElementById("secAutoLockMin").value, 10) || 0;
  const r = await api("/api/vault/autolock", { minutes });
  if (r.ok) toast(minutes > 0 ? `Auto-Lock aktif (${minutes} menit idle).` : "Auto-Lock dimatikan.");
}

async function submitAutoRejoinSetting() {
  const enabled = !!document.getElementById("cfgAutoRejoin")?.checked;
  const r = await api("/api/vault/autorejoin", { enabled });
  if (r.ok) toast(enabled ? "Auto-Rejoin Watchdog AKTIF." : "Auto-Rejoin Watchdog dimatikan.");
}

async function actionOpenDataFolder() {
  const r = await api("/api/vault/open-folder", {});
  if (r.ok) toast(`Membuka folder data: ${r.dir || ""}`);
}

async function actionMigratePortable() {
  if (!confirm("Salin brankas terenkripsi (vault.enc.json) & config ke folder .\\data\\ di sebelah RoScale64.exe dan aktifkan Mode Portable?")) return;
  const r = await api("/api/vault/migrate-portable", {});
  if (r.ok) {
    toast(r.message || "Migrasi ke Mode Portable selesai! Restart aplikasi agar aktif penuh.");
    pollStatus();
  }
}

async function actionBackupVault() {
  try {
    const resp = await fetch("/api/vault/backup");
    if (!resp.ok) {
      const errData = await resp.json().catch(() => ({}));
      return toast(errData.error || "Gagal mengunduh backup brankas.", true);
    }
    const blob = await resp.blob();
    const url = URL.createObjectURL(blob);
    const a = document.createElement("a");
    a.href = url;
    const stamp = new Date().toISOString().slice(0, 10);
    a.download = `hlmanager-vault-backup-${stamp}.enc.json`;
    document.body.appendChild(a);
    a.click();
    a.remove();
    URL.revokeObjectURL(url);
    toast("File backup terenkripsi (.enc.json) berhasil diunduh.");
  } catch (e) {
    toast("Gagal backup brankas: " + e.message, true);
  }
}

function triggerRestoreVaultFile() {
  const inp = document.getElementById("restoreVaultFile");
  if (!inp) return;
  inp.value = "";
  inp.click();
}

async function handleRestoreVaultFile(input) {
  const file = input && input.files && input.files[0];
  if (!file) return;
  if (!confirm(`Restore brankas dari "${file.name}"? Brankas saat ini akan diganti dan dikunci — kamu perlu memasukkan kode enkripsi milik file backup tersebut.`)) {
    input.value = "";
    return;
  }
  try {
    const text = await file.text();
    const r = await api("/api/vault/restore", { envelopeJson: text });
    if (r.ok) {
      selectedIDs.clear();
      clearBulkFilter();
      closeModal("modalOptimizer");
      updateLockOverlay(r.security || { unlocked: false, needsSetup: false });
      toast("Restore berhasil! Masukkan kode enkripsi dari file backup untuk membuka.");
    }
  } catch (e) {
    toast("Gagal membaca file backup: " + e.message, true);
  } finally {
    input.value = "";
  }
}

// Bulk Username Search Handlers
function openBulkSearchModal() {
  openModal("modalBulkSearch");
  setTimeout(() => document.getElementById("bulkSearchInput").focus(), 50);
}

async function runBulkSearch() {
  const usernames = document.getElementById("bulkSearchInput").value.trim();
  if (!usernames) return toast("Tempel minimal 1 username untuk dicari.", true);
  const mode = document.querySelector('input[name="bulkMode"]:checked')?.value || "exact";
  const r = await api("/api/accounts/bulk-search", { usernames, mode });
  if (!r.ok) return;

  lastBulkResult = r.result;
  document.getElementById("bulkFoundCnt").textContent = lastBulkResult.matchedCount || 0;
  document.getElementById("bulkMissingCnt").textContent = lastBulkResult.notFoundCount || 0;
  document.getElementById("bulkTotalQ").textContent = lastBulkResult.totalQueries || 0;
  document.getElementById("bulkSearchResults").classList.remove("hidden");

  const foundWrap = document.getElementById("bulkFoundWrap");
  if ((lastBulkResult.matchedUsernames || []).length > 0) {
    document.getElementById("bulkFoundBox").value = lastBulkResult.matchedUsernames.join("\n");
    foundWrap.classList.remove("hidden");
  } else {
    foundWrap.classList.add("hidden");
  }

  const missWrap = document.getElementById("bulkMissingWrap");
  if ((lastBulkResult.notFound || []).length > 0) {
    document.getElementById("bulkMissingBox").value = lastBulkResult.notFound.join("\n");
    missWrap.classList.remove("hidden");
  } else {
    missWrap.classList.add("hidden");
  }
  toast(`Bulk Search: ${lastBulkResult.matchedCount} ditemukan, ${lastBulkResult.notFoundCount} tidak ditemukan.`);
}

function applyBulkSearchFilter() {
  if (!lastBulkResult) return;
  bulkMatchIDs = new Set(lastBulkResult.matchedIds || []);
  const pill = document.getElementById("bulkFilterPill");
  pill.textContent = `Bulk Search (${bulkMatchIDs.size} akun) ×`;
  pill.classList.remove("hidden");
  closeModal("modalBulkSearch");
  renderAccountsTable();
}

function selectBulkMatched() {
  if (!lastBulkResult) return;
  (lastBulkResult.matchedIds || []).forEach((id) => selectedIDs.add(id));
  toast(`${(lastBulkResult.matchedIds || []).length} akun hasil pencarian dicentang.`);
  renderAccountsTable();
}

function clearBulkFilter() {
  bulkMatchIDs = null;
  const pill = document.getElementById("bulkFilterPill");
  if (pill) pill.classList.add("hidden");
  renderAccountsTable();
}

function copyBulkFound() {
  const el = document.getElementById("bulkFoundBox");
  el.select();
  navigator.clipboard.writeText(el.value).then(() => toast("Daftar username yang ditemukan disalin."));
}

function copyBulkMissing() {
  const el = document.getElementById("bulkMissingBox");
  el.select();
  navigator.clipboard.writeText(el.value).then(() => toast("Daftar username yang tidak ditemukan disalin."));
}

function copyExportBox() {
  const el = document.getElementById("exportBox");
  el.select();
  navigator.clipboard.writeText(el.value).then(() => toast("Cookie disalin ke clipboard."));
}

async function launchSingle(id) {
  const acc = latestAccounts.find((a) => a.id === id);
  const g = acc && acc.group ? getGroupObj(acc.group) : null;
  const placeId = document.getElementById("placeIdInput").value.trim() || (g && g.defaultPlaceId) || "";
  const jobOrPriv = document.getElementById("jobIdInput").value.trim() || (g && g.defaultJobId) || "";
  if (!placeId) return toast("Isi Place ID game di bar bawah terlebih dahulu!", true);
  const payload = { accountIds: [id], placeId };
  if (jobOrPriv.includes("privateServerLinkCode") || jobOrPriv.includes("linkCode")) {
    payload.privateCode = jobOrPriv;
  } else {
    payload.jobId = jobOrPriv;
  }
  const r = await api("/api/accounts/launch", payload);
  if (r.ok) toast("Meluncurkan akun via Auth-Ticket...");
  pollStatus();
}

async function actionLaunchSelected() {
  const placeId = document.getElementById("placeIdInput").value.trim();
  const jobOrPriv = document.getElementById("jobIdInput").value.trim();
  if (!placeId) return toast("Isi Place ID game di bar bawah terlebih dahulu!", true);

  let ids = Array.from(selectedIDs);
  if (ids.length === 0) {
    ids = getFilteredAccounts().filter((a) => a.status === "active").map((a) => a.id);
  }
  if (ids.length === 0) return toast("Tidak ada akun terpilih / OFFLINE untuk diluncurkan.", true);

  const payload = { accountIds: ids, placeId };
  if (jobOrPriv.includes("privateServerLinkCode") || jobOrPriv.includes("linkCode")) {
    payload.privateCode = jobOrPriv;
  } else {
    payload.jobId = jobOrPriv;
  }
  const r = await api("/api/accounts/launch", payload);
  if (r.ok) toast(`Smart Wave-Launch dimulai untuk ${ids.length} akun!`);
  pollStatus();
}

async function actionCancelDirectWave() {
  await api("/api/accounts/launch-cancel", {});
  toast("Wave-Launch dibatalkan.");
  pollStatus();
}

// Optimizer & System Actions
async function applyPreset(name) {
  const r = await api("/api/optimizer/preset", { name, applyNow: true, updateGlobalXml: true });
  if (r.ok) {
    hydrateConfigForm(r.config);
    toast(`Preset ${name} aktif & diterapkan ke ${r.appliedClients} client!`);
    pollStatus();
  }
}

async function saveConfig(applyNow) {
  const cfg = collectConfigFromForm();
  const r = await api("/api/config", cfg);
  if (!r.ok) return;
  currentConfig = r.config;
  if (applyNow) {
    const ap = await api("/api/optimizer/apply", {});
    if (ap.ok) toast(`Disimpan & diterapkan ke ${ap.count} client.`);
  } else {
    toast("Pengaturan disimpan.");
  }
  pollStatus();
}

async function actionRestoreAll() {
  const r = await api("/api/optimizer/restore", {});
  if (r.ok) toast(`Normal mode dikembalikan ke ${r.count} client.`);
  pollStatus();
}

async function actionTrimRam() {
  const r = await api("/api/optimizer/trim-ram", {});
  if (r.ok) toast(`Trim RAM selesai (${r.count} client, lega ~${(r.savedMB || 0).toFixed(1)} MB).`);
  pollStatus();
}

async function trimPid(pid) {
  const r = await api("/api/optimizer/trim-ram", { pid });
  if (r.ok) toast(`Trim RAM PID ${pid} berhasil.`);
  pollStatus();
}

async function focusPid(pid) { await api("/api/windows/focus", { pid }); }

async function closePid(pid) {
  const r = await api("/api/windows/close", { pid });
  if (r.ok) toast(`PID ${pid} ditutup.`);
  pollStatus();
}

async function actionCloseAll() {
  if (!confirm("Tutup semua proses RobloxPlayerBeta.exe?")) return;
  const r = await api("/api/windows/close", { all: true });
  if (r.ok) toast(`${r.count} proses Roblox ditutup.`);
  pollStatus();
}

async function actionKernelSweep() {
  const r = await api("/api/optimizer/kernel-sweep", { purgeStandby: true });
  if (r.ok) toast(`Kernel Sweep selesai: Deduplikasi ${(r.combinedMB || 0).toFixed(1)} MB.`);
  pollStatus();
}

async function actionCoolMode(enable, maxCpuPct) {
  const r = await api("/api/optimizer/cool-mode", { enable, maxCpuPct });
  if (r.ok) toast(enable ? `Mode Dingin aktif (Max ${maxCpuPct}%).` : "Mode Dingin dimatikan.");
  pollStatus();
}

async function actionWasapiMute(mute) {
  const r = await api("/api/optimizer/wasapi-mute", { mute });
  if (r.ok) toast(mute ? `${r.sessions} sesi Roblox dibisukan.` : `${r.sessions} sesi di-unmute.`);
}

async function actionArrange(mode) {
  const r = await api("/api/windows/arrange", { mode });
  if (r.ok) toast(`Grid ${mode} diterapkan ke ${r.count} jendela.`);
  pollStatus();
}

async function actionToggleGhost() { await actionSetGhost(!ghostActive); }

async function actionSetGhost(enable) {
  const r = await api("/api/windows/ghost", { enable });
  if (r.ok) toast(enable ? `Ghost AFK aktif pada ${r.count} jendela.` : `${r.count} jendela dibangunkan.`);
  pollStatus();
}

async function actionAutoRename() {
  const r = await api("/api/windows/rename", { all: true });
  if (r.ok) toast(`${r.count} jendela diberi label otomatis.`);
  pollStatus();
}

async function actionApplyGlobalGfx(restore) {
  const body = {
    restore,
    fpsCap: parseInt(document.getElementById("gfxFpsCap").value, 10) || 15,
    qualityLevel: parseInt(document.getElementById("gfxQuality").value, 10) || 1,
    muteVolume: document.getElementById("gfxMuteVol").checked,
    graphicsApi: document.getElementById("gfxApi").value,
  };
  const r = await api("/api/graphics/global", body);
  if (r.ok) toast(restore ? "GlobalBasicSettings_13.xml dipulihkan." : "Pengaturan grafik ringan diterapkan.");
  pollStatus();
}

async function actionSmoothPlastic(enable) {
  const r = await api("/api/graphics/smooth-plastic", { enable });
  if (r.ok) toast(enable ? `Smooth Plastic aktif (${r.moved} item).` : `Tekstur asli dipulihkan (${r.moved} item).`);
  pollStatus();
}

async function actionGpuPref(mode) {
  const r = await api("/api/graphics/gpu-preference", { mode });
  if (r.ok) toast(`Preferensi GPU -> ${mode.toUpperCase()} (${r.updated} path).`);
}

async function actionSweepCache() {
  const r = await api("/api/graphics/sweep-cache", {});
  if (r.ok) toast(`Cache dibersihkan: ${r.deleted} file (~${(r.freedMB || 0).toFixed(1)} MB).`);
}

async function toggleMutexQuick() { await actionMutex(!mutexActive); }

async function actionMutex(enable) {
  const r = await api(enable ? "/api/mutex/enable" : "/api/mutex/disable", {});
  if (r.ok) toast(enable ? "Multi-Instance Mutex aktif." : "Multi-Instance Mutex dimatikan.");
  pollStatus();
}

async function actionSetPagefile(restore) {
  const body = {
    restore,
    drive: document.getElementById("pfDrive").value.trim() || "C",
    sizeGB: parseInt(document.getElementById("pfSizeGB").value, 10) || 24,
  };
  const r = await api("/api/system/pagefile", body);
  if (r.ok) toast(restore ? "Pagefile default dipulihkan. Restart PC 1x." : `Pagefile -> ${body.sizeGB} GB di ${body.drive}:\\. Restart PC 1x.`);
  pollStatus();
}

async function actionSaveTelemetryFolder() {
  const folder = document.getElementById("cfgTelemetryFolder").value.trim();
  const r = await api("/api/telemetry/scan-folder", { folder });
  if (r.ok) {
    toast(folder ? `Folder Watcher aktif (${r.hits || 0} entri JSON terbaca).` : "Folder Watcher dimatikan.");
    pollStatus();
  }
}

async function actionResetTelemetry() {
  const r = await api("/api/telemetry/reset", {});
  if (r.ok) {
    toast("Counter sesi rate/jam & avg FPS direset.");
    pollStatus();
  }
}

function copyTeleExample() {
  const el = document.getElementById("teleExampleBox");
  el.select();
  navigator.clipboard.writeText(el.value).then(() => toast("Contoh JSON disalin ke clipboard."));
}

async function sendDemoTelemetry() {
  if (latestAccounts.length === 0) return toast("Tambahkan minimal 1 akun dulu untuk tes preview.", true);
  const acc = latestAccounts[0];
  const r = await api("/api/telemetry", {
    username: acc.username,
    currency: 240027,
    ratePerHour: 159406,
    gained: 214360,
    level: 15,
    levelPct: 26,
    eta: "7m",
    fps: 56,
    avgFps: 59,
    quest: "Quest: Derix",
  });
  if (r.ok) {
    toast(`Preview deskripsi ala Horse Manager diterapkan ke ${acc.username}!`);
    closeModal("modalOptimizer");
    pollStatus();
  }
}

async function actionRestartAdmin() {
  const r = await api("/api/system/restart-admin", {});
  if (r.ok) toast(r.message || "Memulai ulang sebagai Administrator...");
}

// Auto-detect multi-line paste in topbar search box -> open Bulk Search & execute immediately
const singleSearchEl = document.getElementById("searchInput");
if (singleSearchEl) {
  singleSearchEl.addEventListener("paste", (e) => {
    const pasted = (e.clipboardData || window.clipboardData)?.getData("text") || "";
    if (pasted.includes("\n") || pasted.includes("\r")) {
      e.preventDefault();
      singleSearchEl.value = "";
      openBulkSearchModal();
      const bulkBox = document.getElementById("bulkSearchInput");
      if (bulkBox) {
        bulkBox.value = pasted.trim();
        runBulkSearch();
      }
    }
  });
}

pollStatus();
setInterval(pollStatus, 1500);

let currentConfig = null;
let configLoadedOnce = false;
let latestAccounts = [];
let latestGroups = [];
let latestCluster = { mode: "standalone", nodeName: "Lokal", nodes: [] };
let latestBackups = [];
let activeNodeFilter = "__local__"; // "__local__", "__all_nodes__", or remote nodeName
let latestSecurity = { unlocked: false, needsSetup: false, needsMigration: false, legacyCount: 0 };
let latestRemoteAuth = { isLocal: true, remoteAccessEnabled: false, hasPassword: false, authenticated: true, activeSessions: 0 };
let remoteLoginRequired = false;
let selectedIDs = new Set();
let selectedRemoteIDs = new Set();
let statusFilter = "all";
let activeGroupFilter = "__all__"; // "__all__", "__ungrouped__", or exact group name
let bulkMatchIDs = null; // null = off, Set<string> = active bulk search filter
let bulkMatchUsernames = null; // null = off, Set<string> (lowercase) = cross-VPS bulk filter
let lastBulkResult = null;
let groupedView = true;
let collapsedGroups = new Set();
let moveTargetIDs = [];
let editNoteTargetIDs = [];
let replaceCookieTargetID = "";
let tableSortMode = "default";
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

function showRemoteLoginOverlay(show, errMsg = "") {
  remoteLoginRequired = !!show;
  const scr = document.getElementById("remoteLoginScreen");
  if (scr) scr.classList.toggle("hidden", !show);
  const errEl = document.getElementById("remoteLoginError");
  if (errEl) {
    if (errMsg) {
      errEl.textContent = errMsg;
      errEl.classList.remove("hidden");
    } else {
      errEl.classList.add("hidden");
    }
  }
}

async function api(url, body = null) {
  try {
    const opts = body !== null
      ? { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(body) }
      : { method: "GET" };
    const r = await fetch(url, opts);
    const data = await r.json();
    if (r.status === 401 && data.remoteAuthRequired) {
      showRemoteLoginOverlay(true);
      return data;
    }
    if (r.status === 423 || data.locked) {
      updateLockOverlay({ unlocked: false, needsSetup: latestSecurity.needsSetup });
    }
    if (!data.ok && data.error) toast(data.error, true);
    return data;
  } catch (e) {
    if (!remoteLoginRequired) {
      toast("Koneksi ke server lokal terputus: " + e.message, true);
    }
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

// Filters & Sorting
function toggleFilter(st) {
  statusFilter = (statusFilter === st) ? "all" : st;
  ["active", "running", "sleep", "warning", "banned", "dead"].forEach((k) => {
    const el = document.getElementById("kpi-" + k);
    if (el) el.classList.toggle("selected", statusFilter === k);
  });
  const pill = document.getElementById("activeFilterPill");
  if (statusFilter === "all") {
    pill.classList.add("hidden");
  } else {
    const labelMap = { active: "OFFLINE", running: "ONLINE", sleep: "SLEEP", warning: "WARNING", banned: "BANNED (600)", dead: "DEAD" };
    pill.textContent = `Filter: ${labelMap[statusFilter] || statusFilter.toUpperCase()} ×`;
    pill.classList.remove("hidden");
  }
  renderAccountsTable();
}

function setSortMode(mode) {
  tableSortMode = mode || "default";
  const sel = document.getElementById("tableSortSelect");
  if (sel && sel.value !== tableSortMode) {
    if (Array.from(sel.options).some((o) => o.value === tableSortMode)) sel.value = tableSortMode;
    else sel.value = "default";
  }
  const indU = document.getElementById("sortIndUser");
  const indS = document.getElementById("sortIndStatus");
  if (indU) indU.textContent = tableSortMode === "username_asc" ? "▲" : (tableSortMode === "username_desc" ? "▼" : "");
  if (indS) indS.textContent = tableSortMode === "status_asc" ? "▲" : "";
  renderAccountsTable();
}

function cycleSort(col) {
  if (col === "username") {
    if (tableSortMode === "username_asc") setSortMode("username_desc");
    else if (tableSortMode === "username_desc") setSortMode("default");
    else setSortMode("username_asc");
  } else if (col === "status") {
    setSortMode(tableSortMode === "status_asc" ? "default" : "status_asc");
  }
}

function sortAccountsList(list) {
  if (!tableSortMode || tableSortMode === "default") return list;
  const copy = list.slice();
  const statusRank = { banned: 0, warning: 1, running: 2, sleep: 3, active: 4, dead: 5 };
  copy.sort((a, b) => {
    switch (tableSortMode) {
      case "username_asc":
        return String(a.username || "").localeCompare(String(b.username || ""), undefined, { sensitivity: "base" });
      case "username_desc":
        return String(b.username || "").localeCompare(String(a.username || ""), undefined, { sensitivity: "base" });
      case "status_asc": {
        const ra = statusRank[a.status] ?? 9;
        const rb = statusRank[b.status] ?? 9;
        if (ra !== rb) return ra - rb;
        return String(a.username || "").localeCompare(String(b.username || ""), undefined, { sensitivity: "base" });
      }
      case "ram_desc":
        return (b.workingMB || 0) - (a.workingMB || 0);
      case "uptime_desc":
        return (b.uptimeSec || 0) - (a.uptimeSec || 0);
      case "rate_desc":
        return ((b.telemetry && b.telemetry.ratePerHour) || 0) - ((a.telemetry && a.telemetry.ratePerHour) || 0);
      default:
        return 0;
    }
  });
  return copy;
}

function clearSingleSearch() {
  document.getElementById("searchInput").value = "";
  renderAccountsTable();
}

function updateDynamicKPIs() {
  const src = getSourceAccountsForActiveNode();
  let active = 0, running = 0, sleep = 0, warning = 0, banned = 0, dead = 0;
  src.forEach((a) => {
    switch (a.status) {
      case "running": running++; break;
      case "sleep": sleep++; break;
      case "warning": warning++; break;
      case "banned": banned++; break;
      case "dead": dead++; break;
      default: active++; break;
    }
  });
  document.getElementById("cntActive").textContent = active;
  document.getElementById("cntRunning").textContent = running;
  document.getElementById("cntSleep").textContent = sleep;
  document.getElementById("cntWarning").textContent = warning;
  const elBan = document.getElementById("cntBanned");
  if (elBan) elBan.textContent = banned;
  document.getElementById("cntDead").textContent = dead;
  document.getElementById("cntTotal").textContent = src.length;
}

function updateRemoteSelectionCount() {
  const el = document.getElementById("remoteSelCnt");
  if (el) el.textContent = selectedRemoteIDs.size;
}

function updateSelectionBar() {
  const isRemoteSingle = activeNodeFilter !== "__local__" && activeNodeFilter !== "__all_nodes__";
  const cnt = isRemoteSingle ? selectedRemoteIDs.size : selectedIDs.size;
  const elCnt = document.getElementById("cntSelected");
  if (elCnt) elCnt.textContent = cnt;
  const bar = document.getElementById("bulkSelectionBar");
  const barCnt = document.getElementById("selBarCount");
  if (barCnt) barCnt.textContent = selectedIDs.size;
  if (bar) {
    bar.classList.toggle("hidden", selectedIDs.size === 0 || activeNodeFilter !== "__local__");
  }
  updateRemoteSelectionCount();
}

function clearAllSelections() {
  selectedIDs.clear();
  selectedRemoteIDs.clear();
  const cbAll = document.getElementById("cbSelectAll");
  if (cbAll) cbAll.checked = false;
  updateSelectionBar();
  renderAccountsTable();
}

function toggleSelectAll(checked) {
  const isRemoteSingle = activeNodeFilter !== "__local__" && activeNodeFilter !== "__all_nodes__";
  if (isRemoteSingle) {
    const visible = getFilteredAccounts().filter((a) => a._remoteNode === activeNodeFilter);
    if (checked) visible.forEach((a) => selectedRemoteIDs.add(a.id));
    else visible.forEach((a) => selectedRemoteIDs.delete(a.id));
  } else {
    const visible = getFilteredAccounts().filter((a) => !a._remoteNode);
    if (checked) visible.forEach((a) => selectedIDs.add(a.id));
    else visible.forEach((a) => selectedIDs.delete(a.id));
  }
  updateSelectionBar();
  renderAccountsTable();
}

function toggleRowSelect(id, checked) {
  if (checked) selectedIDs.add(id);
  else selectedIDs.delete(id);
  updateSelectionBar();
}

function toggleRemoteRowSelect(id, checked) {
  if (checked) selectedRemoteIDs.add(id);
  else selectedRemoteIDs.delete(id);
  updateSelectionBar();
}

function getSourceAccountsForActiveNode() {
  const nodes = (latestCluster && latestCluster.nodes) || [];
  if (activeNodeFilter === "__local__") {
    return latestAccounts;
  }
  if (activeNodeFilter === "__all_nodes__") {
    const merged = latestAccounts.map((a) => Object.assign({}, a, { _nodeLabel: latestCluster.nodeName || "Lokal" }));
    nodes.forEach((n) => {
      (n.accounts || []).forEach((ra) => {
        merged.push(Object.assign({}, ra, { _remoteNode: n.nodeName, _nodeOnline: n.online, _nodeLabel: n.nodeName }));
      });
    });
    return merged;
  }
  const target = nodes.find((n) => n.nodeName === activeNodeFilter);
  if (!target) return [];
  return (target.accounts || []).map((ra) => Object.assign({}, ra, { _remoteNode: target.nodeName, _nodeOnline: target.online, _nodeLabel: target.nodeName }));
}

function getFilteredAccounts() {
  const q = (document.getElementById("searchInput").value || "").trim().toLowerCase();
  const src = getSourceAccountsForActiveNode();
  return src.filter((a) => {
    if (bulkMatchIDs !== null) {
      const unameLow = String(a.username || "").toLowerCase();
      if (a._remoteNode) {
        if (!bulkMatchUsernames || !bulkMatchUsernames.has(unameLow)) return false;
      } else if (!bulkMatchIDs.has(a.id) && !(bulkMatchUsernames && bulkMatchUsernames.has(unameLow))) {
        return false;
      }
    }
    if (activeNodeFilter === "__local__") {
      if (activeGroupFilter === "__ungrouped__") {
        if (a.group) return false;
      } else if (activeGroupFilter !== "__all__") {
        if (String(a.group || "").toLowerCase() !== activeGroupFilter.toLowerCase()) return false;
      }
    }
    if (statusFilter !== "all" && a.status !== statusFilter) return false;
    if (q) {
      const tq = a.telemetry || {};
      const hay = `${a.username} ${a.displayName || ""} ${a.note || ""} ${a.group || ""} ${a.userId || ""} ${a.pid || ""} ${a._nodeLabel || ""} ${tq.gameName || ""} ${tq.lastLocation || ""} ${tq.logError || ""} ${tq.logErrorCode || ""} ${tq.logErrorReason || ""}`.toLowerCase();
      if (!hay.includes(q)) return false;
    }
    return true;
  });
}

function fmtNum(v) {
  return Math.round(Number(v) || 0).toLocaleString("en-US");
}

function buildAccountRowHTML(a, idx, showGroupTag) {
  const isRemote = !!a._remoteNode;
  const canRemoteCheck = isRemote && activeNodeFilter !== "__all_nodes__";
  const isSel = isRemote ? (canRemoteCheck && selectedRemoteIDs.has(a.id)) : selectedIDs.has(a.id);
  let stClass = "st-" + (a.status || "active");
  if (a.statusLabel === "OFFLINE") stClass = "st-offline";
  else if (a.statusLabel === "ONLINE WEB") stClass = "st-web";
  const stIcon = a.status === "banned"
    ? "🚫 "
    : (a.status === "warning" ? "⚠ " : (a.statusLabel === "OFFLINE" ? "○ " : (a.status === "running" ? "● " : "")));
  const t = a.telemetry || null;

  const parts = [];
  if (t) {
    const gameTitle = t.gameName || (t.lastLocation && t.lastLocation.toLowerCase() !== "playing" && t.lastLocation.toLowerCase() !== "website" ? t.lastLocation : "");
    if (gameTitle) {
      parts.push(`<span class="d-item d-game">🎮 ${escapeHtml(gameTitle)}</span>`);
    } else if (t.placeId && (a.pid || t.presenceType === 2 || t.logError)) {
      parts.push(`<span class="d-item d-game">🎮 Place ${escapeHtml(t.placeId)}</span>`);
    }
    if (t.logError) {
      const reasonTxt = t.logErrorReason ? ` — ${escapeHtml(t.logErrorReason)}` : "";
      if (t.logErrorKind === "banned") {
        parts.push(`<span class="d-item d-ban">🚫 ${escapeHtml(t.logError)}${reasonTxt}</span>`);
      } else {
        parts.push(`<span class="d-item d-err">⚠ ${escapeHtml(t.logError)}${reasonTxt}</span>`);
      }
    }
    if (t.description) {
      parts.push(`<span class="d-item d-white">${escapeHtml(t.description)}</span>`);
    }
    if (t.hasCurrency) {
      const curLbl = t.currencyLabel ? ` ${escapeHtml(t.currencyLabel)}` : "";
      parts.push(`<span class="d-item d-gold">💰 ${fmtNum(t.currency)}${curLbl}</span>`);
      const gVal = Number(t.gained || 0);
      const rVal = Number(t.ratePerHour || 0);
      if (rVal > 0 || gVal !== 0) {
        const gainSign = gVal >= 0 ? "+" : "";
        const gainTxt = gVal !== 0 ? ` <span class="d-green">(${gainSign}${fmtNum(gVal)})</span>` : "";
        parts.push(`<span class="d-item d-gold">💰 ${fmtNum(rVal)}/h${gainTxt}</span>`);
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
    if (t.expPerHour > 0) {
      parts.push(`<span class="d-item d-green">📈 ${fmtNum(t.expPerHour)} EXP/h</span>`);
    }
    if (t.questsDone > 0) {
      parts.push(`<span class="d-item d-muted">✓ ${t.questsDone} Q</span>`);
    }
    if (t.fps > 0) {
      const avgTxt = t.avgFps > 0 ? ` <span class="d-muted">(avg ${Math.round(t.avgFps)})</span>` : "";
      const fpsCls = t.fps >= 30 ? "d-green" : "d-gold";
      parts.push(`<span class="d-item ${fpsCls}">⚡ ${Math.round(t.fps)}${avgTxt}</span>`);
    }
    if (t.boostTickets) {
      parts.push(`<span class="d-item d-cyan">🎟 ${escapeHtml(t.boostTickets)}</span>`);
    }
    if (t.activity) {
      parts.push(`<span class="d-item d-white">💬 ${escapeHtml(t.activity)}</span>`);
    } else if (t.quest) {
      parts.push(`<span class="d-item d-purple">🎯 ${escapeHtml(t.quest)}</span>`);
    }
  }
  if (a.note) {
    parts.push(`<span class="d-item d-muted">✉ ${escapeHtml(a.note)}</span>`);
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

  const nodeTag = (activeNodeFilter === "__all_nodes__" && a._nodeLabel)
    ? `<span class="grp-tag" style="border-color:${isRemote ? "#34d39955" : "#818cf855"}">${isRemote ? "🌐" : "🖥"} ${escapeHtml(a._nodeLabel)}</span>`
    : "";
  const grpBadge = (showGroupTag && a.group)
    ? `<span class="grp-tag" style="border-color:${escapeHtml(getGroupColor(a.group))}55"><span class="grp-dot" style="width:6px;height:6px;background:${escapeHtml(getGroupColor(a.group))}"></span>${escapeHtml(a.group)}</span>`
    : "";

  let actions = "";
  if (isRemote) {
    actions = a.pid
      ? `<button class="btn-xs danger" onclick="remoteClosePid('${escapeJs(a._remoteNode)}', ${a.pid})">Remote Tutup</button>`
      : `<button class="btn-xs play" onclick="remoteLaunchAccount('${escapeJs(a._remoteNode)}', '${escapeJs(a.id)}')">Remote Launch</button>`;
  } else {
    const showLogBtn = !!(a.pid || a.status === "banned" || a.status === "warning");
    const logBtn = showLogBtn
      ? `<button class="btn-xs" onclick="openRobloxLogModal('${a.id}', ${a.pid || 0}, '${escapeJs(a.username)}')" title="Lihat log Roblox terbaru (sanitized, tanpa cookie)">Log</button>`
      : "";
    actions = a.pid
      ? `
        <button class="btn-xs" onclick="focusPid(${a.pid})">Fokus</button>
        <button class="btn-xs" onclick="trimPid(${a.pid})">Trim</button>
        ${logBtn}
        <button class="btn-xs" onclick="openMoveGroupModal(['${a.id}'])">Grup</button>
        <button class="btn-xs danger" onclick="closePid(${a.pid})">Tutup</button>
      `
      : `
        <button class="btn-xs play" onclick="launchSingle('${a.id}')">Launch</button>
        ${logBtn}
        <button class="btn-xs" onclick="openMoveGroupModal(['${a.id}'])">Grup</button>
        <button class="btn-xs" onclick="openEditNoteModal('${a.id}', '${escapeJs(a.note || "")}')">Note</button>
        <button class="btn-xs" onclick="openReplaceCookieModal('${a.id}', '${escapeJs(a.username)}')" title="Ganti cookie tanpa hapus Note & Grup">Cookie</button>
        <button class="btn-xs" onclick="checkSingle('${a.id}')">Cek</button>
      `;
  }

  const cbHtml = isRemote
    ? (canRemoteCheck
        ? `<input type="checkbox" ${isSel ? "checked" : ""} onchange="toggleRemoteRowSelect('${escapeJs(a.id)}', this.checked)" />`
        : `<span title="Remote VPS">🌐</span>`)
    : `<input type="checkbox" ${isSel ? "checked" : ""} onchange="toggleRowSelect('${a.id}', this.checked)" />`;

  const srcVal = a.launchSource || (a.statusLabel === "IN-GAME (EXT)" ? "Volt" : (a.pid ? "HLM" : ""));
  const srcBadge = srcVal === "Volt"
    ? `<span class="src-badge src-volt" title="Diluncurkan via Volt / External">⚡ Volt</span>`
    : (srcVal === "HLM" ? `<span class="src-badge src-hlm" title="Diluncurkan via HLMANAGER">🚀 HLM</span>` : "");

  return `<tr class="${isSel ? "row-selected" : ""}">
    <td class="col-cb">${cbHtml}</td>
    <td class="col-num">${idx}</td>
    <td class="col-user" title="${escapeHtml(a.displayName || a.username)}">${escapeHtml(a.username)}${nodeTag}${grpBadge}</td>
    <td class="col-status"><span class="st-badge ${stClass}">${stIcon}${escapeHtml(a.statusLabel || a.status.toUpperCase())}</span></td>
    <td class="col-desc"><div class="desc-line">${parts.join("")}</div></td>
    <td class="col-act"><div class="row-actions">${srcBadge}${actions}</div></td>
  </tr>`;
}

function renderAccountsTable() {
  const rows = sortAccountsList(getFilteredAccounts());
  updateSelectionBar();
  const tbody = document.getElementById("accountsBody");

  if (rows.length === 0) {
    tbody.innerHTML = `<tr><td colspan="6" class="empty-cell">${
      latestAccounts.length === 0 && activeNodeFilter === "__local__"
        ? 'Belum ada akun tersimpan. Klik <b>+ Add Account</b> di kiri bawah untuk memasukkan cookie <code>.ROBLOSECURITY</code>.'
        : 'Tidak ada akun yang cocok dengan filter / grup / mesin saat ini.'
    }</td></tr>`;
    return;
  }

  // Collapsible Grouped View when viewing Local "All" and at least 1 group exists
  const useSections = activeNodeFilter === "__local__" && groupedView && activeGroupFilter === "__all__" && latestGroups.length > 0;
  if (!useSections) {
    tbody.innerHTML = rows.map((a, i) => buildAccountRowHTML(a, i + 1, activeGroupFilter === "__all__" || activeNodeFilter !== "__local__")).join("");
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
  const alCb = document.getElementById("cfgAutoRecycleLeak");
  if (alCb) alCb.checked = !!cfg.autoRecycleOnLeak;
  document.getElementById("placeIdInput").value = cfg.defaultPlaceId || "";
  document.getElementById("jobIdInput").value = cfg.defaultJobId || "";
  const tf = document.getElementById("cfgTelemetryFolder");
  if (tf) tf.value = cfg.telemetryFolder || "";
  const tp = document.getElementById("cfgTelemetryProfile");
  if (tp) tp.value = cfg.telemetryProfile || "auto";
  const tk = document.getElementById("luaCurrencyKey");
  if (tk) tk.value = cfg.telemetryCurrencyKey || "";
  const ar3d = document.getElementById("cfgAutoRender3dOff");
  if (ar3d) ar3d.checked = !!cfg.autoRender3dOff;

  // Cluster, Remote Access, Channel, Compatibility & Webhook fields
  const cm = document.getElementById("cfgClusterMode");
  if (cm) {
    cm.value = cfg.clusterMode || "standalone";
    toggleClusterModeFields();
  }
  const cn = document.getElementById("cfgClusterNodeName");
  if (cn) cn.value = cfg.clusterNodeName || "";
  const cb = document.getElementById("cfgClusterBindAddr");
  if (cb) cb.value = cfg.clusterBindAddr || "127.0.0.1";
  const rp = document.getElementById("cfgRemotePort");
  if (rp) rp.value = cfg.remotePort || 17965;
  const ctls = document.getElementById("cfgClusterTls");
  if (ctls) ctls.checked = cfg.clusterTlsEnabled !== false;
  const chmac = document.getElementById("cfgClusterStrictHmac");
  if (chmac) chmac.checked = cfg.clusterStrictHmac !== false;
  const cu = document.getElementById("cfgClusterHubUrl");
  if (cu) cu.value = cfg.clusterHubUrl || "";
  const cfu = document.getElementById("cfgClusterFallbackUrl");
  if (cfu) cfu.value = cfg.clusterFallbackHubUrl || "";
  const cpin = document.getElementById("cfgClusterHubPin");
  if (cpin) cpin.value = cfg.clusterHubCertSha256 || "";
  const cs = document.getElementById("cfgClusterSecret");
  if (cs && cfg.clusterSecret) cs.value = cfg.clusterSecret;
  const remEn = document.getElementById("cfgRemoteEnabled");
  if (remEn) remEn.checked = !!cfg.remoteAccessEnabled;
  const uCh = document.getElementById("cfgUpdateChannel");
  if (uCh) uCh.value = cfg.updateChannel === "beta" ? "beta" : "stable";
  const acu = document.getElementById("cfgAutoCheckUpdate");
  if (acu) acu.checked = cfg.autoCheckUpdate !== false;
  const aau = document.getElementById("cfgAutoApplyUpdate");
  if (aau) aau.checked = !!cfg.autoApplyUpdate;
  const acc = document.getElementById("cfgAutoCleanCacheHours");
  if (acc) acc.value = String(cfg.autoCleanCacheHours || 0);
  const rmux = document.getElementById("cfgRobloxMutexName");
  if (rmux) rmux.value = cfg.robloxMutexName || "ROBLOX_singletonEvent";
  const rwin = document.getElementById("cfgRobloxWindowPrefixes");
  if (rwin) rwin.value = cfg.robloxWindowPrefixes || "";
  const rexe = document.getElementById("cfgRobloxExePath");
  if (rexe) rexe.value = cfg.robloxExePath || "";
  const sgrace = document.getElementById("cfgStartupGraceSec");
  if (sgrace) sgrace.value = cfg.startupGraceSec || 25;
  const ecomp = document.getElementById("cfgExecutorCompanion");
  if (ecomp) ecomp.checked = !!cfg.executorCompanionMode;
  const hmux = document.getElementById("cfgHoldMutexOnStartup");
  if (hmux) hmux.checked = cfg.holdMutexOnStartup !== false && !cfg.executorCompanionMode;
  const swd = document.getElementById("cfgStuckWatchdog");
  if (swd) swd.checked = !!cfg.stuckWatchdogEnabled;
  const acb = document.getElementById("cfgAutoCloseBanned");
  if (acb) acb.checked = !!cfg.autoCloseBannedEnabled;
  const sfps = document.getElementById("cfgStuckFpsZeroMin");
  if (sfps) sfps.value = cfg.stuckFpsZeroMin || 5;
  const schk = document.getElementById("cfgScheduledCheckHours");
  if (schk) schk.value = cfg.scheduledCheckHours || 0;
  const srec = document.getElementById("cfgScheduledRecycleMinutes");
  if (srec) srec.value = cfg.scheduledRecycleMinutes || ((cfg.scheduledRecycleHours || 0) * 60) || 0;
  const rmode = document.getElementById("cfgRelaunchDelayMode");
  if (rmode) rmode.value = cfg.relaunchDelayMode === "fixed" ? "fixed" : "random";
  const rmin = document.getElementById("cfgRelaunchDelayMinSec");
  if (rmin) rmin.value = cfg.relaunchDelayMinSec || 10;
  const rmax = document.getElementById("cfgRelaunchDelayMaxSec");
  if (rmax) rmax.value = cfg.relaunchDelayMaxSec || 30;

  const dwUrl = document.getElementById("cfgDiscordWebhook");
  if (dwUrl) dwUrl.value = cfg.discordWebhookUrl || "";
  const tgTok = document.getElementById("cfgTgToken");
  if (tgTok) tgTok.value = cfg.telegramBotToken || "";
  const tgChat = document.getElementById("cfgTgChatId");
  if (tgChat) tgChat.value = cfg.telegramChatId || "";
  const nd = document.getElementById("cfgNotifyDead");
  if (nd) nd.checked = cfg.notifyOnDeadCookie !== false;
  const ndisc = document.getElementById("cfgNotifyDisconnect");
  if (ndisc) ndisc.checked = !!cfg.notifyOnDisconnect;
  const nhr = document.getElementById("cfgNotifyHighRam");
  if (nhr) nhr.checked = !!cfg.notifyOnHighRam;
  const nn = document.getElementById("cfgNotifyNodeOff");
  if (nn) nn.checked = cfg.notifyOnNodeOffline !== false;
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
  const sgrace = document.getElementById("cfgStartupGraceSec");
  if (sgrace) c.startupGraceSec = Math.max(10, Math.min(120, parseInt(sgrace.value, 10) || 25));
  const rexe = document.getElementById("cfgRobloxExePath");
  if (rexe) c.robloxExePath = rexe.value.trim();
  const ecomp = document.getElementById("cfgExecutorCompanion");
  if (ecomp) c.executorCompanionMode = !!ecomp.checked;
  const hmux = document.getElementById("cfgHoldMutexOnStartup");
  if (hmux) c.holdMutexOnStartup = !c.executorCompanionMode && !!hmux.checked;
  const arCb = document.getElementById("cfgAutoRejoin");
  if (arCb) c.autoRejoinEnabled = !c.executorCompanionMode && !!arCb.checked;
  const alCb = document.getElementById("cfgAutoRecycleLeak");
  if (alCb) c.autoRecycleOnLeak = !!alCb.checked;
  const swd = document.getElementById("cfgStuckWatchdog");
  if (swd) c.stuckWatchdogEnabled = !c.executorCompanionMode && !!swd.checked;
  const acb = document.getElementById("cfgAutoCloseBanned");
  if (acb) c.autoCloseBannedEnabled = !!acb.checked;
  const sfps = document.getElementById("cfgStuckFpsZeroMin");
  if (sfps) c.stuckFpsZeroMin = Math.max(2, Math.min(60, parseInt(sfps.value, 10) || 5));
  const schk = document.getElementById("cfgScheduledCheckHours");
  if (schk) c.scheduledCheckHours = Math.max(0, Math.min(168, parseInt(schk.value, 10) || 0));
  const srec = document.getElementById("cfgScheduledRecycleMinutes");
  if (srec) {
    c.scheduledRecycleMinutes = Math.max(0, Math.min(10080, parseInt(srec.value, 10) || 0));
    c.scheduledRecycleHours = 0;
  }
  const acc = document.getElementById("cfgAutoCleanCacheHours");
  if (acc) c.autoCleanCacheHours = Math.max(0, Math.min(168, parseInt(acc.value, 10) || 0));
  const acu = document.getElementById("cfgAutoCheckUpdate");
  if (acu) c.autoCheckUpdate = !!acu.checked;
  const aau = document.getElementById("cfgAutoApplyUpdate");
  if (aau) c.autoApplyUpdate = !!aau.checked;
  const rmode = document.getElementById("cfgRelaunchDelayMode");
  if (rmode) c.relaunchDelayMode = rmode.value === "fixed" ? "fixed" : "random";
  const rmin = document.getElementById("cfgRelaunchDelayMinSec");
  if (rmin) c.relaunchDelayMinSec = Math.max(3, Math.min(300, parseInt(rmin.value, 10) || 10));
  const rmax = document.getElementById("cfgRelaunchDelayMaxSec");
  if (rmax) c.relaunchDelayMaxSec = Math.max(c.relaunchDelayMinSec || 10, Math.min(300, parseInt(rmax.value, 10) || 30));
  const rmux = document.getElementById("cfgRobloxMutexName");
  if (rmux) c.robloxMutexName = rmux.value.trim() || "ROBLOX_singletonEvent";
  const rwin = document.getElementById("cfgRobloxWindowPrefixes");
  if (rwin) c.robloxWindowPrefixes = rwin.value.trim();
  c.defaultPlaceId = document.getElementById("placeIdInput").value.trim();
  c.defaultJobId = document.getElementById("jobIdInput").value.trim();
  const tf = document.getElementById("cfgTelemetryFolder");
  if (tf) c.telemetryFolder = tf.value.trim();
  const ar3d = document.getElementById("cfgAutoRender3dOff");
  if (ar3d) c.autoRender3dOff = !!ar3d.checked;
  return c;
}

let latestUpdateInfo = null;
function renderUpdateNotifyBanner(info) {
  latestUpdateInfo = info || null;
  const bar = document.getElementById("updateNotifyBanner");
  if (!bar) return;
  const dismissed = sessionStorage.getItem("hlm_dismissed_update_ver") || "";
  if (!info || !info.available || !info.latestVersion || dismissed === info.latestVersion) {
    bar.classList.add("hidden");
    return;
  }
  const msgEl = document.getElementById("unbMessage");
  const linkEl = document.getElementById("unbLinkRelease");
  const btnEl = document.getElementById("unbBtnApply");
  if (msgEl) {
    msgEl.innerHTML = info.autoApplying
      ? `Sedang menerapkan update otomatis <b>HLMANAGER v${escapeHtml(info.latestVersion)}</b>...`
      : `Update terbaru <b>HLMANAGER v${escapeHtml(info.latestVersion)}</b> tersedia (saat ini v${escapeHtml(info.currentVersion || "")}) — tolong update untuk perbaikan &amp; fitur terbaru.`;
  }
  if (linkEl) {
    linkEl.href = info.releaseUrl || "https://github.com/pernanplanc08/HLMANAGER/releases/latest";
  }
  if (btnEl) {
    btnEl.disabled = !!info.autoApplying;
    btnEl.classList.toggle("hidden", info.canAutoDownload === false);
  }
  bar.classList.remove("hidden");
}

function dismissUpdateBanner() {
  if (latestUpdateInfo && latestUpdateInfo.latestVersion) {
    sessionStorage.setItem("hlm_dismissed_update_ver", latestUpdateInfo.latestVersion);
  }
  const bar = document.getElementById("updateNotifyBanner");
  if (bar) bar.classList.add("hidden");
}

async function pollStatus() {
  const data = await api("/api/status");
  if (!data.ok) return;

  showRemoteLoginOverlay(false);
  if (data.remoteAuth) {
    latestRemoteAuth = data.remoteAuth;
    renderRemoteAuthStatus();
  }

  if (data.security) {
    updateLockOverlay(data.security);
  }

  const sys = data.system || {};
  const mem = sys.memory || {};
  const mx = data.mutex || {};
  const gfx = data.graphics || {};
  const dw = data.directWave || {};
  const ck = data.cookieCheck || {};
  const tele = data.telemetry || {};

  // Rate limit pill
  const rlBadge = document.getElementById("badgeRateLimit");
  if (rlBadge) {
    const rl = tele.rateLimit || {};
    if (rl.limited) {
      rlBadge.textContent = `⏳ Roblox Cooldown (${rl.remainingSec || 0}d)`;
      rlBadge.classList.remove("hidden");
    } else {
      rlBadge.classList.add("hidden");
    }
  }

  if (data.appVersion) {
    const vEl = document.getElementById("lblAppVersion");
    if (vEl) vEl.textContent = "v" + data.appVersion;
    const bvEl = document.getElementById("lblBrandVersion");
    if (bvEl) bvEl.textContent = data.appVersion;
    const expectedTitle = "HLMANAGER Local — v" + data.appVersion;
    if (document.title !== expectedTitle) document.title = expectedTitle;
  }
  if (data.updateInfo) {
    renderUpdateNotifyBanner(data.updateInfo);
  }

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

  // Rolling Backups list
  latestBackups = data.backups || [];
  renderBackupSnapshots();

  // Multi-VPS Cluster live state
  latestCluster = data.cluster || { mode: "standalone", nodeName: "Lokal", nodes: [] };
  renderClusterIndicators();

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
    ? (mx.conflict ? `Aktif (Shared): ${mx.conflictReason}` : "Aktif — HLMANAGER memegang ROBLOX_singletonEvent & ROBLOX_singletonMutex.")
    : "Nonaktif — otomatis dinyalakan saat kamu klik Launch banyak akun.";
  const pfList = (gfx.pagefileConfig || []).join(", ") || "Otomatis";
  document.getElementById("pagefileDetail").textContent =
    `Pagefile aktif: ${((mem.pagefileSizeMB || 0) / 1024).toFixed(1)} GB | Registry: ${pfList}`;

  // Accounts & Groups
  latestGroups = data.groups || [];
  latestAccounts = data.accounts || [];
  if (activeGroupFilter !== "__all__" && activeGroupFilter !== "__ungrouped__") {
    if (!getGroupObj(activeGroupFilter)) {
      activeGroupFilter = "__all__";
    }
  }
  const aliveIds = new Set(latestAccounts.map((a) => a.id));
  for (const id of Array.from(selectedIDs)) {
    if (!aliveIds.has(id)) selectedIDs.delete(id);
  }
  if (activeNodeFilter !== "__local__" && activeNodeFilter !== "__all_nodes__") {
    const rNode = (latestCluster.nodes || []).find((n) => n.nodeName === activeNodeFilter);
    const rAlive = new Set(((rNode && rNode.accounts) || []).map((a) => a.id));
    for (const id of Array.from(selectedRemoteIDs)) {
      if (!rAlive.has(id)) selectedRemoteIDs.delete(id);
    }
  }
  renderNodeStrip();
  updateDynamicKPIs();
  renderGroupBar();
  renderAccountsTable();
  const rLogModal = document.getElementById("modalRemoteLogs");
  if (rLogModal && !rLogModal.classList.contains("hidden")) {
    renderRemoteLogsContent();
  }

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

function editNote(id, curNote) {
  openEditNoteModal(id, curNote);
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

// Bulk Username Search v2 Handlers
function openBulkSearchModal() {
  openModal("modalBulkSearch");
  updateBulkQueryCounter();
  setTimeout(() => document.getElementById("bulkSearchInput").focus(), 50);
}

function updateBulkQueryCounter() {
  const el = document.getElementById("bulkSearchInput");
  const badge = document.getElementById("bulkQueryCounter");
  if (!el || !badge) return;
  const tokens = (el.value || "").split(/[\r\n,;\t ]+/).map((t) => t.trim().replace(/^["']|["']$/g, "").split(":")[0].trim()).filter(Boolean);
  const uniq = new Set(tokens.map((t) => t.toLowerCase()));
  badge.textContent = `${uniq.size} username unik`;
  badge.className = uniq.size > 0 ? "mini-pill ok" : "mini-pill muted";
}

async function pasteToBulkSearch() {
  try {
    const txt = await navigator.clipboard.readText();
    if (!txt) return toast("Clipboard kosong.", true);
    const box = document.getElementById("bulkSearchInput");
    box.value = txt.trim();
    updateBulkQueryCounter();
    toast("Daftar username ditempel dari clipboard.");
  } catch (e) {
    toast("Tekan Ctrl+V langsung di kotak teks.", true);
  }
}

function clearBulkSearchInput() {
  const box = document.getElementById("bulkSearchInput");
  if (box) box.value = "";
  updateBulkQueryCounter();
  document.getElementById("bulkSearchResults")?.classList.add("hidden");
}

function syncBulkFilterUI() {
  const active = bulkMatchIDs !== null;
  const count = (lastBulkResult && lastBulkResult._totalMatchedAll) != null
    ? lastBulkResult._totalMatchedAll
    : (active ? bulkMatchIDs.size : 0);
  const totalQ = (lastBulkResult && lastBulkResult.totalQueries) || count;
  const missCnt = (lastBulkResult && lastBulkResult._notFoundAllCount != null)
    ? lastBulkResult._notFoundAllCount
    : ((lastBulkResult && lastBulkResult.notFoundCount) || 0);
  const breakdown = (lastBulkResult && lastBulkResult._statusSummary) || "";

  // 1) Topbar Bulk Search button + quick clear X
  const topBtn = document.getElementById("btnTopBulkSearch");
  const topClr = document.getElementById("btnTopBulkClear");
  if (topBtn) {
    topBtn.classList.toggle("bulk-active", active);
    topBtn.textContent = active ? `🔎 Bulk (${count})` : "Bulk Search";
  }
  if (topClr) {
    topClr.classList.toggle("hidden", !active);
  }

  // 2) Sticky Bulk Active Banner right above the table
  const banner = document.getElementById("bulkActiveBanner");
  const detail = document.getElementById("bulkBannerDetail");
  const btnMiss = document.getElementById("btnBannerCopyMissing");
  if (banner) {
    banner.classList.toggle("hidden", !active);
  }
  if (detail && active) {
    const bdPart = breakdown ? ` [${breakdown}]` : "";
    detail.textContent = `— Menampilkan ${count} dari ${totalQ} dicari${bdPart}${missCnt > 0 ? ` • ${missCnt} tidak ditemukan` : " • semua ketemu!"}`;
  }
  if (btnMiss) {
    btnMiss.classList.toggle("hidden", !(active && missCnt > 0));
  }

  // 3) Header pill
  const pill = document.getElementById("bulkFilterPill");
  if (pill) {
    if (active) {
      pill.textContent = `Bulk Search (${count} akun) ×`;
      pill.classList.remove("hidden");
    } else {
      pill.classList.add("hidden");
    }
  }
}

async function runBulkSearch(autoApply = false) {
  const usernames = document.getElementById("bulkSearchInput").value.trim();
  if (!usernames) return toast("Tempel minimal 1 username untuk dicari.", true);
  const mode = document.querySelector('input[name="bulkMode"]:checked')?.value || "exact";
  const r = await api("/api/accounts/bulk-search", { usernames, mode });
  if (!r.ok) return;

  lastBulkResult = r.result;

  // Parse unique query tokens identically to backend to also match remote VPS accounts
  const rawTokens = usernames.split(/[\r\n,;\t ]+/).map((t) => t.trim().replace(/^["']|["']$/g, "").split(":")[0].trim()).filter(Boolean);
  const queryList = [];
  const seenQ = new Set();
  rawTokens.forEach((tok) => {
    const low = tok.toLowerCase();
    if (!seenQ.has(low)) {
      seenQ.add(low);
      queryList.push(tok);
    }
  });

  const accById = new Map(latestAccounts.map((a) => [a.id, a]));
  const matchedEntries = [];
  const matchedUsernamesAll = new Set();
  const matchedQuerySet = new Set();

  (lastBulkResult.matchedIds || []).forEach((id) => {
    const a = accById.get(id);
    if (!a) return;
    matchedEntries.push({ acc: a, nodeLabel: latestCluster.nodeName || "Lokal", isRemote: false });
    matchedUsernamesAll.add(String(a.username || "").toLowerCase());
  });

  // Also scan connected remote VPS nodes (Cross-VPS Bulk Search!)
  const remoteNodes = (latestCluster && latestCluster.nodes) || [];
  remoteNodes.forEach((node) => {
    (node.accounts || []).forEach((ra) => {
      const uLow = String(ra.username || "").toLowerCase();
      const dLow = String(ra.displayName || "").toLowerCase();
      const hit = queryList.some((q) => {
        const ql = q.toLowerCase();
        return mode === "contains" ? (uLow.includes(ql) || dLow.includes(ql)) : (uLow === ql || dLow === ql);
      });
      if (hit) {
        matchedEntries.push({ acc: ra, nodeLabel: node.nodeName, isRemote: true });
        matchedUsernamesAll.add(uLow);
      }
    });
  });

  // Recompute missing list across local + remote nodes
  queryList.forEach((q) => {
    const ql = q.toLowerCase();
    const hit = matchedEntries.some(({ acc }) => {
      const uLow = String(acc.username || "").toLowerCase();
      const dLow = String(acc.displayName || "").toLowerCase();
      return mode === "contains" ? (uLow.includes(ql) || dLow.includes(ql)) : (uLow === ql || dLow === ql);
    });
    if (hit) matchedQuerySet.add(ql);
  });
  const missingAll = queryList.filter((q) => !matchedQuerySet.has(q.toLowerCase()));

  // Compute real-time status breakdown
  let cntOnline = 0, cntOffline = 0, cntWarn = 0, cntDead = 0;
  matchedEntries.forEach(({ acc }) => {
    if (acc.status === "running" || acc.status === "sleep") cntOnline++;
    else if (acc.status === "dead") cntDead++;
    else if (acc.status === "warning") cntWarn++;
    else cntOffline++;
  });
  const bdParts = [];
  if (cntOnline > 0) bdParts.push(`${cntOnline} ONLINE`);
  if (cntOffline > 0) bdParts.push(`${cntOffline} OFFLINE`);
  if (cntWarn > 0) bdParts.push(`${cntWarn} WARNING`);
  if (cntDead > 0) bdParts.push(`${cntDead} DEAD`);

  lastBulkResult._totalMatchedAll = matchedEntries.length;
  lastBulkResult._matchedUsernamesAll = Array.from(matchedUsernamesAll);
  lastBulkResult._notFoundAll = missingAll;
  lastBulkResult._notFoundAllCount = missingAll.length;
  lastBulkResult._statusSummary = bdParts.join(" • ");

  document.getElementById("bulkFoundCnt").textContent = matchedEntries.length;
  document.getElementById("bulkMissingCnt").textContent = missingAll.length;
  document.getElementById("bulkTotalQ").textContent = lastBulkResult.totalQueries || queryList.length;
  document.getElementById("bulkSearchResults").classList.remove("hidden");

  const foundWrap = document.getElementById("bulkFoundWrap");
  const foundList = document.getElementById("bulkFoundList");
  if (matchedEntries.length > 0) {
    document.getElementById("bulkFoundBox").value = matchedEntries.map(({ acc }) => acc.username).join("\n");
    if (foundList) {
      foundList.innerHTML = matchedEntries.map(({ acc: a, nodeLabel, isRemote }) => {
        const stCls = a.statusLabel === "OFFLINE" ? "st-offline" : (a.statusLabel === "ONLINE WEB" ? "st-web" : `st-${a.status}`);
        const grp = a.group ? `<span class="grp-tag">${escapeHtml(a.group)}</span>` : "";
        const nodeBadge = isRemote ? `<span class="grp-tag" style="border-color:#34d39955">🌐 ${escapeHtml(nodeLabel)}</span>` : "";
        return `<div class="bulk-found-item">
          <span><b>${escapeHtml(a.username)}</b> ${nodeBadge}${grp}</span>
          <span class="st-badge ${stCls}" style="font-size:11px">${escapeHtml(a.statusLabel || a.status.toUpperCase())}</span>
        </div>`;
      }).join("");
    }
    foundWrap.classList.remove("hidden");
  } else {
    foundWrap.classList.add("hidden");
  }

  const missWrap = document.getElementById("bulkMissingWrap");
  if (missingAll.length > 0) {
    document.getElementById("bulkMissingBox").value = missingAll.join("\n");
    missWrap.classList.remove("hidden");
  } else {
    missWrap.classList.add("hidden");
  }
  const bdToast = bdParts.length > 0 ? ` (${bdParts.join(", ")})` : "";
  toast(`Bulk Search: ${matchedEntries.length} ditemukan${bdToast}, ${missingAll.length} tidak ditemukan.`);
  if (autoApply) {
    applyBulkSearchFilter();
  }
}

function applyBulkSearchFilter() {
  if (!lastBulkResult) return;
  bulkMatchIDs = new Set(lastBulkResult.matchedIds || []);
  bulkMatchUsernames = new Set(lastBulkResult._matchedUsernamesAll || (lastBulkResult.matchedUsernames || []).map((u) => u.toLowerCase()));
  syncBulkFilterUI();
  closeModal("modalBulkSearch");
  renderAccountsTable();
}

function selectBulkMatched() {
  if (!lastBulkResult) return;
  (lastBulkResult.matchedIds || []).forEach((id) => selectedIDs.add(id));
  updateSelectionBar();
  toast(`${(lastBulkResult.matchedIds || []).length} akun hasil pencarian lokal dicentang.`);
  renderAccountsTable();
}

function clearBulkFilter() {
  bulkMatchIDs = null;
  bulkMatchUsernames = null;
  syncBulkFilterUI();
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

async function actionCleanRobloxCache() {
  const r = await api("/api/system/clean-cache", {});
  if (r.ok && r.report) {
    const rep = r.report;
    toast(`Cache Roblox dibersihkan: ${rep.removedFiles || 0} file (~${(rep.freedMB || 0).toFixed(1)} MB lega).`);
  }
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
  else if (r.error) toast(r.error, true);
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

// v2.8 Dark-Mode Edit Note (Single/Bulk), Replace Cookie, Dead Cookie & Duplicate Cleaner
function openEditNoteModal(singleId = null, curNote = "") {
  if (singleId) {
    editNoteTargetIDs = [singleId];
    document.getElementById("editNoteTitle").textContent = "Ubah Catatan Akun";
    document.getElementById("editNoteInput").value = curNote || "";
  } else {
    const ids = Array.from(selectedIDs);
    if (ids.length === 0) return toast("Centang minimal 1 akun terlebih dahulu.", true);
    editNoteTargetIDs = ids;
    document.getElementById("editNoteTitle").textContent = `Ubah Catatan (${ids.length} Akun Terpilih)`;
    document.getElementById("editNoteInput").value = "";
  }
  openModal("modalEditNote");
  setTimeout(() => document.getElementById("editNoteInput").focus(), 50);
}

async function submitEditNote(e) {
  e.preventDefault();
  if (!editNoteTargetIDs || editNoteTargetIDs.length === 0) return;
  const note = document.getElementById("editNoteInput").value;
  if (editNoteTargetIDs.length === 1) {
    const r = await api("/api/accounts/note", { id: editNoteTargetIDs[0], note });
    if (r.ok) {
      toast("Catatan akun diperbarui.");
      closeModal("modalEditNote");
      pollStatus();
    }
  } else {
    const r = await api("/api/accounts/note-bulk", { ids: editNoteTargetIDs, note });
    if (r.ok) {
      toast(`Catatan diperbarui untuk ${r.updated} akun.`);
      closeModal("modalEditNote");
      pollStatus();
    }
  }
}

function openReplaceCookieModal(id, username) {
  replaceCookieTargetID = id;
  document.getElementById("replaceCookieAccId").value = id;
  document.getElementById("replaceCookieUser").textContent = username || "-";
  document.getElementById("replaceCookieInput").value = "";
  document.getElementById("replaceCookieVerify").checked = true;
  openModal("modalReplaceCookie");
  setTimeout(() => document.getElementById("replaceCookieInput").focus(), 50);
}

async function submitReplaceCookie(e) {
  e.preventDefault();
  const id = replaceCookieTargetID || document.getElementById("replaceCookieAccId").value;
  const cookie = (document.getElementById("replaceCookieInput").value || "").trim();
  const verify = !!document.getElementById("replaceCookieVerify").checked;
  if (!id || !cookie) return toast("Masukkan cookie .ROBLOSECURITY baru.", true);
  const r = await api("/api/accounts/replace-cookie", { id, cookie, verify });
  if (r.ok) {
    document.getElementById("replaceCookieInput").value = "";
    closeModal("modalReplaceCookie");
    toast(verify ? "Cookie diperbarui & sedang diverifikasi..." : "Cookie berhasil diperbarui.");
    pollStatus();
  }
}

async function actionCleanDeadCookies() {
  const deadCnt = latestAccounts.filter((a) => a.status === "dead").length;
  if (deadCnt === 0) return toast("Tidak ada akun berstatus DEAD COOKIE.");
  if (!confirm(`Hapus semua ${deadCnt} akun berstatus DEAD COOKIE? (Backup otomatis akan dibuat terlebih dahulu di folder backups/)`)) return;
  const r = await api("/api/accounts/remove-dead", {});
  if (r.ok) {
    toast(`${r.removed} akun DEAD dihapus (snapshot backup tersimpan otomatis).`);
    pollStatus();
  }
}

async function actionCleanDuplicates() {
  if (!confirm("Scan & hapus akun duplikat (UserID / Username yang sama)? Akun terbaik/terbaru tetap disimpan dan snapshot backup otomatis dibuat terlebih dahulu.")) return;
  const r = await api("/api/accounts/remove-duplicates", {});
  if (r.ok) {
    toast(r.removed > 0 ? `${r.removed} akun duplikat dibersihkan (backup tersimpan otomatis).` : "Tidak ditemukan akun duplikat di brankas.");
    pollStatus();
  }
}

// Rolling Auto-Backup Snapshots
function renderBackupSnapshots() {
  const box = document.getElementById("backupSnapList");
  if (!box) return;
  if (!latestBackups || latestBackups.length === 0) {
    box.innerHTML = `<div class="muted" style="font-size:11.5px">Belum ada snapshot backup otomatis.</div>`;
    return;
  }
  box.innerHTML = latestBackups.map((b) => {
    const kb = Math.max(1, Math.round((b.sizeBytes || 0) / 1024));
    return `<div class="snap-row">
      <span title="${escapeHtml(b.name)}"><b>${escapeHtml(b.name)}</b> <span class="muted">(${kb} KB &bull; ${escapeHtml(b.createdAt)})</span></span>
      <button class="btn-xs" onclick="actionRestoreSnapshot('${escapeJs(b.name)}')">Restore</button>
    </div>`;
  }).join("");
}

async function actionCreateSnapshot() {
  const r = await api("/api/vault/backups/create", {});
  if (r.ok) {
    toast(`Snapshot backup dibuat: ${r.name}`);
    pollStatus();
  }
}

async function actionRestoreSnapshot(name) {
  if (!confirm(`Restore snapshot "${name}"? Brankas sekarang akan di-backup dulu lalu dikunci agar kamu bisa membuka snapshot tersebut.`)) return;
  const r = await api("/api/vault/backups/restore", { name });
  if (r.ok) {
    selectedIDs.clear();
    selectedRemoteIDs.clear();
    clearBulkFilter();
    closeModal("modalOptimizer");
    updateLockOverlay(r.security || { unlocked: false, needsSetup: false });
    toast("Snapshot dipulihkan! Masukkan kode enkripsi untuk membuka.");
  }
}

// Multi-VPS Cluster Sync UI & Remote Actions
function toggleClusterModeFields() {
  const mode = document.getElementById("cfgClusterMode")?.value || "standalone";
  document.getElementById("clusterHubFields")?.classList.toggle("hidden", mode !== "hub");
  document.getElementById("clusterWorkerFields")?.classList.toggle("hidden", mode !== "worker");
  document.getElementById("btnTestCluster")?.classList.toggle("hidden", mode !== "worker");
}

function renderClusterIndicators() {
  const c = latestCluster || { mode: "standalone", nodes: [] };
  const badge = document.getElementById("badgeCluster");
  const stEl = document.getElementById("lblClusterStatus");
  const fpWrap = document.getElementById("tlsFingerprintWrap");
  const fpEl = document.getElementById("lblTlsFingerprint");
  const nodes = c.nodes || [];

  if (badge) {
    if (c.mode === "hub") {
      const tlsTag = c.tlsActive ? " 🔒" : "";
      badge.textContent = `🌐 Hub${tlsTag} (${c.onlineNodeCount || 0}/${nodes.length} VPS)`;
      badge.className = (c.onlineNodeCount || 0) > 0 ? "mini-pill ok" : "mini-pill warn";
    } else if (c.mode === "worker") {
      const fbTag = c.usingFallbackHub ? " [Backup]" : "";
      badge.textContent = c.workerConnected ? `🌐 Worker${fbTag}: Connected` : `🌐 Worker: Offline`;
      badge.className = c.workerConnected ? "mini-pill ok" : "mini-pill warn";
    } else {
      badge.textContent = "🌐 Lokal";
      badge.className = "mini-pill muted";
    }
  }

  if (fpWrap && fpEl) {
    if (c.tlsFingerprint) {
      fpEl.textContent = c.tlsFingerprint;
      fpWrap.classList.remove("hidden");
    } else {
      fpWrap.classList.add("hidden");
    }
  }

  if (stEl) {
    if (c.mode === "hub") {
      const tlsTxt = c.tlsActive ? `HTTPS :${c.remotePort}` : `HTTP (TLS mati)`;
      const hmacTxt = c.strictHmac ? "Strict HMAC ON" : "Legacy v2.8 diizinkan";
      stEl.textContent = `Master Hub aktif (${c.nodeName}) • ${tlsTxt} • ${hmacTxt} • ${c.onlineNodeCount || 0} dari ${nodes.length} VPS online.`;
    } else if (c.mode === "worker") {
      const target = c.activeHubUrl || c.hubUrl;
      const fb = c.usingFallbackHub ? " [FAILOVER BACKUP HUB]" : "";
      stEl.textContent = c.workerConnected
        ? `Terhubung ke Hub (${target})${fb} • Sync terakhir: ${c.workerLastSync || "-"}`
        : `Belum terhubung ke Hub: ${c.workerLastError || "menunggu sync..."}`;
    } else {
      stEl.textContent = "Status: Standalone (Lokal) — pilih Master Hub atau Worker Node untuk menghubungkan banyak VPS/PC.";
    }
  }
}

function renderRemoteAuthStatus() {
  const ra = latestRemoteAuth || {};
  const logoutBtn = document.getElementById("btnRemoteLogout");
  if (logoutBtn) logoutBtn.classList.toggle("hidden", !!ra.isLocal);

  const stEl = document.getElementById("lblRemoteAuthStatus");
  const urlsEl = document.getElementById("lblRemoteUrls");
  if (stEl) {
    if (ra.remoteAccessEnabled) {
      const tlsTxt = ra.tlsActive ? `HTTPS aktif di port ${ra.remotePort || 17965}` : "Perlu restart HLMANAGER 1x untuk membuka port HTTPS";
      stEl.textContent = `Aktif (${tlsTxt}) • ${ra.activeSessions || 0} perangkat remote sedang login.`;
    } else {
      stEl.textContent = "Status: Mati (Dashboard hanya lokal 127.0.0.1)";
    }
  }
  if (urlsEl) {
    const urls = ra.remoteUrls || [];
    if (ra.remoteAccessEnabled && urls.length > 0) {
      urlsEl.textContent = "URL HP / Laptop (Tailscale/LAN): " + urls.join("  |  ");
      urlsEl.classList.remove("hidden");
    } else {
      urlsEl.classList.add("hidden");
    }
  }
}

async function submitRemoteLogin(e) {
  e.preventDefault();
  const inp = document.getElementById("remoteLoginPass");
  const btn = document.getElementById("remoteLoginBtn");
  const password = inp ? inp.value : "";
  if (!password) return;
  if (btn) btn.disabled = true;
  try {
    const r = await fetch("/api/auth/login", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ password }),
    });
    const data = await r.json();
    if (data.ok) {
      if (inp) inp.value = "";
      showRemoteLoginOverlay(false);
      toast("Berhasil login ke HLMANAGER Remote Dashboard!");
      pollStatus();
    } else {
      showRemoteLoginOverlay(true, data.error || "Password salah.");
    }
  } catch (err) {
    showRemoteLoginOverlay(true, "Gagal menghubungi server: " + err.message);
  } finally {
    if (btn) btn.disabled = false;
  }
}

async function actionRemoteLogout() {
  await api("/api/auth/logout", {});
  showRemoteLoginOverlay(true);
  toast("Kamu telah keluar dari sesi remote.");
}

async function saveRemoteAuthConfig() {
  const enabled = !!document.getElementById("cfgRemoteEnabled")?.checked;
  const password = document.getElementById("cfgRemotePassword")?.value || "";
  const remotePort = parseInt(document.getElementById("cfgRemotePort")?.value, 10) || 17965;
  const r = await api("/api/auth/config", { enabled, password, remotePort });
  if (r.ok) {
    const pInp = document.getElementById("cfgRemotePassword");
    if (pInp) pInp.value = "";
    toast(r.needsRestart
      ? "Akses Remote disimpan! Restart HLMANAGER 1x agar membuka port HTTPS Remote."
      : "Pengaturan Akses Remote disimpan!");
    pollStatus();
  }
}

async function actionRemoteLogoutAll() {
  const r = await api("/api/auth/logout-all", {});
  if (r.ok) {
    toast(`Semua sesi remote (${r.cleared || 0} perangkat) telah dikeluarkan.`);
    pollStatus();
  }
}

function copyTlsFingerprint() {
  const val = document.getElementById("lblTlsFingerprint")?.textContent.trim();
  if (!val || val === "-") return toast("Fingerprint TLS belum tersedia.", true);
  navigator.clipboard.writeText(val).then(() => toast("SHA-256 Pin Sertifikat TLS disalin ke clipboard."));
}

async function actionRunDiagnostics() {
  const box = document.getElementById("lblDiagnostics");
  const r = await api("/api/system/diagnostics");
  if (!r.ok || !box) return;
  const warns = (r.warnings || []).length > 0 ? ("⚠️ Peringatan:\n- " + r.warnings.join("\n- ")) : "✅ Semua pemeriksaan sehat (tidak ada peringatan).";
  const lines = [
    `Versi: v${r.appVersion} | Admin: ${r.isAdmin ? "YA" : "TIDAK"} | Channel: ${r.updateChannel || "stable"}`,
    `Mutex: ${r.mutex?.active ? "AKTIF" : "MATI"} (${r.robloxMutexName || "ROBLOX_singletonEvent"}, Conflict=${!!r.mutex?.conflict})`,
    `Client Roblox aktif: ${r.robloxClientCount || 0} | Rate-Limit Presence: ${r.rateLimit?.limited ? `COOLDOWN ${r.rateLimit.remainingSec}d` : "Normal"}`,
    `Remote HTTPS: ${r.tlsActive ? "AKTIF :" + r.remotePort : "NONAKTIF"} | Strict HMAC: ${r.strictHmac ? "ON" : "OFF"} | Remote Web: ${r.remoteAccessEnabled ? "ON" : "OFF"}`,
    `File Log Rotasi: ${r.logFile || "-"}`,
    warns,
  ];
  box.textContent = lines.join("\n");
  box.classList.remove("hidden");
  toast("Diagnostik kompatibilitas & keamanan selesai.");
}

function renderNodeStrip() {
  const c = latestCluster || { mode: "standalone", nodes: [] };
  const nodes = c.nodes || [];
  const bar = document.getElementById("nodeStripBar");
  const tabs = document.getElementById("nodeTabs");
  const hint = document.getElementById("nodeSyncHint");
  const rCtrl = document.getElementById("remoteCtrlBar");
  if (!bar || !tabs) return;

  const showStrip = c.mode === "hub" || nodes.length > 0 || c.mode === "worker";
  bar.classList.toggle("hidden", !showStrip);
  if (!showStrip) {
    activeNodeFilter = "__local__";
    if (rCtrl) rCtrl.classList.add("hidden");
    return;
  }

  // Fallback if selected remote node was removed
  if (activeNodeFilter !== "__local__" && activeNodeFilter !== "__all_nodes__") {
    if (!nodes.some((n) => n.nodeName === activeNodeFilter)) {
      activeNodeFilter = "__local__";
      selectedRemoteIDs.clear();
    }
  }

  const localRun = latestAccounts.filter((a) => a.status === "running" || a.status === "sleep").length;
  const pills = [];
  pills.push(`<button class="node-pill ${activeNodeFilter === "__local__" ? "active" : ""}" onclick="selectNodeFilter('__local__')">
    <span class="node-dot"></span>
    <span>🖥 ${escapeHtml(c.nodeName || "Lokal")}</span>
    <span class="grp-cnt">${latestAccounts.length}</span>
    ${localRun > 0 ? `<span class="grp-run">${localRun}▶</span>` : ""}
  </button>`);

  if (nodes.length > 0) {
    const totalAll = latestAccounts.length + (c.totalRemoteAccounts || 0);
    pills.push(`<button class="node-pill ${activeNodeFilter === "__all_nodes__" ? "active" : ""}" onclick="selectNodeFilter('__all_nodes__')">
      <span>🌐 Semua Mesin</span>
      <span class="grp-cnt">${totalAll}</span>
    </button>`);
  }

  nodes.forEach((n) => {
    const run = (n.accountCounts && ((n.accountCounts.running || 0) + (n.accountCounts.sleep || 0))) || 0;
    const isAct = activeNodeFilter === n.nodeName;
    const legTag = n.legacyAuth ? ` <span title="Worker memakai auth v2.8 lama (tanpa HMAC)">⚠️</span>` : "";
    pills.push(`<button class="node-pill ${isAct ? "active" : ""} ${!n.online ? "offline" : ""}" onclick="selectNodeFilter('${escapeJs(n.nodeName)}')" title="CPU ${(n.cpuPercent || 0).toFixed(0)}% • RAM ${(n.ramUsedGB || 0).toFixed(1)}/${(n.ramTotalGB || 0).toFixed(0)} GB • Terakhir: ${n.lastSeen}">
      <span class="node-dot ${!n.online ? "off" : ""}"></span>
      <span>${escapeHtml(n.nodeName)}${legTag}</span>
      <span class="grp-cnt">${(n.accounts || []).length}</span>
      ${n.online ? (run > 0 ? `<span class="grp-run">${run}▶</span>` : `<span class="muted">${(n.cpuPercent || 0).toFixed(0)}%</span>`) : `<span style="color:#f87171">OFFLINE</span>`}
    </button>`);
  });

  tabs.innerHTML = pills.join("");

  if (hint) {
    if (c.mode === "worker") {
      hint.textContent = c.workerConnected ? `Sync Hub OK (${c.workerLastSync})` : `Worker belum konek Hub`;
    } else if (c.mode === "hub") {
      hint.textContent = `Master Hub${c.tlsActive ? " HTTPS" : ""} • ${c.onlineNodeCount || 0}/${nodes.length} VPS Online`;
    } else {
      hint.textContent = "";
    }
  }

  // Show Remote VPS Control Bar when inspecting a specific remote VPS
  if (rCtrl) {
    const activeRemote = nodes.find((n) => n.nodeName === activeNodeFilter);
    if (activeRemote) {
      rCtrl.classList.remove("hidden");
      const title = document.getElementById("remoteCtrlTitle");
      if (title) {
        title.textContent = `🌐 Remote VPS: ${activeRemote.nodeName} (${activeRemote.online ? "ONLINE" : "OFFLINE"} • CPU ${(activeRemote.cpuPercent || 0).toFixed(0)}% • RAM ${(activeRemote.ramUsedGB || 0).toFixed(1)}/${(activeRemote.ramTotalGB || 0).toFixed(0)} GB • Commit ${(activeRemote.commitLoadPct || 0).toFixed(0)}%)`;
      }
      updateRemoteSelectionCount();
    } else {
      rCtrl.classList.add("hidden");
    }
  }
}

function selectNodeFilter(nodeKey) {
  activeNodeFilter = nodeKey;
  selectedRemoteIDs.clear();
  const cbAll = document.getElementById("cbSelectAll");
  if (cbAll) cbAll.checked = false;
  renderNodeStrip();
  updateDynamicKPIs();
  renderAccountsTable();
}

function collectClusterPayload(generateSecret = false) {
  return {
    mode: document.getElementById("cfgClusterMode")?.value || "standalone",
    nodeName: document.getElementById("cfgClusterNodeName")?.value.trim() || "",
    bindAddr: document.getElementById("cfgClusterBindAddr")?.value || "127.0.0.1",
    remotePort: parseInt(document.getElementById("cfgRemotePort")?.value, 10) || 17965,
    tlsEnabled: document.getElementById("cfgClusterTls")?.checked !== false,
    strictHmac: document.getElementById("cfgClusterStrictHmac")?.checked !== false,
    hubUrl: document.getElementById("cfgClusterHubUrl")?.value.trim() || "",
    fallbackHubUrl: document.getElementById("cfgClusterFallbackUrl")?.value.trim() || "",
    hubCertSha256: document.getElementById("cfgClusterHubPin")?.value.trim() || "",
    secret: document.getElementById("cfgClusterSecret")?.value.trim() || "",
    generateSecret,
  };
}

async function actionGenerateClusterSecret() {
  const r = await api("/api/cluster/config", collectClusterPayload(true));
  if (r.ok && r.secret) {
    document.getElementById("cfgClusterSecret").value = r.secret;
    toast("Cluster Secret baru dibuat! Salin token ini ke semua VPS Worker.");
    pollStatus();
  }
}

function copyClusterSecret() {
  const val = document.getElementById("cfgClusterSecret")?.value.trim();
  if (!val) return toast("Token secret masih kosong.", true);
  navigator.clipboard.writeText(val).then(() => toast("Cluster Secret disalin ke clipboard."));
}

function applyQuickConnectPacket() {
  const input = document.getElementById("cfgQuickConnectPacket");
  const raw = (input?.value || "").trim();
  if (!raw) return toast("Tempel paket koneksi hlm-connect://... dari Cloud Hub terlebih dahulu.", true);
  try {
    let encoded = raw;
    if (encoded.startsWith("hlm-connect://")) {
      encoded = encoded.slice("hlm-connect://".length);
    }
    encoded = encoded.replace(/-/g, "+").replace(/_/g, "/");
    while (encoded.length % 4) encoded += "=";
    const decoded = JSON.parse(atob(encoded));
    const url = String(decoded.u || decoded.url || "").trim().replace(/\/+$/, "");
    const secret = String(decoded.s || decoded.secret || "").trim();
    if (!/^https?:\/\//i.test(url) || !secret) {
      return toast("Format paket koneksi tidak valid.", true);
    }
    const modeSel = document.getElementById("cfgClusterMode");
    if (modeSel) {
      modeSel.value = "worker";
      if (typeof toggleClusterModeFields === "function") toggleClusterModeFields();
    }
    const uEl = document.getElementById("cfgClusterHubUrl");
    if (uEl) uEl.value = url;
    const fbEl = document.getElementById("cfgClusterFallbackUrl");
    if (fbEl) fbEl.value = "";
    const pinEl = document.getElementById("cfgClusterHubPin");
    if (pinEl) pinEl.value = "";
    const sEl = document.getElementById("cfgClusterSecret");
    if (sEl) sEl.value = secret;
    if (input) input.value = "";
    toast("Paket koneksi terisi otomatis! Menyimpan & mengetes koneksi ke Cloud Hub...");
    saveClusterConfig(true);
  } catch (err) {
    toast("Gagal membaca paket koneksi hlm-connect:// (pastikan tersalin utuh).", true);
  }
}

async function saveClusterConfig(autoTest = false) {
  const payload = collectClusterPayload(false);
  const checkUrl = (lbl, val) => {
    const v = (val || "").trim();
    if (!v) return null;
    if (v.startsWith("hlm_")) {
      return `${lbl} berisi Cluster Secret Token (hlm_...)! Tempel token ke kotak Cluster Secret, bukan kotak URL.`;
    }
    if (!/^https?:\/\//i.test(v)) {
      return `${lbl} harus diawali http:// atau https:// (contoh: https://...run.app).`;
    }
    return null;
  };
  const err1 = checkUrl("URL Hub Utama", payload.hubUrl);
  if (err1) return toast(err1, true);
  const err2 = checkUrl("URL Hub Cadangan", payload.fallbackHubUrl);
  if (err2) return toast(err2, true);

  const r = await api("/api/cluster/config", payload);
  if (r.ok) {
    if (r.secret) document.getElementById("cfgClusterSecret").value = r.secret;
    toast(r.needsRestart ? "Pengaturan Hub disimpan! Restart HLMANAGER 1x agar membuka listener HTTPS/jaringan Cluster." : "Pengaturan Multi-VPS Cluster disimpan!");
    pollStatus();
    if (autoTest && payload.mode === "worker") {
      await actionTestCluster();
    }
  }
}

async function actionTestCluster() {
  const r = await api("/api/cluster/test", {});
  if (r.ok) {
    toast("Berhasil terhubung & mengirim status ke Master Hub!");
    pollStatus();
  }
}

async function actionPushVaultViaHub() {
  const target = (document.getElementById("cfgPushVaultTarget")?.value || "").trim();
  if (!target) return toast("Isi nama Node VPS tujuan terlebih dahulu (contoh: VPS-SG-01).", true);
  if (!confirm(`Kirim brankas terenkripsi (AES-256-GCM) dari mesin ini ke VPS "${target}" via Cloud Hub?\n\nVPS tujuan akan otomatis membuat backup sebelum menimpa brankas.`)) return;
  const r = await api("/api/cluster/push-vault", { targetNodeName: target });
  if (r.ok) {
    toast(r.message || `Brankas terenkripsi berhasil dikirim ke ${target}!`);
  }
}

async function sendRemoteCmd(action) {
  if (activeNodeFilter === "__local__" || activeNodeFilter === "__all_nodes__") return;
  if (action === "close_all" && !confirm(`Tutup semua Roblox di VPS "${activeNodeFilter}"?`)) return;
  const r = await api("/api/cluster/command", { nodeName: activeNodeFilter, action });
  if (r.ok) toast(`Perintah "${action}" dikirim ke VPS ${activeNodeFilter} (eksekusi dalam ~4 dtk).`);
}

async function remoteLaunchSelected() {
  if (activeNodeFilter === "__local__" || activeNodeFilter === "__all_nodes__") return;
  const placeId = document.getElementById("placeIdInput").value.trim();
  const jobOrPriv = document.getElementById("jobIdInput").value.trim();
  if (!placeId) return toast("Isi Place ID game di bar bawah terlebih dahulu!", true);

  let ids = Array.from(selectedRemoteIDs);
  if (ids.length === 0) {
    ids = getFilteredAccounts().filter((a) => a._remoteNode === activeNodeFilter && a.status === "active").map((a) => a.id);
  }
  if (ids.length === 0) return toast("Tidak ada akun remote terpilih / OFFLINE untuk diluncurkan.", true);

  const payload = { nodeName: activeNodeFilter, action: "launch", accountIds: ids, placeId };
  if (jobOrPriv.includes("privateServerLinkCode") || jobOrPriv.includes("linkCode")) {
    payload.privateCode = jobOrPriv;
  } else {
    payload.jobId = jobOrPriv;
  }
  const r = await api("/api/cluster/command", payload);
  if (r.ok) {
    selectedRemoteIDs.clear();
    updateSelectionBar();
    renderAccountsTable();
    toast(`Remote Bulk Launch dikirim ke VPS ${activeNodeFilter} untuk ${ids.length} akun!`);
  }
}

async function remoteLaunchAccount(nodeName, accountId) {
  const placeId = document.getElementById("placeIdInput").value.trim();
  const jobOrPriv = document.getElementById("jobIdInput").value.trim();
  if (!placeId) return toast("Isi Place ID game di bar bawah terlebih dahulu!", true);
  const payload = { nodeName, action: "launch", accountIds: [accountId], placeId };
  if (jobOrPriv.includes("privateServerLinkCode") || jobOrPriv.includes("linkCode")) {
    payload.privateCode = jobOrPriv;
  } else {
    payload.jobId = jobOrPriv;
  }
  const r = await api("/api/cluster/command", payload);
  if (r.ok) toast(`Perintah Remote Launch dikirim ke VPS ${nodeName}!`);
}

async function remoteClosePid(nodeName, pid) {
  const r = await api("/api/cluster/command", { nodeName, action: "close_pid", pid });
  if (r.ok) toast(`Perintah Remote Tutup PID ${pid} dikirim ke VPS ${nodeName}.`);
}

function renderRemoteLogsContent() {
  const node = ((latestCluster && latestCluster.nodes) || []).find((n) => n.nodeName === activeNodeFilter);
  const title = document.getElementById("remoteLogsTitle");
  const box = document.getElementById("remoteLogsBox");
  if (!box) return;
  if (!node) {
    if (title) title.textContent = "📋 Live Log Remote VPS";
    box.innerHTML = `<div class="muted">Node VPS tidak ditemukan.</div>`;
    return;
  }
  if (title) title.textContent = `📋 Live Log VPS: ${node.nodeName} (${node.online ? "ONLINE" : "OFFLINE"})`;
  const logs = (node.recentLogs || []).slice().reverse();
  if (logs.length === 0) {
    box.innerHTML = `<div class="muted">Belum ada baris log yang diterima dari VPS ini.</div>`;
    return;
  }
  box.innerHTML = logs.map((l) =>
    `<div class="log-line ${escapeHtml(l.level || "info")}"><span class="t">[${escapeHtml(l.time || "")}]</span>${escapeHtml(l.message || "")}</div>`
  ).join("");
}

function openRemoteLogsModal() {
  if (activeNodeFilter === "__local__" || activeNodeFilter === "__all_nodes__") return;
  renderRemoteLogsContent();
  openModal("modalRemoteLogs");
}

async function actionSyncVaultToCurrentRemote() {
  if (activeNodeFilter === "__local__" || activeNodeFilter === "__all_nodes__") return;
  if (!confirm(`Kirim brankas terenkripsi (vault.enc.json AES-256-GCM ciphertext) ke VPS "${activeNodeFilter}"?\n\nBrankas di VPS tujuan akan di-backup dulu lalu dikunci (buka di VPS dengan kode enkripsi yang sama). Cookie plaintext TIDAK pernah dikirim lewat jaringan.`)) return;
  const r = await api("/api/cluster/sync-vault", { nodeName: activeNodeFilter });
  if (r.ok) toast(r.message || `Sync Vault E2E dikirim ke VPS ${activeNodeFilter}!`);
}

async function actionRemoveCurrentRemoteNode() {
  if (activeNodeFilter === "__local__" || activeNodeFilter === "__all_nodes__") return;
  if (!confirm(`Hapus node "${activeNodeFilter}" dari daftar Master Hub?`)) return;
  const r = await api("/api/cluster/remove-node", { nodeName: activeNodeFilter });
  if (r.ok) {
    activeNodeFilter = "__local__";
    selectedRemoteIDs.clear();
    toast("Node dihapus dari daftar.");
    pollStatus();
  }
}

// Seamless Updater (1-Click Online SHA-256 + Auto-Rollback + Channel) & Discord + Telegram Notifier
async function actionCheckUpdate() {
  const token = document.getElementById("cfgGhToken")?.value.trim() || "";
  const channel = document.getElementById("cfgUpdateChannel")?.value || "stable";
  const out = document.getElementById("lblUpdateResult");
  const dlBtn = document.getElementById("btnOnlineAutoUpdate");
  if (dlBtn) dlBtn.classList.add("hidden");
  if (out) out.textContent = `Memeriksa rilis terbaru (${channel}) di GitHub...`;
  const r = await api("/api/system/check-update", { token, channel });
  if (!r.ok) {
    if (out) out.textContent = r.error || "Gagal memeriksa update.";
    return;
  }
  if (out) {
    if (r.updateAvailable) {
      const shaNote = r.hasSha256 ? " • SHA-256 verified" : "";
      const preNote = r.prerelease ? " • Prerelease" : "";
      out.innerHTML = `🎉 Versi baru tersedia: <b>v${escapeHtml(r.latestVersion)}</b> (sekarang v${escapeHtml(r.currentVersion)}${shaNote}${preNote}) — <a href="${escapeHtml(r.releaseUrl)}" target="_blank" style="color:#38bdf8">Lihat di GitHub</a>`;
      if (dlBtn && r.canAutoDownload) dlBtn.classList.remove("hidden");
    } else {
      out.innerHTML = `✅ Kamu sudah memakai versi terbaru pada channel <b>${escapeHtml(r.channel || channel)}</b> (<b>v${escapeHtml(r.currentVersion)}</b>).`;
    }
  }
}

function waitAndReloadAfterUpdate() {
  let attempts = 0;
  const check = async () => {
    attempts++;
    try {
      const r = await fetch("/api/system/ping", { cache: "no-store" });
      if (r.ok) {
        location.reload();
        return;
      }
    } catch (_) {}
    if (attempts < 25) {
      setTimeout(check, 600);
    } else {
      location.reload();
    }
  };
  setTimeout(check, 2400);
}

async function actionDownloadOnlineUpdate(fromBanner) {
  const verHint = latestUpdateInfo && latestUpdateInfo.latestVersion ? ` v${latestUpdateInfo.latestVersion}` : "";
  if (!confirm(`Unduh HLMANAGER${verHint} dari GitHub, verifikasi SHA-256, backup brankas otomatis, lalu restart mulus dengan auto-rollback tanpa menutup Roblox?`)) return;
  const token = document.getElementById("cfgGhToken")?.value.trim() || "";
  const channel = document.getElementById("cfgUpdateChannel")?.value || "stable";
  const out = document.getElementById("lblUpdateResult");
  const unbBtn = document.getElementById("unbBtnApply");
  if (unbBtn) { unbBtn.disabled = true; unbBtn.textContent = "⏳ Mengunduh..."; }
  if (out) out.textContent = "⏳ Mengunduh binary & memverifikasi checksum SHA-256...";
  toast("Mengunduh update & memverifikasi SHA-256...");
  const r = await api("/api/system/download-update", { token, channel });
  if (r.ok) {
    if (out) out.textContent = "✅ " + (r.message || "Update diterapkan, memuat ulang...");
    toast(r.message || "Update diterapkan! Memuat ulang halaman...");
    waitAndReloadAfterUpdate();
  } else {
    if (unbBtn) { unbBtn.disabled = false; unbBtn.textContent = "⬆ Update Sekarang"; }
    if (out) out.textContent = "❌ " + (r.error || "Gagal mengunduh update.");
    if (fromBanner) toast(r.error || "Gagal mengunduh update.", true);
  }
}

function triggerOfflineUpdateFile() {
  const inp = document.getElementById("offlineUpdateFile");
  if (!inp) return;
  inp.value = "";
  inp.click();
}

async function handleOfflineUpdateFile(input) {
  const file = input && input.files && input.files[0];
  if (!file) return;
  if (!confirm(`Terapkan update dari "${file.name}"? Brankas akan di-backup otomatis lalu HLMANAGER restart mulus tanpa menutup Roblox.`)) {
    input.value = "";
    return;
  }
  try {
    toast("Mengunggah & menyiapkan update otomatis...");
    const resp = await fetch("/api/system/apply-update", { method: "POST", body: file });
    const data = await resp.json();
    if (data.ok) {
      toast(data.message || "Update sedang diterapkan, halaman akan memuat ulang otomatis...");
      waitAndReloadAfterUpdate();
    } else {
      toast(data.error || "Gagal menerapkan update.", true);
    }
  } catch (e) {
    toast("Gagal update offline: " + e.message, true);
  } finally {
    input.value = "";
  }
}

async function saveNotifyConfig() {
  const discordWebhookUrl = document.getElementById("cfgDiscordWebhook")?.value.trim() || "";
  const telegramBotToken = document.getElementById("cfgTgToken")?.value.trim() || "";
  const telegramChatId = document.getElementById("cfgTgChatId")?.value.trim() || "";
  const notifyOnDeadCookie = !!document.getElementById("cfgNotifyDead")?.checked;
  const notifyOnDisconnect = !!document.getElementById("cfgNotifyDisconnect")?.checked;
  const notifyOnHighRam = !!document.getElementById("cfgNotifyHighRam")?.checked;
  const notifyOnNodeOffline = !!document.getElementById("cfgNotifyNodeOff")?.checked;
  const r = await api("/api/notify/config", {
    discordWebhookUrl,
    telegramBotToken,
    telegramChatId,
    notifyOnDeadCookie,
    notifyOnDisconnect,
    notifyOnHighRam,
    notifyOnNodeOffline,
  });
  if (r.ok) toast("Pengaturan Notifikasi (Discord & Telegram) disimpan.");
}

async function testNotifyWebhook() {
  const webhookUrl = document.getElementById("cfgDiscordWebhook")?.value.trim() || "";
  const telegramBotToken = document.getElementById("cfgTgToken")?.value.trim() || "";
  const telegramChatId = document.getElementById("cfgTgChatId")?.value.trim() || "";
  const r = await api("/api/notify/test", { webhookUrl, telegramBotToken, telegramChatId });
  if (r.ok) toast("Pesan tes berhasil dikirim ke channel notifikasi aktif!");
}

// Auto-detect multi-line paste in topbar search box -> open Bulk Search & apply filter immediately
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
        updateBulkQueryCounter();
        runBulkSearch(true);
      }
    }
  });
}

// Keyboard shortcuts: Ctrl+F (Single Search), Ctrl+Shift+F (Bulk Search), Ctrl+L (Lock), Esc (Close modal / Clear Bulk filter)
document.addEventListener("keydown", (e) => {
  if ((e.ctrlKey || e.metaKey) && e.shiftKey && e.key.toLowerCase() === "f") {
    e.preventDefault();
    openBulkSearchModal();
    return;
  }
  if ((e.ctrlKey || e.metaKey) && !e.shiftKey && e.key.toLowerCase() === "f") {
    e.preventDefault();
    const s = document.getElementById("searchInput");
    if (s) { s.focus(); s.select(); }
    return;
  }
  if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === "l") {
    e.preventDefault();
    if (latestSecurity && latestSecurity.unlocked) actionLockVault();
    return;
  }
  if (e.key === "Escape") {
    const openModals = Array.from(document.querySelectorAll(".modal-overlay:not(.hidden)"));
    if (openModals.length > 0) {
      openModals.forEach((m) => m.classList.add("hidden"));
    } else if (bulkMatchIDs !== null) {
      clearBulkFilter();
      toast("Filter Bulk Search dihapus.");
    }
  }
});

async function actionCloseStuck() {
  if (!confirm("Tutup semua jendela Roblox yang berstatus BANNED (600) atau NOT IN-GAME / Disconnect? Akun sehat yang sedang running tidak akan disentuh.")) return;
  const r = await api("/api/accounts/close-stuck", {});
  if (r.ok) {
    if (r.closed > 0) {
      toast(`Menutup ${r.closed} jendela stuck/banned (${(r.names || []).join(", ")}).`);
    } else {
      toast("Tidak ada jendela Banned atau NOT IN-GAME yang perlu ditutup.");
    }
    pollStatus();
  }
}

let activeRobloxLogTarget = null;
let latestRobloxLogText = "";

async function openRobloxLogModal(accId, pid, username) {
  activeRobloxLogTarget = { accId, pid, username };
  const titleEl = document.getElementById("robloxLogTitle");
  if (titleEl) titleEl.textContent = `📄 Log Roblox — ${username || "Akun"}${pid ? ` (PID ${pid})` : ""}`;
  openModal("modalRobloxLog");
  await refreshRobloxLogModal();
}

async function refreshRobloxLogModal() {
  if (!activeRobloxLogTarget) return;
  const box = document.getElementById("robloxLogBox");
  const meta = document.getElementById("robloxLogFileMeta");
  if (box) box.textContent = "Memuat 60 baris terakhir log Roblox...";
  const q = new URLSearchParams();
  if (activeRobloxLogTarget.accId) q.set("id", activeRobloxLogTarget.accId);
  if (activeRobloxLogTarget.pid) q.set("pid", String(activeRobloxLogTarget.pid));
  const r = await api(`/api/accounts/roblox-log?${q.toString()}`);
  if (!r.ok) {
    if (box) box.textContent = "Gagal membaca log: " + (r.error || "tidak diketahui");
    return;
  }
  if (meta) {
    meta.textContent = r.file
      ? `File: ${r.file}${r.pid ? ` • PID ${r.pid}` : ""} (otomatis disensor dari cookie/token)`
      : "Belum ada file log Roblox yang cocok untuk akun/PID ini.";
  }
  const lines = Array.isArray(r.lines) ? r.lines : [];
  latestRobloxLogText = lines.join("\n");
  if (box) {
    box.textContent = lines.length > 0
      ? latestRobloxLogText
      : "Log kosong atau belum terdeteksi di %LOCALAPPDATA%\\Roblox\\logs.";
    box.scrollTop = box.scrollHeight;
  }
}

async function copyRobloxLogModal() {
  if (!latestRobloxLogText) {
    toast("Belum ada isi log untuk disalin.", true);
    return;
  }
  try {
    await navigator.clipboard.writeText(latestRobloxLogText);
    toast("Isi log Roblox (sanitized) disalin ke clipboard.");
  } catch (_) {
    toast("Gagal menyalin ke clipboard.", true);
  }
}

function buildAutoExecLua(currencyKey) {
  const customKey = String(currencyKey || "").trim().replace(/\\/g, "\\\\").replace(/"/g, '\\"');
  const port = (currentConfig && currentConfig.port) ? currentConfig.port : 17964;
  return `-- HLMANAGER v3.2 AutoExec Telemetry (100% Lokal, Zero-Cookie)
-- Simpan file ini sebagai hlmanager_telemetry.lua di folder autoexec executor Anda (mis. Volt/autoexec)
if getgenv and getgenv()._HLM_TELE_RUNNING then return end
if getgenv then getgenv()._HLM_TELE_RUNNING = true end

local Players = game:GetService("Players")
local RunService = game:GetService("RunService")
local HttpService = game:GetService("HttpService")
local req = (syn and syn.request) or http_request or request or (fluxus and fluxus.request)
if not req then return end

local CUSTOM_KEY = "${customKey}"
local FALLBACK_KEYS = { "rain", "coins", "coin", "cash", "money", "gold", "gems", "beli", "yen", "points", "balance" }
local fpsSamples, fpsCount = 0, 0
RunService.RenderStepped:Connect(function(dt)
    if dt > 0 and dt < 1 then
        fpsSamples = fpsSamples + (1 / dt)
        fpsCount = fpsCount + 1
    end
end)

local function readStats(plr)
    local ls = plr:FindFirstChild("leaderstats")
    if not ls then return nil, nil, nil end
    local currVal, currName, lvlVal = nil, nil, nil
    for _, ch in ipairs(ls:GetChildren()) do
        if ch:IsA("IntValue") or ch:IsA("NumberValue") then
            local low = string.lower(ch.Name)
            if low == "level" or low == "lvl" or low == "lv" then
                lvlVal = ch.Value
            elseif CUSTOM_KEY ~= "" and low == string.lower(CUSTOM_KEY) then
                currVal, currName = ch.Value, ch.Name
            elseif currVal == nil then
                for _, k in ipairs(FALLBACK_KEYS) do
                    if string.find(low, k, 1, true) then
                        currVal, currName = ch.Value, ch.Name
                        break
                    end
                end
            end
        end
    end
    return currVal, currName, lvlVal
end

task.spawn(function()
    local plr = Players.LocalPlayer or Players.PlayerAdded:Wait()
    while true do
        task.wait(10)
        local fps = fpsCount > 0 and math.floor((fpsSamples / fpsCount) + 0.5) or 0
        fpsSamples, fpsCount = 0, 0
        local currVal, currName, lvlVal = readStats(plr)
        local payload = {
            username = plr.Name,
            userId = plr.UserId,
            fps = fps,
        }
        if currVal ~= nil then
            payload.currency = currVal
            payload.currencyLabel = currName
        end
        if lvlVal ~= nil then
            payload.level = lvlVal
        end
        pcall(function()
            req({
                Url = "http://127.0.0.1:${port}/api/telemetry",
                Method = "POST",
                Headers = { ["Content-Type"] = "application/json" },
                Body = HttpService:JSONEncode(payload),
            })
        end)
    end
end)
`;
}

async function actionSaveTeleProfile() {
  const profile = document.getElementById("cfgTelemetryProfile")?.value || "auto";
  const currencyKey = document.getElementById("luaCurrencyKey")?.value.trim() || "";
  const autoRender3dOff = !!document.getElementById("cfgAutoRender3dOff")?.checked;
  const r = await api("/api/telemetry/profile", { profile, currencyKey, autoRender3dOff });
  if (r.ok) {
    if (currentConfig) {
      currentConfig.telemetryProfile = r.profile;
      currentConfig.telemetryCurrencyKey = r.currencyKey;
      currentConfig.autoRender3dOff = !!r.autoRender3dOff;
    }
    toast(`Profil Telemetri "${r.profile}" disimpan (Auto 3D OFF: ${r.autoRender3dOff ? "ON" : "OFF"})!`);
  }
}

async function actionSendLuaCmd(action) {
  const usernames = [];
  if (typeof selectedIDs !== "undefined" && selectedIDs.size > 0 && Array.isArray(accounts)) {
    for (const acc of accounts) {
      if (selectedIDs.has(acc.id) && acc.username) usernames.push(acc.username);
    }
  }
  const r = await api("/api/telemetry/lua-command", { action, usernames });
  if (r.ok) {
    const labels = {
      render_off: "3D Render OFF",
      render_on: "3D Render ON",
      server_hop: "Server Hop",
      rejoin_same: "Rejoin Server Sama",
    };
    toast(`Lua v4.0 "${labels[action] || action}" diantrekan ke ${r.queued || 0} akun aktif (~5-10 dtk).`);
  }
}

async function copyAutoExecLoader() {
  const port = (currentConfig && currentConfig.port) ? currentConfig.port : 17964;
  const loader = `-- HLMANAGER Universal AutoExec Telemetry Loader (100% Lokal, Zero-Cookie)
-- Simpan 1x saja di folder autoexec executor Anda (mis. Volt/autoexec/hlmanager_telemetry.lua)
task.spawn(function()
    local url = "http://127.0.0.1:${port}/api/telemetry/script.lua"
    for _ = 1, 8 do
        local ok, src = pcall(function() return game:HttpGet(url) end)
        if ok and type(src) == "string" and #src > 64 then
            local fn = loadstring(src)
            if fn then pcall(fn) end
            return
        end
        task.wait(5)
    end
end)`;
  try {
    await navigator.clipboard.writeText(loader);
    toast("Loader AutoExec 1-Baris berhasil disalin! Simpan di folder autoexec executor.");
  } catch (_) {
    toast("Gagal menyalin ke clipboard.", true);
  }
}

async function actionInstallAutoExec() {
  const folder = document.getElementById("autoExecFolderInput")?.value.trim() || "";
  if (!folder) {
    toast("Isi path folder autoexec executor terlebih dahulu (mis. C:\\Volt\\autoexec).", true);
    return;
  }
  const r = await api("/api/telemetry/install-autoexec", { folder });
  if (r.ok) {
    toast(`Loader AutoExec berhasil dipasang di ${r.path}!`);
  }
}

async function copyAutoExecLua() {
  try {
    const resp = await fetch("/api/telemetry/script.lua");
    const lua = await resp.text();
    await navigator.clipboard.writeText(lua);
    toast("Full Script Telemetri Lua (v3.4) berhasil disalin!");
  } catch (_) {
    const key = document.getElementById("luaCurrencyKey")?.value || "";
    const lua = buildAutoExecLua(key);
    await navigator.clipboard.writeText(lua).catch(() => {});
    toast("Script AutoExec Lua disalin.");
  }
}

pollStatus();
setInterval(pollStatus, 1500);

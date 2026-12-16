/* 服务器操作面板前端（与本地版本的“开始/设置”共用同一套 API 令牌与样式） */
(function () {
  "use strict";

  const byId = (id) => document.getElementById(id);
  const S = {
    loaded: false,
    loading: null,
    cfg: null,
    defaults: {},
    key: null,
    groups: [],
    groupsRoot: "",
    defaultGroupsRoot: "",
    defaultResultsDir: "",
    view: "setup",
    adding: true,
    formServerId: "",
    selectedGroups: new Set(),
    unlockVerified: false,
    unlockValue: "",
    unlockSeq: 0,
    busy: false,
    groupsReqSeq: 0,
  };

  function normalizeBot(bot) {
    bot = bot || {};
    bot.debox = bot.debox || {};
    bot.telegram = bot.telegram || {};
    if (!bot.debox.chatType) bot.debox.chatType = "private";
    return bot;
  }

  function normalizeServer(s) {
    s = s || {};
    s.id = s.id || "";
    s.host = s.host || "";
    s.user = s.user || "root";
    s.groups = Array.isArray(s.groups) ? s.groups : [];
    s.primaryGroup = s.primaryGroup || "";
    s.rememberPassword = !!s.rememberPassword;
    s.password = s.password || "";
    s.dailyAt = s.dailyAt || "01:00";
    s.bot = normalizeBot(s.bot);
    return s;
  }

  function normalizeConfig(c) {
    c = c || {};
    c.version = c.version || 1;
    c.servers = Array.isArray(c.servers) ? c.servers.map(normalizeServer) : [];
    c.groupsRoot = c.groupsRoot || "";
    c.resultsDir = c.resultsDir || "";
    c.onboardingDone = !!c.onboardingDone;
    c.activeServerId = c.activeServerId || "";
    if (!c.activeServerId && c.servers.length) c.activeServerId = c.servers[0].id;
    return c;
  }

  function newId() {
    try {
      if (window.crypto && crypto.randomUUID) return crypto.randomUUID().replace(/-/g, "").slice(0, 16);
      const a = new Uint8Array(8);
      crypto.getRandomValues(a);
      return Array.from(a, (b) => b.toString(16).padStart(2, "0")).join("");
    } catch (_) {
      return "srv-" + Date.now().toString(36) + "-" + Math.random().toString(36).slice(2, 10);
    }
  }

  function findServer(id) {
    return (S.cfg?.servers || []).find((s) => s.id === id) || null;
  }

  function getActiveServer() {
    const servers = S.cfg?.servers || [];
    if (!servers.length) return null;
    return servers.find((s) => s.id === S.cfg.activeServerId) || servers[0];
  }

  function activeServerId() {
    return getActiveServer()?.id || "";
  }

  function samePath(a, b) {
    a = String(a || "").trim().replace(/[\\/]+/g, "/").replace(/\/+$/, "");
    b = String(b || "").trim().replace(/[\\/]+/g, "/").replace(/\/+$/, "");
    // Windows 路径不区分大小写；Linux/Android 路径区分大小写。
    const win = /win/i.test(navigator.platform || "");
    return win ? a.toLowerCase() === b.toLowerCase() : a === b;
  }

  function setText(id, text) {
    const el = byId(id);
    if (el) el.textContent = text || "";
  }

  function setStatus(id, text, cls) {
    const el = byId(id);
    if (!el) return;
    el.textContent = text || "";
    el.classList.remove("sp-ok", "sp-err");
    if (cls) el.classList.add(cls);
  }

  function setUnlockStatus(text, cls) {
    setStatus("spUnlockStatus", text, cls);
  }

  function setGroupsStatus(text, cls) {
    setStatus("spGroupsStatus", text, cls);
  }

  function showSetupView() {
    S.view = "setup";
    byId("spSetupView").hidden = false;
    byId("spDashView").hidden = true;
    updateCancelVisibility();
  }

  function showDashView() {
    S.view = "dash";
    byId("spSetupView").hidden = true;
    byId("spDashView").hidden = false;
    updateCancelVisibility();
  }

  function updateCancelVisibility() {
    const btn = byId("spCancelEditBtn");
    if (!btn) return;
    const canCancel = !!(S.cfg && S.cfg.onboardingDone && (S.cfg.servers || []).length && S.view === "setup");
    btn.hidden = !canCancel;
  }

  function pruneSelection() {
    const usable = new Set((S.groups || []).filter((g) => g.hasKeys !== false).map((g) => g.name));
    const removed = [];
    for (const name of [...S.selectedGroups]) {
      if (!usable.has(name)) {
        S.selectedGroups.delete(name);
        removed.push(name);
      }
    }
    if (removed.length) resetUnlock(true);
    return removed;
  }

  function selectedGroupList() {
    const picked = S.selectedGroups || new Set();
    const ordered = [];
    for (const g of S.groups || []) {
      if (g.hasKeys !== false && picked.has(g.name)) ordered.push(g.name);
    }
    for (const n of picked) {
      if (!ordered.includes(n)) ordered.push(n);
    }
    return ordered;
  }

  function resetUnlock(clearValue) {
    S.unlockSeq++;
    S.unlockVerified = false;
    S.unlockValue = "";
    const input = byId("spUnlockPassword");
    if (input) {
      input.disabled = false;
      if (clearValue) input.value = "";
    }
    const btn = byId("spVerifyUnlockBtn");
    if (btn) btn.disabled = false;
    const reset = byId("spUnlockResetBtn");
    if (reset) reset.hidden = true;
    setUnlockStatus("", "");
  }

  function lockUnlock() {
    const input = byId("spUnlockPassword");
    if (input) input.disabled = true;
    const btn = byId("spVerifyUnlockBtn");
    if (btn) btn.disabled = true;
    const reset = byId("spUnlockResetBtn");
    if (reset) reset.hidden = false;
  }

  function syncGroupSummary() {
    const summary = byId("spGroupSummary");
    const all = byId("spGroupAll");
    const selected = selectedGroupList();
    const usable = (S.groups || []).filter((g) => g.hasKeys !== false).length;
    if (summary) {
      summary.textContent = selected.length
        ? `已选 ${selected.length} 个：${selected.join("、")}`
        : usable
          ? `请选择账号组（可用 ${usable} 个）`
          : "没有可用账号组";
    }
    const boxes = [...byId("spGroupOptions").querySelectorAll('input[type="checkbox"][data-group]')].filter(
      (el) => !el.disabled,
    );
    const checked = boxes.filter((el) => el.checked).length;
    if (all) {
      all.checked = boxes.length > 0 && checked === boxes.length;
      all.indeterminate = checked > 0 && checked < boxes.length;
      all.disabled = boxes.length === 0;
    }
    updateImportButton();
  }

  function renderGroupOptions() {
    const box = byId("spGroupOptions");
    if (!box) return;
    box.innerHTML = "";
    const groups = S.groups || [];
    for (const g of groups) {
      const label = document.createElement("label");
      label.className = "sp-option";
      const input = document.createElement("input");
      input.type = "checkbox";
      input.dataset.group = g.name;
      const empty = g.hasKeys === false;
      input.disabled = empty;
      input.checked = !empty && S.selectedGroups.has(g.name);
      const name = document.createElement("span");
      name.textContent = g.name;
      label.appendChild(input);
      label.appendChild(name);
      const details = [];
      if (empty) details.push("空组，需先导入账号");
      if (g.hasSettings) details.push("有设置");
      if (g.hasPlayOnly) details.push("限号");
      if (details.length) {
        const detail = document.createElement("span");
        detail.className = "sp-option-detail";
        detail.textContent = details.join(" · ");
        label.appendChild(detail);
      }
      box.appendChild(label);
    }
    const emptyEl = byId("spGroupEmpty");
    if (emptyEl) emptyEl.hidden = groups.length > 0;
    syncGroupSummary();
  }

  function applySelectionFromOptions() {
    const next = new Set();
    byId("spGroupOptions")
      .querySelectorAll('input[type="checkbox"][data-group]')
      .forEach((el) => {
        if (!el.disabled && el.checked) next.add(el.dataset.group);
      });
    let changed = next.size !== S.selectedGroups.size;
    if (!changed) {
      for (const n of next) {
        if (!S.selectedGroups.has(n)) {
          changed = true;
          break;
        }
      }
    }
    S.selectedGroups = next;
    if (changed) {
      resetUnlock(true);
      setUnlockStatus("账号组选择已变化，请重新验证解锁密码。", "");
    }
    syncGroupSummary();
  }

  function selectAllGroups(checked) {
    byId("spGroupOptions")
      .querySelectorAll('input[type="checkbox"][data-group]')
      .forEach((el) => {
        if (!el.disabled) el.checked = checked;
      });
    applySelectionFromOptions();
  }

  function updateImportButton() {
    const btn = byId("spImportGroupsBtn");
    if (!btn) return;
    const custom = S.groupsRoot && S.defaultGroupsRoot && !samePath(S.groupsRoot, S.defaultGroupsRoot);
    btn.hidden = !(custom && selectedGroupList().length > 0);
  }

  async function fetchKeyInfo() {
    try {
      const k = await api("/api/serverpanel/key");
      S.key = k || {};
      byId("spPublicKey").value = S.key.public || "";
      const pathEl = byId("spKeyPath");
      if (pathEl) {
        pathEl.textContent = S.key.path
          ? `部署私钥文件：${S.key.path}（只保存在本机；这里只显示公钥）`
          : "还没有本机部署公钥，请点上面链接获取。";
      }
      return S.key;
    } catch (err) {
      S.key = null;
      const pathEl = byId("spKeyPath");
      if (pathEl) pathEl.textContent = "获取公钥失败：" + (err?.message || err);
      throw err;
    }
  }

  function renderSetupServerSelector() {
    const servers = S.cfg?.servers || [];
    const pickWrap = byId("spServerPickWrap");
    const pick = byId("spServerPick");
    const onlyWrap = byId("spServerOnlyWrap");
    const newWrap = byId("spServerNewWrap");
    const hostInput = byId("spServerHost");

    if (!servers.length) {
      pickWrap.hidden = true;
      onlyWrap.hidden = true;
      newWrap.hidden = false;
      hostInput.disabled = false;
      return;
    }
    if (servers.length === 1) {
      pickWrap.hidden = true;
      if (S.adding) {
        onlyWrap.hidden = false;
        byId("spServerOnlyHost").textContent = servers[0].host;
        byId("spAddServerOne").hidden = true;
        byId("spBackToExisting").hidden = false;
        newWrap.hidden = false;
        hostInput.disabled = false;
      } else {
        onlyWrap.hidden = false;
        byId("spServerOnlyHost").textContent = servers[0].host;
        byId("spAddServerOne").hidden = false;
        byId("spBackToExisting").hidden = true;
        newWrap.hidden = true;
        hostInput.disabled = true;
      }
      return;
    }

    pickWrap.hidden = false;
    onlyWrap.hidden = true;
    pick.innerHTML = "";
    for (const s of servers) {
      const o = document.createElement("option");
      o.value = s.id;
      o.textContent = s.host;
      pick.appendChild(o);
    }
    const newOpt = document.createElement("option");
    newOpt.value = "__new__";
    newOpt.textContent = "＋ 添加服务器";
    pick.appendChild(newOpt);
    if (S.adding) {
      pick.value = "__new__";
      newWrap.hidden = false;
      hostInput.disabled = false;
    } else {
      if (!servers.some((s) => s.id === S.formServerId)) S.formServerId = servers[0].id;
      pick.value = S.formServerId;
      newWrap.hidden = true;
      hostInput.disabled = true;
    }
  }

  byId("spBackToExisting")?.addEventListener("click", () => {
    const servers = S.cfg?.servers || [];
    if (!servers.length) return;
    const p = findServer(S.formServerId) || servers[0];
    if (!p) return;
    S.adding = false;
    S.formServerId = p.id;
    fillFormFromProfile(p);
    syncGlobalFields();
    renderSetupServerSelector();
    renderGroupOptions();
  });

  function fillFormFromProfile(profile) {
    if (!profile) return;
    S.formServerId = profile.id;
    S.adding = false;
    byId("spServerHost").value = profile.host || "";
    byId("spServerUser").value = profile.user || "root";
    byId("spServerPassword").value =
      profile.rememberPassword && profile.password ? profile.password : "";
    byId("spRememberPassword").checked = !!profile.rememberPassword;
    byId("spDailyAt").value = profile.dailyAt || "01:00";
    const bot = normalizeBot(profile.bot);
    byId("spDeboxKey").value = bot.debox.appKey || "";
    byId("spDeboxChat").value = bot.debox.chatId || "";
    byId("spTgToken").value = bot.telegram.token || "";
    byId("spTgChat").value = bot.telegram.chatId || "";
    S.selectedGroups = new Set(profile.groups || []);
    byId("spGroupsRoot").value = S.groupsRoot || "";
    byId("spResultsDir").value = S.cfg?.resultsDir || "";
    resetUnlock(true);
    setStatus("spProbeStatus", "");
    setStatus("spBotStatus", "");
    closeGroupMenu();
    renderSetupServerSelector();
    renderGroupOptions();
    updateCancelVisibility();
    syncResultsHints();
    byId("spDeployLogWrap").hidden = true;
    setText("spDeployLog", "");
  }

  function clearFormForNew() {
    S.formServerId = "";
    S.adding = true;
    byId("spServerHost").value = "";
    byId("spServerUser").value = "root";
    byId("spServerPassword").value = "";
    byId("spRememberPassword").checked = false;
    byId("spDailyAt").value = "01:00";
    byId("spDeboxKey").value = "";
    byId("spDeboxChat").value = "";
    byId("spTgToken").value = "";
    byId("spTgChat").value = "";
    S.selectedGroups = new Set();
    byId("spGroupsRoot").value = S.groupsRoot || "";
    byId("spResultsDir").value = S.cfg?.resultsDir || "";
    resetUnlock(true);
    setStatus("spProbeStatus", "");
    setStatus("spBotStatus", "");
    closeGroupMenu();
    renderSetupServerSelector();
    renderGroupOptions();
    updateCancelVisibility();
    syncResultsHints();
    byId("spDeployLogWrap").hidden = true;
    setText("spDeployLog", "");
  }

  function syncGlobalFields() {
    if (S.cfg) {
      byId("spGroupEmpty").hidden = (S.groups || []).length > 0;
    }
    byId("spGroupsRoot").value = S.groupsRoot || "";
    byId("spDashGroupsRoot").value = S.groupsRoot || "";
    const resultsDir = S.cfg?.resultsDir || "";
    byId("spResultsDir").value = resultsDir;
    byId("spDashResultsDir").value = resultsDir;
    syncResultsHints();
    byId("spServerHost").placeholder = "例如 47.254.252.192";
  }

  function syncResultsHints() {
    const def = S.defaultResultsDir || "";
    const hint = def ? `留空时默认保存到：${def}` : "留空时默认保存到系统下载目录";
    for (const id of ["spDownloadsHint", "spDashDownloadsHint"]) {
      const el = byId(id);
      if (el) el.textContent = hint;
    }
    for (const id of ["spResultsDir", "spDashResultsDir"]) {
      const el = byId(id);
      if (el) el.placeholder = def || "默认下载目录";
    }
    const rootPh = byId("spGroupsRoot");
    if (rootPh) rootPh.placeholder = S.defaultGroupsRoot || "账号组目录";
    const dashRootPh = byId("spDashGroupsRoot");
    if (dashRootPh) dashRootPh.placeholder = S.defaultGroupsRoot || "账号组目录";
  }

  function closeGroupMenu() {
    const menu = byId("spGroupMenu");
    const toggle = byId("spGroupToggle");
    if (menu) menu.hidden = true;
    if (toggle) toggle.setAttribute("aria-expanded", "false");
  }

  async function loadGroups(root, opts = {}) {
    root = String(root == null ? "" : root).trim();
    if (!root) throw new Error("请填写账号组路径");
    const seq = ++S.groupsReqSeq;
    const res = await api("/api/serverpanel/groups?root=" + encodeURIComponent(root));
    if (seq !== S.groupsReqSeq) return null;
    const oldRoot = S.groupsRoot;
    const pathChanged = !!oldRoot && !samePath(oldRoot, res.root);
    S.groupsRoot = res.root || root;
    S.groups = Array.isArray(res.groups) ? res.groups : [];
    if (res.default) S.defaultGroupsRoot = res.default;
    if (pathChanged && !opts.keepSelection) {
      S.selectedGroups.clear();
      resetUnlock(true);
    }
    const removed = pruneSelection();
    if (S.cfg) S.cfg.groupsRoot = S.groupsRoot;
    byId("spGroupsRoot").value = S.groupsRoot;
    byId("spDashGroupsRoot").value = S.groupsRoot;
    renderGroupOptions();
    renderLocalGroups();
    updateImportButton();
    let msg = "";
    let cls = "";
    if (!opts.silent) {
      msg = S.groups.length ? `已读取 ${S.groups.length} 个账号组` : "这个路径下没有找到账号组";
      cls = S.groups.length ? "ok" : "";
      if (pathChanged && !opts.keepSelection) msg += "；路径已更改，原来选择的账号组已清空";
    }
    if (removed.length) {
      msg = (msg ? msg + "；" : "") + `当前不可用或已不存在的账号组已从选择中移除：${removed.join("、")}`;
      cls = "err";
    }
    if (msg) setGroupsStatus(msg, cls);
    return res;
  }

  function serverHostForProbe() {
    if (S.formServerId && findServer(S.formServerId)) return findServer(S.formServerId).host;
    return (byId("spServerHost").value || "").trim();
  }

  function collectFormProfile() {
    const host = (byId("spServerHost").value || "").trim();
    const user = (byId("spServerUser").value || "").trim() || "root";
    const existing = S.formServerId ? findServer(S.formServerId) : null;
    if (S.adding || !existing) {
      if (!host) throw new Error("请填写服务器 IP");
      if (/\s/.test(host)) throw new Error("服务器 IP 不要包含空格");
    } else {
      if (!existing.host && !host) throw new Error("服务器 IP 不能为空");
    }
    let daily = (byId("spDailyAt").value || "").trim() || "01:00";
    const dm = /^(\d{1,2}):(\d{2})$/.exec(daily);
    if (!dm || Number(dm[1]) > 23 || Number(dm[2]) > 59) {
      throw new Error("每日开跑时间请用 HH:MM 格式，例如 01:00");
    }
    daily = String(Number(dm[1])).padStart(2, "0") + ":" + dm[2];
    const remember = byId("spRememberPassword").checked;
    const password = remember ? byId("spServerPassword").value : "";
    const id = S.formServerId || newId();
    S.formServerId = id;
    const profile = {
      id,
      host: host || existing?.host || "",
      user,
      rememberPassword: remember,
      password,
      groups: selectedGroupList(),
      primaryGroup: existing?.primaryGroup || "",
      bot: {
        debox: {
          appKey: byId("spDeboxKey").value.trim(),
          chatId: byId("spDeboxChat").value.trim(),
          chatType: "private",
        },
        telegram: {
          token: byId("spTgToken").value.trim(),
          chatId: byId("spTgChat").value.trim(),
        },
      },
      dailyAt: daily,
      createdAt: existing?.createdAt || 0,
      lastDeployAt: existing?.lastDeployAt || 0,
    };
    return {
      profile,
      groupsRoot: (byId("spGroupsRoot").value || "").trim() || S.groupsRoot,
      resultsDir: (byId("spResultsDir").value || "").trim(),
    };
  }

  async function ensureGroupsRootRead() {
    const p = (byId("spGroupsRoot").value || "").trim();
    if (!p) throw new Error("请填写账号组路径");
    if (samePath(p, S.groupsRoot)) return;
    await loadGroups(p, { keepSelection: false, silent: false });
    throw new Error("账号组路径已更改并重新读取，请重新选择账号组后再继续");
  }

  async function saveFormConfig(opts = {}) {
    await ensureGroupsRootRead();
    const info = collectFormProfile();
    const base = S.cfg || normalizeConfig({});
    const servers = (base.servers || []).slice();
    const idx = servers.findIndex((s) => s.id === info.profile.id);
    if (idx >= 0) servers[idx] = info.profile;
    else servers.push(info.profile);
    const payload = {
      version: base.version || 1,
      onboardingDone: !!base.onboardingDone,
      activeServerId: info.profile.id,
      groupsRoot: info.groupsRoot,
      resultsDir: info.resultsDir,
      servers,
    };
    const res = await api("/api/serverpanel/config", payload);
    S.cfg = normalizeConfig(res.config);
    S.groupsRoot = S.cfg.groupsRoot || S.defaultGroupsRoot || S.groupsRoot;
    S.formServerId = info.profile.id;
    byId("spServerHost").value = info.profile.host;
    syncGlobalFields();
    renderSetupServerSelector();
    updateCancelVisibility();
    if (!opts.silent) {
      appToast("设置已保存");
      setStatus("spProbeStatus", "");
    }
    return info.profile.id;
  }

  async function verifyUnlock() {
    try {
      await ensureGroupsRootRead();
    } catch (err) {
      setUnlockStatus((err?.message || err) || "读取账号组失败", "err");
      return false;
    }
    const groups = selectedGroupList();
    if (!groups.length) {
      setUnlockStatus("请先选择账号组", "err");
      return false;
    }
    const pw = byId("spUnlockPassword").value;
    if (!pw) {
      setUnlockStatus("请填写账号解锁密码", "err");
      byId("spUnlockPassword").focus();
      return false;
    }
    const seq = ++S.unlockSeq;
    setUnlockStatus("正在验证解锁密码，请稍候…");
    try {
      const res = await api("/api/serverpanel/verify", {
        root: S.groupsRoot,
        groups,
        password: pw,
      });
      if (seq !== S.unlockSeq) return false;
      if (!res.ok) {
        const failed = (res.results || []).filter((x) => !x.ok).map((x) => x.group);
        setUnlockStatus("验证失败：" + (failed.join("、") || "密码不正确"), "err");
        return false;
      }
      S.unlockVerified = true;
      S.unlockValue = pw;
      lockUnlock();
      setUnlockStatus(`验证通过（${groups.length} 个账号组）。密码已锁定；部署时才会使用并上传到服务器。`, "ok");
      return true;
    } catch (err) {
      if (seq === S.unlockSeq) setUnlockStatus("验证失败：" + (err?.message || err), "err");
      return false;
    }
  }

  function updateBusyUi() {
    for (const id of ["spSaveBtn", "spDeployBtn", "spProbeBtn", "spBotTestBtn"]) {
      const el = byId(id);
      if (el) el.disabled = !!S.busy;
    }
  }

  async function streamDeploy(serverId) {
    const logWrap = byId("spDeployLogWrap");
    const logEl = byId("spDeployLog");
    const label = byId("spDeployLogLabel");
    logWrap.hidden = false;
    if (label) label.textContent = "部署日志";
    logEl.textContent = "";
    const append = (s) => {
      logEl.textContent += s + "\n";
      logEl.scrollTop = logEl.scrollHeight;
      logWrap.scrollIntoView({ block: "nearest", behavior: "smooth" });
    };
    const resp = await fetch("/api/serverpanel/deploy", {
      method: "POST",
      headers: { "Content-Type": "application/json", "X-Token": TOKEN },
      body: JSON.stringify({
        serverId,
        password: byId("spServerPassword").value,
        unlockPassword: S.unlockValue,
      }),
    });
    if (!resp.ok) {
      let msg = "HTTP " + resp.status;
      try {
        const j = await resp.json();
        if (j.error) msg = j.error;
      } catch (_) {}
      throw new Error(msg);
    }
    let final = null;
    const handleLine = (line) => {
      line = line.trim();
      if (!line) return;
      let obj;
      try {
        obj = JSON.parse(line);
      } catch (_) {
        append(line);
        return;
      }
      if (obj.log) append(obj.log);
      if (obj.done) final = obj;
    };
    if (resp.body && resp.body.getReader) {
      const reader = resp.body.getReader();
      const dec = new TextDecoder();
      let buf = "";
      for (;;) {
        const { value, done } = await reader.read();
        if (done) break;
        buf += dec.decode(value, { stream: true });
        let pos;
        while ((pos = buf.indexOf("\n")) >= 0) {
          handleLine(buf.slice(0, pos));
          buf = buf.slice(pos + 1);
        }
      }
      buf += dec.decode();
      if (buf.trim()) handleLine(buf);
    } else {
      const text = await resp.text();
      for (const line of text.split("\n")) handleLine(line);
    }
    if (!final) throw new Error("部署连接中断，没有收到最终结果");
    if (final.steps && final.steps.length) {
      for (const st of final.steps) {
        if (!st.ok) append(`失败步骤：${st.name}${st.out ? " — " + st.out : ""}`);
      }
    }
    if (final.error) throw new Error(final.error);
    return final;
  }

  async function startDeploy() {
    if (S.busy) return;
    const groupCount = selectedGroupList().length;
    const warning = groupCount
      ? `将上传 ${groupCount} 个账号组，替换服务器上的 TangBot 程序、配置和推送设置，并重启服务。未选中的服务器现有账号组会被移到 disabled-groups 停用（不会直接删除）。继续吗？`
      : "当前没有选择账号组。部署后服务器上将没有可运行的账号组；服务器上现有的账号组都会被移到 disabled-groups 停用（不会直接删除）。继续吗？";
    if (!(await appConfirm(warning))) return;
    setStatus("spProbeStatus", "正在部署…");
    S.busy = true;
    updateBusyUi();
    try {
      const id = await saveFormConfig({ silent: true });
      const groups = selectedGroupList();
      if (groups.length) {
        if (!S.unlockVerified || !S.unlockValue) {
          setUnlockStatus("部署前需要验证账号解锁密码…");
          const ok = await verifyUnlock();
          if (!ok) throw new Error("账号解锁密码验证未通过，已中止上传");
        }
      }
      const logEl = byId("spDeployLog");
      byId("spDeployLogWrap").hidden = false;
      logEl.textContent = "";
      await streamDeploy(id);
      // 部署成功：清空只在本次运行的密码，重新加载并显示服务器列表/本地账号组列表。
      S.unlockVerified = false;
      S.unlockValue = "";
      byId("spUnlockPassword").value = "";
      byId("spServerPassword").value = "";
      resetUnlock(true);
      setStatus("spProbeStatus", "");
      await loadPanel();
    } catch (err) {
      const logWrap = byId("spDeployLogWrap");
      const logEl = byId("spDeployLog");
      logWrap.hidden = false;
      logEl.textContent += "\n失败：" + (err?.message || err) + "\n";
      logEl.scrollTop = logEl.scrollHeight;
      appToast("部署失败：" + (err?.message || err));
      setStatus("spProbeStatus", "部署失败：" + (err?.message || err), "err");
    } finally {
      S.busy = false;
      updateBusyUi();
    }
  }

  async function doProbe() {
    if (S.busy) return;
    S.busy = true;
    updateBusyUi();
    const outEl = byId("spProbeOutput");
    try {
      const host = serverHostForProbe();
      if (!host) throw new Error("请先填写服务器 IP");
      let body;
      const saved = S.formServerId ? findServer(S.formServerId) : null;
      if (saved) {
        body = { serverId: saved.id, password: byId("spServerPassword").value };
      } else {
        body = {
          host,
          user: (byId("spServerUser").value || "").trim() || "root",
          password: byId("spServerPassword").value,
        };
      }
      setStatus("spProbeStatus", "正在连接…");
      const res = await api("/api/serverpanel/probe", body);
      if (outEl) {
        outEl.textContent = (res.steps || [])
          .map((s) => `${s.ok ? "✓" : "✗"} ${s.name}：${s.out || ""}`)
          .join("\n");
        outEl.hidden = false;
      }
      setStatus("spProbeStatus", "连接成功", "ok");
    } catch (err) {
      setStatus("spProbeStatus", "连接失败：" + (err?.message || err), "err");
      if (outEl) outEl.hidden = true;
    } finally {
      S.busy = false;
      updateBusyUi();
    }
  }

  function botFromForm() {
    return {
      debox: {
        appKey: byId("spDeboxKey").value.trim(),
        chatId: byId("spDeboxChat").value.trim(),
        chatType: "private",
      },
      telegram: {
        token: byId("spTgToken").value.trim(),
        chatId: byId("spTgChat").value.trim(),
      },
    };
  }

  async function testBot() {
    const b = botFromForm();
    const hasDeboxA = !!(b.debox.appKey || b.debox.chatId);
    const hasTgA = !!(b.telegram.token || b.telegram.chatId);
    if (hasDeboxA && !(b.debox.appKey && b.debox.chatId)) {
      setStatus("spBotStatus", "DeBox 的 App Key 和 Chat ID 要同时填写", "err");
      return;
    }
    if (hasTgA && !(b.telegram.token && b.telegram.chatId)) {
      setStatus("spBotStatus", "Telegram 的 Token 和 Chat ID 要同时填写", "err");
      return;
    }
    if (!hasDeboxA && !hasTgA) {
      setStatus("spBotStatus", "请至少填写一组完整的 DeBox 或 Telegram 配置", "err");
      return;
    }
    setStatus("spBotStatus", "正在发送测试…");
    try {
      await api("/api/serverpanel/bot/test", b);
      setStatus("spBotStatus", "测试推送已发送", "ok");
      appToast("测试推送已发送");
    } catch (err) {
      setStatus("spBotStatus", "测试推送失败：" + (err?.message || err), "err");
    }
  }

  function openExternal(url) {
    const isAndroid = /Android/i.test(navigator.userAgent || "");
    const isWebView = !isAndroid && !!(window.chrome && window.chrome.webview);
    if (isWebView) {
      api("/api/serverpanel/open-url", { url })
        .catch(() => window.open(url, "_blank", "noopener"))
        .then(() => {});
    } else {
      const w = window.open(url, "_blank", "noopener");
      if (!w) appToast("浏览器拦截了新窗口，请手动打开：" + url);
    }
  }

  function openGuide() {
    const isAndroid = /Android/i.test(navigator.userAgent || "");
    const isWebView = !isAndroid && !!(window.chrome && window.chrome.webview);
    if (isWebView) {
      api("/api/serverpanel/open-guide", {}).catch(() => {
        const w = window.open("/bot-guide.html", "_blank", "noopener");
        if (!w) appToast("如果教程没有自动打开，请手动访问 /bot-guide.html");
      });
      return;
    }
    const w = window.open("/bot-guide.html", "_blank", "noopener");
    if (!w) appToast("如果教程没有自动打开，请手动访问 /bot-guide.html");
  }

  async function readGroupsFromInput(inputId, opts = {}) {
    const path = (byId(inputId).value || "").trim();
    if (!path) throw new Error("请填写账号组路径");
    return loadGroups(path, { keepSelection: false, silent: false, ...opts });
  }

  function renderServerCards() {
    const box = byId("spServerCards");
    if (!box) return;
    const servers = S.cfg?.servers || [];
    if (!servers.length) {
      box.innerHTML = '<div class="sp-empty">还没有服务器。</div>';
      return;
    }
    const activeId = activeServerId();
    let html = '<div class="sp-card-list">';
    for (const s of servers) {
      const groups = Array.isArray(s.groups) ? s.groups : [];
      const b = normalizeBot(s.bot);
      const channels = [];
      if (b.debox.appKey && b.debox.chatId) channels.push("DeBox");
      if (b.telegram.token && b.telegram.chatId) channels.push("Telegram");
      const when = s.lastDeployAt
        ? new Date(s.lastDeployAt * 1000).toLocaleString("zh-CN", { hour12: false })
        : "未部署";
      const meta = [];
      if (s.user) meta.push("SSH " + s.user);
      meta.push(groups.length ? `账号组 ${groups.length} 个` : "未选账号组");
      if (s.primaryGroup) meta.push("主组 " + s.primaryGroup);
      meta.push(channels.length ? "推送 " + channels.join(" / ") : "未配置推送");
      meta.push("最后部署 " + when);
      const primary = s.primaryGroup || "";
      html += `<div class="sp-card ${s.id === activeId ? "active" : ""}">
        <div class="sp-card-head">
          <div class="sp-card-host">${esc(s.host)}</div>
          <div class="dim">${esc(s.user || "root")}@${esc(s.host)}</div>
        </div>
        <div class="sp-card-meta">${meta.map((x) => `<span>${esc(x)}</span>`).join("")}${
          groups.length
            ? `<div>${groups
                .map((g) => esc(g) + (g === primary ? "（主组）" : ""))
                .join("、")}</div>`
            : ""
        }</div>
        <div class="sp-card-actions">
          <button type="button" data-action="status" data-server="${esc(s.id)}">状态</button>
          <button type="button" data-action="start" data-server="${esc(s.id)}">启动</button>
          <button type="button" data-action="stop" data-server="${esc(s.id)}">停止</button>
          <button type="button" data-action="restart" data-server="${esc(s.id)}">重启</button>
          <button type="button" data-action="update" data-server="${esc(s.id)}">更新程序</button>
          <button type="button" data-action="pull" data-server="${esc(s.id)}">拉取结果</button>
          <button type="button" data-action="logs" data-server="${esc(s.id)}">日志</button>
          <button type="button" data-action="edit" data-server="${esc(s.id)}">编辑</button>
        </div>
      </div>`;
    }
    html += "</div>";
    box.innerHTML = html;
  }

  function renderDashServerSelect() {
    const wrap = byId("spDashServerPickWrap");
    const sel = byId("spDashServerPick");
    const servers = S.cfg?.servers || [];
    if (servers.length > 1) {
      wrap.hidden = false;
      sel.innerHTML = "";
      for (const s of servers) {
        const o = document.createElement("option");
        o.value = s.id;
        o.textContent = s.host;
        sel.appendChild(o);
      }
      sel.value = activeServerId();
    } else {
      wrap.hidden = true;
    }
  }

  function renderLocalGroups() {
    const box = byId("spLocalGroups");
    if (!box) return;
    const groups = S.groups || [];
    if (!groups.length) {
      box.innerHTML = '<div class="sp-empty">这个路径下没有账号组。可以在上面的路径里读取，或点“新建账号组”。</div>';
      return;
    }
    const active = getActiveServer();
    const used = new Set(active?.groups || []);
    const primary = active?.primaryGroup || "";
    let html = '<div class="sp-local-list">';
    for (const g of groups) {
      const flags = [];
      if (g.hasKeys === false) flags.push("空组，需先导入账号");
      if (g.hasSettings) flags.push("有设置");
      if (g.hasPlayOnly) flags.push("限号");
      if (used.has(g.name)) flags.push(g.name === primary ? "当前服务器主组" : "当前服务器已选");
      html += `<div class="sp-local-group"><b>${esc(g.name)}</b>${
        flags.length ? `<span class="sp-dim">${esc(flags.join(" · "))}</span>` : ""
      }</div>`;
    }
    html += "</div>";
    box.innerHTML = html;
  }

  function renderDashboard() {
    renderDashServerSelect();
    renderServerCards();
    renderLocalGroups();
    byId("spGroupsRoot").value = S.groupsRoot || "";
    byId("spDashGroupsRoot").value = S.groupsRoot || "";
    byId("spResultsDir").value = S.cfg?.resultsDir || "";
    byId("spDashResultsDir").value = S.cfg?.resultsDir || "";
    syncResultsHints();
  }

  function showOutput(title, text) {
    const panel = byId("spOutputPanel");
    if (!panel) return;
    byId("spOutputTitle").textContent = title || "操作输出";
    byId("spOutput").textContent = text || "";
    panel.hidden = false;
    panel.scrollIntoView({ block: "nearest", behavior: "smooth" });
  }

  function prettyJson(text) {
    if (!text) return "";
    try {
      return JSON.stringify(JSON.parse(text), null, 2);
    } catch (_) {
      return text;
    }
  }

  async function showServerStatus(serverId) {
    showOutput("状态", "正在读取…");
    try {
      const r = await api("/api/serverpanel/status", { serverId, password: "" });
      const lines = [];
      lines.push(`服务状态：${r.active || "未知"}${r.sub ? " / " + r.sub : ""}`);
      if (r.since) lines.push("启动时间：" + r.since);
      if (r.resources) lines.push("资源：\n" + r.resources);
      if (r.health) lines.push("健康接口：\n" + prettyJson(r.health));
      if (r.daily) lines.push("每日状态：\n" + prettyJson(r.daily));
      if (r.logs) lines.push("最近日志：\n" + r.logs);
      if (!r.health) lines.push("健康接口：没有读到（可能尚未解锁或令牌文件不存在）");
      showOutput("状态", lines.join("\n\n"));
    } catch (err) {
      showOutput("状态", "读取失败：" + (err?.message || err));
      appToast("读取状态失败：" + (err?.message || err));
    }
  }

  async function pullServerResults(serverId) {
    showOutput("拉取结果", "正在拉取服务器上的结果文件…");
    try {
      const dest = (byId("spDashResultsDir").value || "").trim();
      const r = await api("/api/serverpanel/pull-results", { serverId, password: "", dest });
      const lines = [];
      lines.push(`保存目录：${r.dest}`);
      lines.push(`文件数：${r.count}`);
      for (const f of r.files || []) {
        lines.push(`✓ ${f.local}（${f.bytes} 字节）`);
      }
      if (!r.count) lines.push("服务器上还没有可拉取的结果文件。");
      for (const e of r.errors || []) lines.push("✗ " + e);
      showOutput("拉取结果", lines.join("\n"));
      appToast(r.count ? `已拉取 ${r.count} 个文件` : "没有找到结果文件");
    } catch (err) {
      showOutput("拉取结果", "拉取失败：" + (err?.message || err));
      appToast("拉取失败：" + (err?.message || err));
    }
  }

  async function runServerAction(serverId, action) {
    if (action === "stop") {
      if (!(await appConfirm("确定停止这台服务器上的 TangBot 服务吗？"))) return;
    }
    if (action === "restart") {
      if (!(await appConfirm("确定重启这台服务器上的 TangBot 服务吗？"))) return;
    }
    if (action === "update") {
      if (!(await appConfirm("将下载最新服务器程序并重启服务。继续吗？"))) return;
    }
    const titles = {
      start: "启动服务",
      stop: "停止服务",
      restart: "重启服务",
      update: "更新程序",
      logs: "服务日志",
    };
    const title = titles[action] || "操作";
    showOutput(title, "正在执行…");
    try {
      const r = await api("/api/serverpanel/action", { serverId, password: "", action });
      showOutput(title, (r.out || "").trim() || "完成");
      if (action === "start" || action === "stop" || action === "restart" || action === "update") {
        appToast(title + "完成");
      }
    } catch (err) {
      showOutput(title, "执行失败：" + (err?.message || err));
      appToast(title + "失败：" + (err?.message || err));
    }
  }

  async function createGroup(root, name) {
    name = (name || "").trim();
    if (!name) throw new Error("请填写新账号组名称");
    const r = await api("/api/serverpanel/groups/create", { root, name });
    await loadGroups(S.groupsRoot, { keepSelection: true, silent: true });
    setGroupsStatus(
      `已创建账号组「${r.group}」。它目前是空组，请先导入账号后再重新读取；本地设置页可以导入账号。`,
      "ok",
    );
    setStatus("spProbeStatus", "");
    return r;
  }

  async function importSelectedToLocal() {
    const groups = selectedGroupList();
    if (!groups.length) {
      setGroupsStatus("请先选择要导入的账号组", "err");
      return;
    }
    if (!(await appConfirm(`把选中的 ${groups.length} 个账号组复制到本机默认账号组目录吗？同名已有账号组不会被覆盖。`))) return;
    try {
      const r = await api("/api/serverpanel/groups/import", { root: S.groupsRoot, groups });
      const good = (r.results || []).filter((x) => x.ok).length;
      const bad = (r.results || []).filter((x) => !x.ok);
      if (good > 0) {
        S.groupsRoot = r.root;
        byId("spGroupsRoot").value = S.groupsRoot;
        byId("spDashGroupsRoot").value = S.groupsRoot;
        await loadGroups(S.groupsRoot, { keepSelection: true, silent: true });
      }
      let msg = good > 0 ? `已导入 ${good} 个账号组到本机，并切换到默认账号组目录` : "没有导入任何账号组";
      if (bad.length) msg += "；跳过：" + bad.map((x) => x.group + "（" + (x.error || "失败") + "）").join("、");
      setGroupsStatus(msg, bad.length ? "err" : "ok");
      appToast(msg);
    } catch (err) {
      setGroupsStatus("导入失败：" + (err?.message || err), "err");
      appToast("导入失败：" + (err?.message || err));
    }
  }

  async function probeButton() {
    await doProbe();
  }

  function enterSetupForExisting(id) {
    const profile = findServer(id);
    if (!profile) {
      appToast("找不到服务器配置");
      return;
    }
    S.adding = false;
    S.formServerId = profile.id;
    showSetupView();
    fillFormFromProfile(profile);
    syncGlobalFields();
    renderSetupServerSelector();
    renderGroupOptions();
    try {
      byId("tab-server").scrollIntoView({ block: "start", behavior: "smooth" });
    } catch (_) {}
  }

  function enterSetupForNew() {
    S.adding = true;
    S.formServerId = "";
    showSetupView();
    clearFormForNew();
    syncGlobalFields();
    renderSetupServerSelector();
    renderGroupOptions();
    try {
      byId("tab-server").scrollIntoView({ block: "start", behavior: "smooth" });
    } catch (_) {}
  }

  async function loadPanel() {
    if (S.loading) return S.loading;
    S.loading = (async () => {
      const st = await api("/api/serverpanel/state");
      S.cfg = normalizeConfig(st.config);
      S.defaults = st;
      S.defaultGroupsRoot = st.defaultGroupsRoot || "";
      S.defaultResultsDir = st.defaultResultsDir || "";
      S.groupsRoot = S.cfg.groupsRoot || st.groupsRoot || S.defaultGroupsRoot;
      S.cfg.groupsRoot = S.groupsRoot;
      // 选择视图。初始载入时按 onboardingDone 决定；服务器面板已经完成设置则直接看列表。
      if (S.cfg.onboardingDone && (S.cfg.servers || []).length) {
        showDashView();
        renderDashboard();
      } else {
        showSetupView();
        if ((S.cfg.servers || []).length) {
          let profile = findServer(S.formServerId) || findServer(S.cfg.activeServerId) || S.cfg.servers[0];
          fillFormFromProfile(profile);
        } else {
          clearFormForNew();
        }
        syncGlobalFields();
      }
      try {
        await loadGroups(S.groupsRoot, { keepSelection: true, silent: true });
      } catch (err) {
        setGroupsStatus("读取账号组失败：" + (err?.message || err), "err");
      }
      try {
        await fetchKeyInfo();
      } catch (_) {}
      if (S.view === "setup") {
        renderSetupServerSelector();
        renderGroupOptions();
        updateCancelVisibility();
      } else {
        renderDashboard();
      }
      S.loaded = true;
    })();
    try {
      await S.loading;
    } finally {
      S.loading = null;
    }
  }

  async function refreshPanel() {
    try {
      if (!S.loaded) return await loadPanel();
      if (S.view === "dash") return await loadPanel();
      // 正在编辑表单时，切回服务器标签不覆盖未保存的内容。
    } catch (err) {
      appToast("读取服务器面板失败：" + (err?.message || err));
    }
  }

  window.spRefresh = refreshPanel;

  // ------------------------- 事件绑定 -------------------------

  document.querySelectorAll(".sp-eye[data-eye]").forEach((btn) => {
    btn.addEventListener("click", () => {
      const input = byId(btn.dataset.eye);
      if (!input) return;
      const show = input.type === "password";
      input.type = show ? "text" : "password";
      btn.textContent = show ? "隐藏" : "👁";
      btn.title = show ? "隐藏密码" : "显示密码";
    });
  });

  byId("spServerPick")?.addEventListener("change", (ev) => {
    const v = ev.target.value;
    if (v === "__new__") {
      S.adding = true;
      S.formServerId = "";
      clearFormForNew();
      renderSetupServerSelector();
      renderGroupOptions();
      return;
    }
    const p = findServer(v);
    if (!p) return;
    S.adding = false;
    S.formServerId = p.id;
    fillFormFromProfile(p);
    syncGlobalFields();
    renderGroupOptions();
  });

  byId("spAddServerOne")?.addEventListener("click", () => {
    S.adding = true;
    S.formServerId = "";
    clearFormForNew();
    syncGlobalFields();
    renderSetupServerSelector();
    renderGroupOptions();
  });

  byId("spAddServerBtn")?.addEventListener("click", enterSetupForNew);
  byId("spCancelEditBtn")?.addEventListener("click", () => {
    if (S.busy) return;
    if (!(S.cfg?.onboardingDone && (S.cfg?.servers || []).length)) return;
    S.unlockVerified = false;
    S.unlockValue = "";
    byId("spUnlockPassword").value = "";
    byId("spServerPassword").value = "";
    resetUnlock(true);
    showDashView();
    renderDashboard();
  });

  byId("spAliyunBtn")?.addEventListener("click", () => openExternal("https://www.aliyun.com/product/swas"));
  byId("spBotGuideBtn")?.addEventListener("click", openGuide);
  byId("spGetKeyBtn")?.addEventListener("click", async () => {
    try {
      await fetchKeyInfo();
      appToast("已获取本机公钥");
    } catch (err) {
      appToast("获取失败：" + (err?.message || err));
    }
  });
  byId("spCopyKeyBtn")?.addEventListener("click", async () => {
    const pub = byId("spPublicKey").value;
    if (!pub) {
      appToast("还没有公钥可复制");
      return;
    }
    try {
      await copyAddress(pub);
      copyNotice("公钥已复制");
    } catch (err) {
      appToast("复制失败：" + (err?.message || err));
    }
  });

  byId("spLoadGroupsBtn")?.addEventListener("click", async () => {
    try {
      await readGroupsFromInput("spGroupsRoot");
    } catch (err) {
      setGroupsStatus("读取失败：" + (err?.message || err), "err");
    }
  });
  byId("spDashLoadGroups")?.addEventListener("click", async () => {
    try {
      const res = await readGroupsFromInput("spDashGroupsRoot");
      if (S.cfg && res) {
        S.cfg.groupsRoot = S.groupsRoot;
        try {
          const saved = await api("/api/serverpanel/config", S.cfg);
          S.cfg = normalizeConfig(saved.config);
          S.groupsRoot = S.cfg.groupsRoot || S.groupsRoot;
          syncGlobalFields();
          renderDashboard();
        } catch (e) {
          appToast("读取成功，但保存路径失败：" + (e?.message || e));
        }
      }
    } catch (err) {
      appToast("读取账号组失败：" + (err?.message || err));
    }
  });
  byId("spDashRefreshGroups")?.addEventListener("click", async () => {
    try {
      await readGroupsFromInput("spDashGroupsRoot");
      renderDashboard();
    } catch (err) {
      appToast("刷新账号组失败：" + (err?.message || err));
    }
  });
  byId("spGroupToggle")?.addEventListener("click", () => {
    const menu = byId("spGroupMenu");
    const toggle = byId("spGroupToggle");
    const opening = menu.hidden;
    menu.hidden = !opening;
    toggle.setAttribute("aria-expanded", opening ? "true" : "false");
  });
  document.addEventListener("click", (ev) => {
    if (!ev.target || !ev.target.closest) return;
    if (!ev.target.closest(".sp-group-picker")) closeGroupMenu();
  });
  document.addEventListener("keydown", (ev) => {
    if (ev.key === "Escape") closeGroupMenu();
  });
  byId("spGroupAll")?.addEventListener("change", (ev) => selectAllGroups(ev.target.checked));
  byId("spGroupOptions")?.addEventListener("change", applySelectionFromOptions);

  byId("spNewGroupBtn")?.addEventListener("click", () => {
    byId("spNewGroupRow").hidden = false;
    byId("spNewGroupName").focus();
  });
  byId("spNewGroupCancel")?.addEventListener("click", () => {
    byId("spNewGroupRow").hidden = true;
    byId("spNewGroupName").value = "";
  });
  byId("spNewGroupCreate")?.addEventListener("click", async () => {
    try {
      await createGroup(S.groupsRoot, byId("spNewGroupName").value);
      byId("spNewGroupRow").hidden = true;
      byId("spNewGroupName").value = "";
    } catch (err) {
      setGroupsStatus("创建失败：" + (err?.message || err), "err");
      appToast("创建失败：" + (err?.message || err));
    }
  });
  byId("spImportGroupsBtn")?.addEventListener("click", importSelectedToLocal);
  byId("spVerifyUnlockBtn")?.addEventListener("click", verifyUnlock);
  byId("spUnlockResetBtn")?.addEventListener("click", () => {
    resetUnlock(true);
    byId("spUnlockPassword").focus();
  });
  byId("spBotTestBtn")?.addEventListener("click", testBot);
  byId("spProbeBtn")?.addEventListener("click", probeButton);

  byId("spSaveBtn")?.addEventListener("click", async () => {
    if (S.busy) return;
    S.busy = true;
    updateBusyUi();
    try {
      await saveFormConfig();
      setStatus("spProbeStatus", "设置已保存", "ok");
    } catch (err) {
      appToast("保存失败：" + (err?.message || err));
      setStatus("spProbeStatus", "保存失败：" + (err?.message || err), "err");
    } finally {
      S.busy = false;
      updateBusyUi();
    }
  });
  byId("spDeployBtn")?.addEventListener("click", startDeploy);

  // 仪表板
  byId("spDashServerPick")?.addEventListener("change", async (ev) => {
    if (!S.cfg) return;
    S.cfg.activeServerId = ev.target.value;
    renderServerCards();
    renderLocalGroups();
    try {
      const saved = await api("/api/serverpanel/config", S.cfg);
      S.cfg = normalizeConfig(saved.config);
      S.groupsRoot = S.cfg.groupsRoot || S.groupsRoot;
      syncGlobalFields();
      renderDashboard();
    } catch (err) {
      appToast("切换服务器失败：" + (err?.message || err));
    }
  });
  byId("spDashSaveResults")?.addEventListener("click", async () => {
    try {
      S.cfg.resultsDir = (byId("spDashResultsDir").value || "").trim();
      const saved = await api("/api/serverpanel/config", S.cfg);
      S.cfg = normalizeConfig(saved.config);
      S.groupsRoot = S.cfg.groupsRoot || S.groupsRoot;
      syncGlobalFields();
      renderDashboard();
      appToast("结果保存目录已保存");
    } catch (err) {
      appToast("保存失败：" + (err?.message || err));
    }
  });
  byId("spOutputClose")?.addEventListener("click", () => {
    byId("spOutputPanel").hidden = true;
  });
  byId("spDashNewGroupBtn")?.addEventListener("click", () => {
    byId("spDashNewGroupRow").hidden = false;
    byId("spDashNewGroupName").focus();
  });
  byId("spDashNewGroupCancel")?.addEventListener("click", () => {
    byId("spDashNewGroupRow").hidden = true;
    byId("spDashNewGroupName").value = "";
  });
  byId("spDashNewGroupCreate")?.addEventListener("click", async () => {
    try {
      await createGroup(S.groupsRoot, byId("spDashNewGroupName").value);
      byId("spDashNewGroupRow").hidden = true;
      byId("spDashNewGroupName").value = "";
      showOutput("新建账号组", "已创建空组。请到本地「设置」导入账号；导入后回到这里刷新。");
    } catch (err) {
      appToast("创建账号组失败：" + (err?.message || err));
    }
  });

  byId("spServerCards")?.addEventListener("click", async (ev) => {
    const btn = ev.target && ev.target.closest ? ev.target.closest("button[data-action]") : null;
    if (!btn) return;
    const serverId = btn.dataset.server;
    const action = btn.dataset.action;
    if (action === "edit") {
      enterSetupForExisting(serverId);
      return;
    }
    if (action === "status") {
      await showServerStatus(serverId);
      return;
    }
    if (action === "pull") {
      await pullServerResults(serverId);
      return;
    }
    await runServerAction(serverId, action);
  });

  byId("spServerHost")?.addEventListener("keydown", (ev) => {
    if (ev.key === "Enter") ev.preventDefault();
  });
  byId("spUnlockPassword")?.addEventListener("keydown", (ev) => {
    if (ev.key === "Enter") {
      ev.preventDefault();
      verifyUnlock();
    }
  });
  byId("spGroupsRoot")?.addEventListener("keydown", (ev) => {
    if (ev.key === "Enter") {
      ev.preventDefault();
      byId("spLoadGroupsBtn")?.click();
    }
  });
  byId("spDashGroupsRoot")?.addEventListener("keydown", (ev) => {
    if (ev.key === "Enter") {
      ev.preventDefault();
      byId("spDashLoadGroups")?.click();
    }
  });

  // 供其他脚本/调试明确调用。
  window.spPanelLoaded = () => S.loaded;
})();

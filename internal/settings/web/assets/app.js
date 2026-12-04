// goodlna settings page. Talks to the Go app on 127.0.0.1; every API call
// carries the per-run token from the <meta> tag.
"use strict";

const token = document.querySelector('meta[name="goodlna-token"]').content;
const $ = (id) => document.getElementById(id);

async function api(method, path, body) {
  const res = await fetch(path, {
    method,
    headers: { "X-Goodlna-Token": token, "Content-Type": "application/json" },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  let data = null;
  try { data = await res.json(); } catch { /* empty or non-JSON body */ }
  if (!res.ok) {
    throw new Error((data && data.error) || `请求失败（${res.status}）`);
  }
  return data;
}

// ---- form <-> config ----------------------------------------------------

let dirty = false;
let lastState = null;

function setDirty(v) {
  dirty = v;
  $("save").disabled = !v;
  if (v) setMsg("有未保存的修改", "");
}

function setMsg(text, kind) {
  const m = $("save-msg");
  m.textContent = text;
  m.className = kind;
}

function shareRow(share, missing) {
  const li = document.createElement("li");

  const path = document.createElement("input");
  path.type = "text";
  path.className = "share-path";
  path.value = share.path;
  path.setAttribute("aria-label", "文件夹路径");
  path.autocomplete = "off";

  const name = document.createElement("input");
  name.type = "text";
  name.className = "share-name";
  name.value = share.name || "";
  name.placeholder = "显示名（可选）";
  name.setAttribute("aria-label", "在电视上显示的文件夹名");
  name.autocomplete = "off";

  const del = document.createElement("button");
  del.type = "button";
  del.textContent = "移除";
  del.setAttribute("aria-label", `移除 ${share.path}`);
  del.addEventListener("click", () => {
    li.remove();
    updateSharesEmpty();
    setDirty(true);
  });

  li.append(path, name, del);
  if (missing) {
    path.setAttribute("aria-invalid", "true");
    const p = document.createElement("span");
    p.className = "missing";
    p.textContent = "这个文件夹现在无法访问，已暂时跳过。";
    li.append(p);
  }
  return li;
}

function updateSharesEmpty() {
  $("shares-empty").hidden = $("shares").children.length > 0;
}

function fillForm(cfg, status) {
  $("mediaServer").checked = cfg.mediaServer;
  $("name").value = cfg.name;
  const missing = new Set((status.warnings || []).filter((w) => w.startsWith("共享目录")));
  const list = $("shares");
  list.replaceChildren(...cfg.shares.map((s) =>
    shareRow(s, [...missing].some((w) => w.includes(`"${s.path}"`)))));
  updateSharesEmpty();
  $("rendererEnabled").checked = cfg.renderer.enabled;
  $("rendererName").value = cfg.renderer.name;
  $("fullscreen").checked = cfg.renderer.fullscreen;
  $("volume").value = cfg.renderer.volume;
  $("volume-out").textContent = cfg.renderer.volume;
  $("mpv").value = cfg.renderer.mpv;
  $("port").value = cfg.port;
  setDirty(false);
}

function readForm() {
  const shares = [...$("shares").children].map((li) => ({
    path: li.querySelector(".share-path").value.trim(),
    name: li.querySelector(".share-name").value.trim(),
  })).filter((s) => s.path);
  return {
    mediaServer: $("mediaServer").checked,
    name: $("name").value.trim(),
    port: Number($("port").value),
    shares,
    renderer: {
      enabled: $("rendererEnabled").checked,
      name: $("rendererName").value.trim(),
      fullscreen: $("fullscreen").checked,
      volume: Number($("volume").value),
      mpv: $("mpv").value.trim(),
    },
  };
}

function addShare(path) {
  path = path.trim();
  if (!path) return;
  const exists = [...$("shares").querySelectorAll(".share-path")]
    .some((i) => i.value.trim().toLowerCase() === path.toLowerCase());
  if (exists) {
    setMsg("这个文件夹已经在列表里了", "error");
    return;
  }
  $("shares").append(shareRow({ path, name: "" }, false));
  updateSharesEmpty();
  if (!$("mediaServer").checked) $("mediaServer").checked = true;
  setDirty(true);
}

// ---- status ---------------------------------------------------------------

function renderStatus(state) {
  const st = state.status;
  $("version").textContent = `版本 ${state.version}`;

  const pill = $("status-pill");
  if (st.error) {
    pill.textContent = "出错";
    pill.className = "pill err";
  } else if (st.running) {
    pill.textContent = "运行中";
    pill.className = "pill ok";
  } else {
    pill.textContent = "未运行";
    pill.className = "pill";
  }

  const err = $("status-error");
  err.hidden = !st.error;
  err.textContent = st.error || "";

  const warns = $("status-warnings");
  const list = st.warnings || [];
  warns.hidden = list.length === 0;
  warns.replaceChildren(...list.map((w) => {
    const li = document.createElement("li");
    li.textContent = w;
    return li;
  }));

  const ifaces = st.ifaces || [];
  $("status-ifaces").textContent = ifaces.length
    ? ifaces.map((i) => `${i.name}（${i.ip}）`).join("、")
    : "—";
  $("status-server").textContent = st.server
    ? `“${st.server.name}”已共享，端口 ${st.port}`
    : "未开启";
  $("status-renderer").textContent = st.renderer
    ? `“${st.renderer.name}”等待投屏（mpv：${st.renderer.mpv}）`
    : "未开启";
  $("status-selfcheck").textContent = {
    ok: "通过：本机能发现自己",
    failed: "失败：本机收不到自己的广播，检查代理的 TUN 模式",
    pending: "检查中…",
  }[st.selfCheck] || "—";

  $("firewall-hint").textContent = state.firewallHint;
  $("config-path").textContent = state.configPath;
  $("log-path").textContent = state.logPath;

  $("autostart-box").hidden = state.autostart.managed;
  $("autostart-managed").hidden = !state.autostart.managed;
  $("autostart").checked = state.autostart.enabled;
}

async function refresh(fill) {
  try {
    const state = await api("GET", "/api/state");
    lastState = state;
    renderStatus(state);
    if (fill || !dirty) fillForm(state.config, state.status);
  } catch (e) {
    $("status-pill").textContent = "连接已断开";
    $("status-pill").className = "pill err";
  }
}

// ---- logs -----------------------------------------------------------------

let logSeq = 0;

async function pollLogs() {
  try {
    const { lines, next } = await api("GET", `/api/logs?since=${logSeq}`);
    logSeq = next;
    if (lines.length) {
      const box = $("logs");
      const atBottom = box.scrollHeight - box.scrollTop - box.clientHeight < 24;
      box.append(document.createTextNode(lines.join("\n") + "\n"));
      if (atBottom) box.scrollTop = box.scrollHeight;
    }
  } catch { /* the status poll reports disconnection */ }
}

// ---- events ---------------------------------------------------------------

$("settings").addEventListener("input", (e) => {
  if (e.target.id === "manual-path" || e.target.id === "autostart") return;
  if (e.target.id === "volume") $("volume-out").textContent = e.target.value;
  setDirty(true);
});

$("settings").addEventListener("submit", async (e) => {
  e.preventDefault();
  const cfg = readForm();
  if (!cfg.name) { $("name").focus(); setMsg("媒体库名称不能为空", "error"); return; }
  if (!cfg.renderer.name) { $("rendererName").focus(); setMsg("投屏名称不能为空", "error"); return; }
  if (!(cfg.port >= 1024 && cfg.port <= 65535)) { $("port").focus(); setMsg("端口需要在 1024–65535 之间", "error"); return; }

  $("save").disabled = true;
  setMsg("正在保存并重启服务…", "");
  try {
    const res = await api("PUT", "/api/config", cfg);
    lastState = res.state;
    renderStatus(res.state);
    fillForm(res.state.config, res.state.status);
    if (res.error) setMsg(`已保存，但启动失败：${res.error}`, "error");
    else setMsg("已保存并生效", "ok");
  } catch (err) {
    setMsg(err.message, "error");
    $("save").disabled = false;
  }
});

$("add-folder").addEventListener("click", async () => {
  const btn = $("add-folder");
  btn.disabled = true;
  setMsg("请在弹出的窗口里选择文件夹…", "");
  try {
    const shares = [...$("shares").querySelectorAll(".share-path")];
    const initial = shares.length ? shares[shares.length - 1].value : "";
    const res = await api("POST", "/api/pick-folder", { initial });
    if (res.ok) addShare(res.path);
    else setMsg(dirty ? "有未保存的修改" : "", "");
  } catch (err) {
    setMsg(err.message, "error");
  } finally {
    btn.disabled = false;
  }
});

$("add-manual").addEventListener("click", () => {
  addShare($("manual-path").value);
  $("manual-path").value = "";
});
$("manual-path").addEventListener("keydown", (e) => {
  if (e.key === "Enter") {
    e.preventDefault();
    $("add-manual").click();
  }
});

$("autostart").addEventListener("change", async (e) => {
  try {
    const state = await api("POST", "/api/autostart", { enabled: e.target.checked });
    renderStatus(state);
  } catch (err) {
    e.target.checked = !e.target.checked;
    setMsg(err.message, "error");
  }
});

$("open-startup").addEventListener("click", () => {
  api("POST", "/api/open-startup-settings").catch((err) => setMsg(err.message, "error"));
});

$("copy-firewall").addEventListener("click", async () => {
  try {
    await navigator.clipboard.writeText($("firewall-hint").textContent);
    $("copy-firewall").textContent = "已复制";
    setTimeout(() => { $("copy-firewall").textContent = "复制命令"; }, 2000);
  } catch {
    setMsg("复制失败，请手动选中命令复制", "error");
  }
});

$("clear-logs").addEventListener("click", () => { $("logs").textContent = ""; });

$("quit").addEventListener("click", async () => {
  if (!confirm("退出后，电视和手机将找不到这台电脑。确定退出 GooDLNA？")) return;
  try { await api("POST", "/api/quit"); } catch { /* exiting */ }
  document.body.replaceChildren(Object.assign(document.createElement("p"), {
    textContent: "GooDLNA 已退出，可以关闭这个页面。",
    className: "muted",
  }));
});

window.addEventListener("beforeunload", (e) => {
  if (dirty) e.preventDefault();
});

refresh(true);
pollLogs();
setInterval(() => refresh(false), 3000);
setInterval(pollLogs, 2000);

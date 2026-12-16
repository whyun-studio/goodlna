// goodlna settings page. Talks to the Go app on 127.0.0.1; every API call
// carries the per-run token from the <meta> tag. Texts come from t() in i18n.js.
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
    throw new Error((data && data.error) || t("requestFailed", { status: res.status }));
  }
  return data;
}

// ---- form <-> config ----------------------------------------------------

let dirty = false;
let lastState = null;

function setDirty(v) {
  dirty = v;
  $("save").disabled = !v;
  if (v) setMsg(t("unsaved"), "");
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
  path.setAttribute("aria-label", t("folderPath"));
  path.autocomplete = "off";

  const name = document.createElement("input");
  name.type = "text";
  name.className = "share-name";
  name.value = share.name || "";
  name.placeholder = t("shareNamePlaceholder");
  name.setAttribute("aria-label", t("shareNameLabel"));
  name.autocomplete = "off";

  const del = document.createElement("button");
  del.type = "button";
  del.textContent = t("remove");
  del.setAttribute("aria-label", t("removeLabel", { path: share.path }));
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
    p.textContent = t("folderMissing");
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
  const missing = new Set(status.missingShares || []);
  $("shares").replaceChildren(...cfg.shares.map((s) => shareRow(s, missing.has(s.path))));
  updateSharesEmpty();
  $("rendererEnabled").checked = cfg.renderer.enabled;
  $("rendererName").value = cfg.renderer.name;
  $("fullscreen").checked = cfg.renderer.fullscreen;
  $("volume").value = cfg.renderer.volume;
  $("volume-out").textContent = cfg.renderer.volume;
  $("mpv").value = cfg.renderer.mpv;
  $("mirror").checked = cfg.renderer.mirror;
  $("mirrorBuffer").value = cfg.renderer.mirrorBufferMs;
  showMirrorBuffer();
  $("port").value = cfg.port;
  $("language").value = cfg.language || "";
  setDirty(false);
}

function showMirrorBuffer() {
  $("mirrorBuffer-out").textContent = t("milliseconds", { n: $("mirrorBuffer").value });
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
    language: $("language").value,
    shares,
    renderer: {
      enabled: $("rendererEnabled").checked,
      name: $("rendererName").value.trim(),
      fullscreen: $("fullscreen").checked,
      volume: Number($("volume").value),
      mpv: $("mpv").value.trim(),
      mirror: $("mirror").checked,
      mirrorBufferMs: Number($("mirrorBuffer").value),
    },
  };
}

function addShare(path) {
  path = path.trim();
  if (!path) return;
  const exists = [...$("shares").querySelectorAll(".share-path")]
    .some((i) => i.value.trim().toLowerCase() === path.toLowerCase());
  if (exists) {
    setMsg(t("folderExists"), "error");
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
  $("version").textContent = t("version", { v: state.version });

  const pill = $("status-pill");
  if (st.error) {
    pill.textContent = t("pillError");
    pill.className = "pill err";
  } else if (st.running) {
    pill.textContent = t("pillRunning");
    pill.className = "pill ok";
  } else {
    pill.textContent = t("pillStopped");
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
    ? ifaces.map((i) => t("ifaceItem", i)).join(t("listSep"))
    : "—";
  $("status-server").textContent = st.server
    ? t("serverOn", { name: st.server.name, port: st.port })
    : t("off");
  $("status-renderer").textContent = st.renderer
    ? t("rendererOn", { name: st.renderer.name, mpv: st.renderer.mpv })
    : t("off");
  $("status-selfcheck").textContent = {
    ok: t("checkOk"),
    failed: t("checkFailed"),
    pending: t("checkPending"),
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
    $("status-pill").textContent = t("pillDisconnected");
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
  if (e.target.id === "mirrorBuffer") showMirrorBuffer();
  setDirty(true);
});

$("settings").addEventListener("submit", async (e) => {
  e.preventDefault();
  const cfg = readForm();
  if (!cfg.name) { $("name").focus(); setMsg(t("nameRequired"), "error"); return; }
  if (!cfg.renderer.name) { $("rendererName").focus(); setMsg(t("rendererNameRequired"), "error"); return; }
  if (!(cfg.port >= 1024 && cfg.port <= 65535)) { $("port").focus(); setMsg(t("portRange"), "error"); return; }

  $("save").disabled = true;
  setMsg(t("saving"), "");
  try {
    const res = await api("PUT", "/api/config", cfg);
    lastState = res.state;
    renderStatus(res.state);
    fillForm(res.state.config, res.state.status);
    if (res.error) setMsg(t("savedButFailed", { err: res.error }), "error");
    else if (res.state.lang !== document.documentElement.lang) location.reload(); // language changed
    else setMsg(t("saved"), "ok");
  } catch (err) {
    setMsg(err.message, "error");
    $("save").disabled = false;
  }
});

$("add-folder").addEventListener("click", async () => {
  const btn = $("add-folder");
  btn.disabled = true;
  setMsg(t("pickFolder"), "");
  try {
    const shares = [...$("shares").querySelectorAll(".share-path")];
    const initial = shares.length ? shares[shares.length - 1].value : "";
    const res = await api("POST", "/api/pick-folder", { initial });
    if (res.ok) addShare(res.path);
    else setMsg(dirty ? t("unsaved") : "", "");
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
    $("copy-firewall").textContent = t("copied");
    setTimeout(() => { $("copy-firewall").textContent = t("copyCommand"); }, 2000);
  } catch {
    setMsg(t("copyFailed"), "error");
  }
});

$("clear-logs").addEventListener("click", () => { $("logs").textContent = ""; });

$("quit").addEventListener("click", async () => {
  if (!confirm(t("quitConfirm"))) return;
  try { await api("POST", "/api/quit"); } catch { /* exiting */ }
  document.body.replaceChildren(Object.assign(document.createElement("p"), {
    textContent: t("quitDone"),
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

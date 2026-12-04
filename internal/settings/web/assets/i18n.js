// Settings page texts. The page language comes from <html lang>, which the Go
// app fills in from the "language" setting (or the Windows display language).
// Chinese static texts live in index.html; elements marked data-i18n,
// data-i18n-placeholder or data-i18n-label get the English text here.
"use strict";

const LANG = document.documentElement.lang === "en" ? "en" : "zh";

const MESSAGES = {
  zh: {
    requestFailed: "请求失败（{status}）",
    unsaved: "有未保存的修改",
    folderPath: "文件夹路径",
    shareNamePlaceholder: "显示名（可选）",
    shareNameLabel: "在电视上显示的文件夹名",
    remove: "移除",
    removeLabel: "移除 {path}",
    folderMissing: "这个文件夹现在无法访问，已暂时跳过。",
    folderExists: "这个文件夹已经在列表里了",
    version: "版本 {v}",
    pillError: "出错",
    pillRunning: "运行中",
    pillStopped: "未运行",
    pillDisconnected: "连接已断开",
    ifaceItem: "{name}（{ip}）",
    listSep: "、",
    serverOn: "“{name}”已共享，端口 {port}",
    rendererOn: "“{name}”等待投屏（mpv：{mpv}）",
    off: "未开启",
    checkOk: "通过：本机能发现自己",
    checkFailed: "失败：本机收不到自己的广播，检查代理的 TUN 模式",
    checkPending: "检查中…",
    nameRequired: "媒体库名称不能为空",
    rendererNameRequired: "投屏名称不能为空",
    portRange: "端口需要在 1024–65535 之间",
    saving: "正在保存并重启服务…",
    savedButFailed: "已保存，但启动失败：{err}",
    saved: "已保存并生效",
    pickFolder: "请在弹出的窗口里选择文件夹…",
    copied: "已复制",
    copyCommand: "复制命令",
    copyFailed: "复制失败，请手动选中命令复制",
    quitConfirm: "退出后，电视和手机将找不到这台电脑。确定退出 GooDLNA？",
    quitDone: "GooDLNA 已退出，可以关闭这个页面。",
  },
  en: {
    // static texts (index.html)
    title: "GooDLNA Settings",
    loading: "Loading…",
    status: "Status",
    ifaces: "Network",
    mediaLibrary: "Media library",
    castReceiver: "Cast receiver",
    selfCheck: "Self-check",
    helpTitle: "TV or phone can't find this PC?",
    help1: "Make sure the phone/TV and this PC are on the same local network.",
    help2: "Turn off your proxy's TUN mode, or let the LAN and 239.255.255.250 bypass it.",
    help3: "Open a terminal as administrator and run these commands to allow GooDLNA through the firewall:",
    copyCommand: "Copy commands",
    mediaSharing: "Media library sharing",
    on: "On",
    mediaSharingDesc: "Share folders on this PC so DLNA players on TVs and phones can browse and play them.",
    serverName: "Name shown on TVs",
    sharedFolders: "Shared folders",
    noFolders: "No folders added yet.",
    addFolder: "Add folder…",
    manualPathPlaceholder: "or type a path, e.g. D:\\Videos",
    manualPathLabel: "Type a folder path",
    add: "Add",
    castDesc: "Tap “Cast” in a video app or the gallery on your phone, choose this PC, and the video plays here in mpv.",
    rendererName: "Name shown in the phone's cast list",
    fullscreen: "Play full screen",
    volume: "Initial volume",
    mpvPath: "mpv path",
    mpvPathHint: "(leave empty to find it automatically)",
    auto: "Automatic",
    other: "Other",
    autostart: "Start with Windows",
    autostartManaged: "Startup is managed by Windows.",
    openStartup: "Open “Startup apps” settings",
    language: "Language",
    followSystem: "Follow system",
    httpPort: "HTTP port",
    configFile: "Config file: ",
    save: "Save and apply",
    logs: "Log",
    clearLogs: "Clear",
    logsLabel: "Log",
    logFile: "Log file: ",
    quit: "Quit GooDLNA",
    // dynamic texts (app.js)
    requestFailed: "Request failed ({status})",
    unsaved: "Unsaved changes",
    folderPath: "Folder path",
    shareNamePlaceholder: "Display name (optional)",
    shareNameLabel: "Folder name shown on TVs",
    remove: "Remove",
    removeLabel: "Remove {path}",
    folderMissing: "This folder is not accessible right now and is skipped for the moment.",
    folderExists: "This folder is already in the list",
    version: "Version {v}",
    pillError: "Error",
    pillRunning: "Running",
    pillStopped: "Not running",
    pillDisconnected: "Disconnected",
    ifaceItem: "{name} ({ip})",
    listSep: ", ",
    serverOn: "“{name}” is shared on port {port}",
    rendererOn: "“{name}” is ready to cast (mpv: {mpv})",
    off: "Off",
    checkOk: "Passed: this PC can discover itself",
    checkFailed: "Failed: this PC cannot hear its own broadcasts; check your proxy's TUN mode",
    checkPending: "Checking…",
    nameRequired: "The media library name cannot be empty",
    rendererNameRequired: "The cast receiver name cannot be empty",
    portRange: "The port must be between 1024 and 65535",
    saving: "Saving and restarting…",
    savedButFailed: "Saved, but could not start: {err}",
    saved: "Saved and applied",
    pickFolder: "Choose a folder in the window that opened…",
    copied: "Copied",
    copyFailed: "Could not copy; select the commands and copy them by hand",
    quitConfirm: "After quitting, TVs and phones can no longer find this PC. Quit GooDLNA?",
    quitDone: "GooDLNA has quit. You can close this page.",
  },
};

// t returns the text for key, filling {name} placeholders from vars.
function t(key, vars) {
  const s = MESSAGES[LANG][key] ?? MESSAGES.zh[key] ?? key;
  return vars ? s.replace(/\{(\w+)\}/g, (m, k) => (k in vars ? String(vars[k]) : m)) : s;
}

(() => {
  if (LANG !== "zh") {
    for (const el of document.querySelectorAll("[data-i18n]")) el.textContent = t(el.dataset.i18n);
    for (const el of document.querySelectorAll("[data-i18n-placeholder]")) el.placeholder = t(el.dataset.i18nPlaceholder);
    for (const el of document.querySelectorAll("[data-i18n-label]")) el.setAttribute("aria-label", t(el.dataset.i18nLabel));
  }
  document.documentElement.classList.add("i18n-ready");
})();

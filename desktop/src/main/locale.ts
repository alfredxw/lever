export type DesktopLocale = "en-US" | "zh-CN";
export type DesktopLanguagePreference = "system" | DesktopLocale;

export interface DesktopText {
  startError: string;
  chooseDirectory: string;
  checkForUpdates: string;
  trayOpenLever: string;
  trayQuickPanel: string;
  trayKeepAwake: string;
  trayKeepAwakeOff: string;
  trayKeepAwakeActive: string;
  trayKeepAwakeRemoteAC: string;
  trayKeepAwakeAlways: string;
  trayUpdateAvailable: string;
  trayRestartToUpdate: string;
  traySettings: string;
  trayQuit: string;
  loginRequiresApproval: string;
  unsavedTitle: string;
  unsavedMessage: string;
  unsavedLeave: string;
  unsavedStay: string;
  menuAbout: string;
  menuServices: string;
  menuHide: string;
  menuHideOthers: string;
  menuShowAll: string;
  menuQuit: string;
  menuFile: string;
  menuCloseWindow: string;
  menuEdit: string;
  menuUndo: string;
  menuRedo: string;
  menuCut: string;
  menuCopy: string;
  menuPaste: string;
  menuPasteAndMatchStyle: string;
  menuDelete: string;
  menuSelectAll: string;
  menuView: string;
  menuReload: string;
  menuForceReload: string;
  menuDevTools: string;
  menuResetZoom: string;
  menuZoomIn: string;
  menuZoomOut: string;
  menuFullScreen: string;
  menuWindow: string;
  menuMinimize: string;
  menuZoom: string;
  menuBringAllToFront: string;
  ctxBack: string;
  ctxForward: string;
  ctxReload: string;
  ctxCopyLink: string;
  ctxOpenLinkExternal: string;
  ctxCopyImage: string;
  ctxLookUp: string;
  ctxSpeech: string;
  ctxStartSpeaking: string;
  ctxStopSpeaking: string;
  ctxShare: string;
  ctxInspectElement: string;
}

export function isSupportedLocale(raw: string): raw is DesktopLocale {
  return raw === "en-US" || raw === "zh-CN";
}

export function isSupportedLanguagePreference(
  raw: string,
): raw is DesktopLanguagePreference {
  return raw === "system" || isSupportedLocale(raw);
}

export function normalizeLocale(raw: string | undefined): DesktopLocale {
  return raw?.toLowerCase().startsWith("zh") ? "zh-CN" : "en-US";
}

export function resolveLocalePreference(
  pref: string | undefined,
  systemLocale: string | undefined,
): DesktopLocale {
  if (pref && isSupportedLocale(pref)) return pref;
  return normalizeLocale(systemLocale);
}

export function isChinese(locale: string): boolean {
  return locale.toLowerCase().startsWith("zh");
}

export function nativeText(
  locale: string,
  platform: NodeJS.Platform,
): DesktopText {
  if (isChinese(locale)) {
    return {
      startError: "无法启动 Lever",
      chooseDirectory: "选择工作目录",
      checkForUpdates: "检查更新…",
      trayOpenLever: "打开 Lever",
      trayQuickPanel: "快速面板",
      trayKeepAwake: "防休眠策略",
      trayKeepAwakeOff: "关闭",
      trayKeepAwakeActive: "仅任务期",
      trayKeepAwakeRemoteAC: "插电远控（默认）",
      trayKeepAwakeAlways: "始终保持唤醒",
      trayUpdateAvailable: "发现新版本 %s…",
      trayRestartToUpdate: "重启并更新至 %s",
      traySettings: "设置…",
      trayQuit: "退出 Lever",
      loginRequiresApproval:
        "请在「系统设置 → 通用 → 登录项与扩展」中允许 Lever 开机启动。",
      unsavedTitle: "放弃未保存的更改？",
      unsavedMessage: "当前存在尚未保存的更改，关闭后这些修改将会丢失。",
      unsavedLeave: "仍要关闭",
      unsavedStay: "取消",
      menuAbout: "关于 Lever",
      menuServices: "服务",
      menuHide: "隐藏 Lever",
      menuHideOthers: "隐藏其他",
      menuShowAll: "全部显示",
      menuQuit: "退出 Lever",
      menuFile: "文件",
      menuCloseWindow: "关闭窗口",
      menuEdit: "编辑",
      menuUndo: "撤销",
      menuRedo: "重做",
      menuCut: "剪切",
      menuCopy: "拷贝",
      menuPaste: "粘贴",
      menuPasteAndMatchStyle: "粘贴并匹配样式",
      menuDelete: "删除",
      menuSelectAll: "全选",
      menuView: "显示",
      menuReload: "重新载入",
      menuForceReload: "强制重新载入",
      menuDevTools: "开发者工具",
      menuResetZoom: "实际大小",
      menuZoomIn: "放大",
      menuZoomOut: "缩小",
      menuFullScreen: "进入/退出全屏",
      menuWindow: "窗口",
      menuMinimize: "最小化",
      menuZoom: "缩放",
      menuBringAllToFront: "前置全部窗口",
      ctxBack: "返回",
      ctxForward: "前进",
      ctxReload: "重新载入",
      ctxCopyLink: "复制链接地址",
      ctxOpenLinkExternal: "在默认浏览器中打开",
      ctxCopyImage: "拷贝图像",
      ctxLookUp: "查询“%s”",
      ctxSpeech: "语音",
      ctxStartSpeaking: "开始朗读",
      ctxStopSpeaking: "停止朗读",
      ctxShare: "共享",
      ctxInspectElement: "检查元素",
    };
  }
  return {
    startError: "Unable to start Lever",
    chooseDirectory: "Choose working directory",
    checkForUpdates: "Check for Updates…",
    trayOpenLever: "Open Lever",
    trayQuickPanel: "Quick Panel",
    trayKeepAwake: platform === "darwin" ? "Keep Mac Awake" : "Keep Awake",
    trayKeepAwakeOff: "Off",
    trayKeepAwakeActive: "While Tasks Run",
    trayKeepAwakeRemoteAC: "Remote Access on AC (Default)",
    trayKeepAwakeAlways: "Always",
    trayUpdateAvailable: "Update Available (%s)…",
    trayRestartToUpdate: "Restart to Update (%s)",
    traySettings: "Settings…",
    trayQuit: "Quit Lever",
    loginRequiresApproval:
      "Allow Lever in System Settings → General → Login Items & Extensions.",
    unsavedTitle: "Discard unsaved changes?",
    unsavedMessage:
      "You have unsaved changes that will be lost if you close this window.",
    unsavedLeave: "Close Anyway",
    unsavedStay: "Cancel",
    menuAbout: "About Lever",
    menuServices: "Services",
    menuHide: "Hide Lever",
    menuHideOthers: "Hide Others",
    menuShowAll: "Show All",
    menuQuit: "Quit Lever",
    menuFile: "File",
    menuCloseWindow: "Close Window",
    menuEdit: "Edit",
    menuUndo: "Undo",
    menuRedo: "Redo",
    menuCut: "Cut",
    menuCopy: "Copy",
    menuPaste: "Paste",
    menuPasteAndMatchStyle: "Paste and Match Style",
    menuDelete: "Delete",
    menuSelectAll: "Select All",
    menuView: "View",
    menuReload: "Reload",
    menuForceReload: "Force Reload",
    menuDevTools: "Toggle Developer Tools",
    menuResetZoom: "Actual Size",
    menuZoomIn: "Zoom In",
    menuZoomOut: "Zoom Out",
    menuFullScreen: "Toggle Full Screen",
    menuWindow: "Window",
    menuMinimize: "Minimize",
    menuZoom: "Zoom",
    menuBringAllToFront: "Bring All to Front",
    ctxBack: "Back",
    ctxForward: "Forward",
    ctxReload: "Reload",
    ctxCopyLink: "Copy Link Address",
    ctxOpenLinkExternal: "Open Link in Default Browser",
    ctxCopyImage: "Copy Image",
    ctxLookUp: "Look Up “%s”",
    ctxSpeech: "Speech",
    ctxStartSpeaking: "Start Speaking",
    ctxStopSpeaking: "Stop Speaking",
    ctxShare: "Share",
    ctxInspectElement: "Inspect Element",
  };
}

export function notificationTitleForKind(locale: string, kind: string): string {
  if (isChinese(locale)) {
    switch (kind) {
      case "approval":
        return "Agent 等待审批";
      case "input":
        return "Agent 等待你的回复";
      case "failed":
        return "Agent 运行失败";
      case "unknown":
        return "Agent 状态需要确认";
      default:
        return "Agent 已完成回复";
    }
  }
  switch (kind) {
    case "approval":
      return "Agent awaiting approval";
    case "input":
      return "Agent waiting for your input";
    case "failed":
      return "Agent run failed";
    case "unknown":
      return "Agent status needs review";
    default:
      return "Agent finished replying";
  }
}

export function formatLabel(template: string, value: string): string {
  return template.replace("%s", value);
}

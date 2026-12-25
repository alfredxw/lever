import { BrowserWindow, Notification, type WebContents } from "electron";
import type {
  NotificationInlineApproval,
  NotificationTarget,
} from "../shared/contract";
import {
  buildWindowsApprovalToastXml,
  isSafeForInlineDesktopApproval,
} from "../shared/notificationSafety";
import { isChinese } from "./locale";

const MAX_ACTIVE_NOTIFICATIONS = 200;

export type AnswerRequestHook = (
  requestId: string,
  allow: boolean,
  nodeId?: string,
) => Promise<boolean>;

export class NotificationsService {
  private clicked: NotificationTarget | null = null;
  private seen = new Set<string>();
  private active = new Set<Notification>();
  private activeById = new Map<string, Notification>();
  private getMainWindow: () => BrowserWindow | null = () => null;
  private showMainWindow: (onShown?: () => void) => void = () => {};
  private answerRequest: AnswerRequestHook | null = null;
  private getLocale: () => string = () => "en-US";
  private onLog: (message: string) => void = () => {};

  setWindowHooks(
    getMainWindow: () => BrowserWindow | null,
    showMainWindow: (onShown?: () => void) => void,
  ): void {
    this.getMainWindow = getMainWindow;
    this.showMainWindow = showMainWindow;
  }

  setRuntimeHooks(opts: {
    answerRequest?: AnswerRequestHook;
    getLocale?: () => string;
    onLog?: (message: string) => void;
  }): void {
    if (opts.answerRequest) this.answerRequest = opts.answerRequest;
    if (opts.getLocale) this.getLocale = opts.getLocale;
    if (opts.onLog) this.onLog = opts.onLog;
  }

  supported(): boolean {
    return Notification.isSupported();
  }

  private markSeen(id: string): boolean {
    if (!id) return false;
    if (this.seen.has(id)) return true;
    if (this.seen.size > 2000) {
      this.seen.clear();
    }
    this.seen.add(id);
    return false;
  }

  private isWindowActive(win: BrowserWindow | null): boolean {
    return Boolean(
      win && !win.isDestroyed() && win.isVisible() && win.isFocused(),
    );
  }

  show(
    sender: WebContents,
    id: string,
    target: NotificationTarget,
    title: string,
    body: string,
    inlineApproval?: NotificationInlineApproval,
  ): void {
    if (!Notification.isSupported()) return;
    const win = BrowserWindow.fromWebContents(sender);
    if (!win || this.isWindowActive(win)) return;
    if (this.markSeen(id)) return;
    this.deliver(id, target, title, body, inlineApproval);
  }

  showBackground(
    id: string,
    target: NotificationTarget,
    title: string,
    body: string,
    inlineApproval?: NotificationInlineApproval,
  ): void {
    if (!Notification.isSupported()) return;
    if (this.isWindowActive(this.getMainWindow())) return;
    if (this.markSeen(id)) return;
    this.deliver(id, target, title, body, inlineApproval);
  }

  dismiss(id: string): void {
    if (!id) return;
    const notice = this.activeById.get(id);
    if (!notice) return;
    this.activeById.delete(id);
    this.active.delete(notice);
    try {
      notice.close();
    } catch {
      // Non-fatal.
    }
  }

  private deliver(
    id: string,
    target: NotificationTarget,
    title: string,
    body: string,
    inlineApproval?: NotificationInlineApproval,
    allowFallback = true,
  ): void {
    if (this.active.size >= MAX_ACTIVE_NOTIFICATIONS) {
      const oldest = this.active.values().next().value;
      if (oldest) {
        this.active.delete(oldest);
        for (const [key, entry] of this.activeById) {
          if (entry === oldest) {
            this.activeById.delete(key);
            break;
          }
        }
      }
    }

    const canInline =
      Boolean(this.answerRequest) &&
      isSafeForInlineDesktopApproval(inlineApproval);
    const zh = isChinese(this.getLocale());
    const allowLabel = inlineApproval?.allowLabel?.trim() || (zh ? "允许" : "Allow");
    const denyLabel = inlineApproval?.denyLabel?.trim() || (zh ? "拒绝" : "Deny");

    let notice: Notification;
    let usedInline = false;

    try {
      if (canInline && process.platform === "darwin") {
        usedInline = true;
        notice = new Notification({
          title,
          body,
          actions: [
            { type: "button", text: allowLabel },
            { type: "button", text: denyLabel },
          ],
        });
      } else if (canInline && process.platform === "win32") {
        usedInline = true;
        notice = new Notification({
          title,
          body,
          toastXml: buildWindowsApprovalToastXml({
            title,
            body,
            allowLabel,
            denyLabel,
          }),
        });
      } else {
        notice = new Notification({ title, body });
      }
    } catch (err) {
      this.onLog(`desktop notification init fallback: ${String(err)}`);
      usedInline = false;
      notice = new Notification({ title, body });
    }

    this.active.add(notice);
    if (id) {
      this.activeById.set(id, notice);
    }
    const cleanup = () => {
      this.active.delete(notice);
      if (id && this.activeById.get(id) === notice) {
        this.activeById.delete(id);
      }
    };

    notice.on("click", () => {
      cleanup();
      try {
        notice.close();
      } catch {
        // Non-fatal.
      }
      this.openTarget(target);
    });

    if (usedInline && inlineApproval) {
      notice.on("action", (_event, index) => {
        cleanup();
        try {
          notice.close();
        } catch {
          // Non-fatal.
        }
        const allow = index === 0;
        const hook = this.answerRequest;
        if (!hook) {
          this.openTarget(target);
          return;
        }
        void hook(inlineApproval.requestId, allow, inlineApproval.nodeId).then(
          (ok) => {
            if (!ok) {
              this.openTarget(target);
            }
          },
          () => {
            this.openTarget(target);
          },
        );
      });
    }

    notice.on("close", cleanup);
    notice.on("failed", (_event, error) => {
      cleanup();
      if (usedInline && allowFallback) {
        this.onLog(`desktop inline notification failed, falling back: ${error}`);
        this.deliver(id, target, title, body, undefined, false);
      }
    });
    notice.show();
  }

  queueTarget(target: NotificationTarget): void {
    this.clicked = { ...target };
  }

  takeClick(): NotificationTarget | null {
    const target = this.clicked;
    this.clicked = null;
    return target;
  }

  openTarget(target: NotificationTarget): void {
    this.queueTarget(target);
    this.showMainWindow(() => {
      const win = this.getMainWindow();
      if (win && !win.isDestroyed() && !win.webContents.isDestroyed()) {
        win.webContents.send("lever:agent-notification-clicked", {});
      }
    });
  }
}

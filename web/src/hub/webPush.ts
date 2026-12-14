import i18n from "@/i18n";

export type WebPushState = {
  supported: boolean;
  permission: NotificationPermission | "unsupported";
  enabled: boolean;
  notifyRequests: boolean;
  notifyAlerts?: boolean;
  notifyResults: boolean;
  notifyFailures: boolean;
};

export function isWebPushSupported(): boolean {
  return (
    typeof window !== "undefined" &&
    "serviceWorker" in navigator &&
    "PushManager" in window &&
    "Notification" in window &&
    window.isSecureContext
  );
}

function urlBase64ToUint8Array(base64String: string): Uint8Array<ArrayBuffer> {
  const padding = "=".repeat((4 - (base64String.length % 4)) % 4);
  const base64 = (base64String + padding).replace(/-/g, "+").replace(/_/g, "/");
  const rawData = window.atob(base64);
  const buffer = new ArrayBuffer(rawData.length);
  const outputArray = new Uint8Array(buffer);
  for (let i = 0; i < rawData.length; ++i) {
    outputArray[i] = rawData.charCodeAt(i);
  }
  return outputArray;
}

function arrayBufferToBase64URL(buf: ArrayBuffer | null): string {
  if (!buf) return "";
  const bytes = new Uint8Array(buf);
  let binary = "";
  for (let i = 0; i < bytes.byteLength; i++) {
    binary += String.fromCharCode(bytes[i]);
  }
  return window
    .btoa(binary)
    .replace(/\+/g, "-")
    .replace(/\//g, "_")
    .replace(/=+$/, "");
}

export async function enableBrowserWebPush(
  request: <T>(path: string, method?: string, body?: unknown) => Promise<T>,
  prefs?: {
    notifyRequests?: boolean;
    notifyAlerts?: boolean;
    notifyResults?: boolean;
    notifyFailures?: boolean;
  },
): Promise<{ enabled: boolean }> {
  if (!isWebPushSupported()) {
    throw new Error(i18n.t("hub.settings.webPushErrorUnsupported"));
  }
  const permission = await Notification.requestPermission();
  if (permission !== "granted") {
    throw new Error(i18n.t("hub.settings.webPushErrorPermission"));
  }
  const reg = await navigator.serviceWorker.register("/sw.js", { scope: "/" });
  await navigator.serviceWorker.ready;
  const vapid = await request<{ available: boolean; publicKey: string }>(
    "/api/push/web/vapid-key",
  );
  if (!vapid.available || !vapid.publicKey) {
    throw new Error(i18n.t("hub.settings.webPushErrorNotConfigured"));
  }
  const expectedKey = urlBase64ToUint8Array(vapid.publicKey);
  let sub = await reg.pushManager.getSubscription();
  if (sub) {
    const currentKey = sub.options?.applicationServerKey
      ? new Uint8Array(sub.options.applicationServerKey)
      : undefined;
    const mismatch =
      !currentKey ||
      currentKey.byteLength !== expectedKey.byteLength ||
      currentKey.some((b, i) => b !== expectedKey[i]);
    if (mismatch) {
      await sub.unsubscribe().catch(() => {});
      sub = null;
    }
  }
  if (!sub) {
    sub = await reg.pushManager.subscribe({
      userVisibleOnly: true,
      applicationServerKey: expectedKey,
    });
  }
  return request<{ enabled: boolean }>(
    "/api/push/web",
    "PUT",
    {
      endpoint: sub.endpoint,
      keys: {
        p256dh: arrayBufferToBase64URL(sub.getKey("p256dh")),
        auth: arrayBufferToBase64URL(sub.getKey("auth")),
      },
      locale: i18n.resolvedLanguage ?? i18n.language ?? "en-US",
      ...prefs,
    },
  );
}

export async function disableBrowserWebPush(
  request: <T>(path: string, method?: string, body?: unknown) => Promise<T>,
): Promise<void> {
  if (isWebPushSupported()) {
    const reg = await navigator.serviceWorker.getRegistration("/");
    const sub = await reg?.pushManager.getSubscription();
    if (sub) {
      await sub.unsubscribe().catch(() => {});
    }
  }
  await request("/api/push/web", "DELETE");
}

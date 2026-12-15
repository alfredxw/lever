import i18n from "@/i18n";
import {
  deleteCloudWebPushSubscription,
  getCloudWebPushVAPIDKey,
  putCloudWebPushSubscription,
  type CloudWebPushState,
} from "./cloudApi";
import { b64Encode, type BrowserEd25519Identity } from "./crypto";
import type { WebE2EEHostSessionLike } from "./webE2EERouter";

export function isWebPushSupported(): boolean {
  return (
    typeof window !== "undefined" &&
    "serviceWorker" in navigator &&
    "PushManager" in window &&
    "Notification" in window &&
    window.isSecureContext
  );
}

const WEBPUSH_KEY_DB = "lever-webpush-v1";
const WEBPUSH_KEY_STORE = "keys";

export interface CloudWebPushPrefs {
  notifyRequests?: boolean;
  notifyAlerts?: boolean;
  notifyResults?: boolean;
  notifyFailures?: boolean;
}

function urlBase64ToUint8Array(base64String: string): Uint8Array<ArrayBuffer> {
  const padding = "=".repeat((4 - (base64String.length % 4)) % 4);
  const base64 = (base64String + padding).replace(/-/g, "+").replace(/_/g, "/");
  const rawData = window.atob(base64);
  const buffer = new ArrayBuffer(rawData.length);
  const outputArray = new Uint8Array(buffer);
  for (let i = 0; i < rawData.length; i += 1) {
    outputArray[i] = rawData.charCodeAt(i);
  }
  return outputArray;
}

function arrayBufferToBase64URL(buf: ArrayBuffer | null): string {
  if (!buf) return "";
  const bytes = new Uint8Array(buf);
  let binary = "";
  for (let i = 0; i < bytes.byteLength; i += 1) {
    binary += String.fromCharCode(bytes[i]);
  }
  return window
    .btoa(binary)
    .replace(/\+/g, "-")
    .replace(/\//g, "_")
    .replace(/=+$/, "");
}

function openKeyDB(): Promise<IDBDatabase | null> {
  if (typeof indexedDB === "undefined") return Promise.resolve(null);
  return new Promise((resolve) => {
    try {
      const req = indexedDB.open(WEBPUSH_KEY_DB, 1);
      req.onupgradeneeded = () => {
        const db = req.result;
        if (!db.objectStoreNames.contains(WEBPUSH_KEY_STORE)) {
          db.createObjectStore(WEBPUSH_KEY_STORE);
        }
      };
      req.onerror = () => resolve(null);
      req.onsuccess = () => resolve(req.result);
    } catch {
      resolve(null);
    }
  });
}

export async function getOrCreateCloudPushSealKey(
  deviceId: string,
): Promise<Uint8Array<ArrayBuffer>> {
  const db = await openKeyDB();
  if (db) {
    try {
      const existing = await new Promise<Uint8Array<ArrayBuffer> | null>(
        (resolve) => {
          const tx = db.transaction(WEBPUSH_KEY_STORE, "readonly");
          const req = tx.objectStore(WEBPUSH_KEY_STORE).get(deviceId);
          req.onsuccess = () => {
            const val = req.result;
            if (val instanceof Uint8Array && val.byteLength === 32) {
              const copy = new Uint8Array(new ArrayBuffer(32));
              copy.set(val);
              resolve(copy);
              return;
            }
            resolve(null);
          };
          req.onerror = () => resolve(null);
        },
      );
      if (existing) {
        db.close();
        return existing;
      }
      const fresh = new Uint8Array(new ArrayBuffer(32));
      crypto.getRandomValues(fresh);
      await new Promise<void>((resolve) => {
        const tx = db.transaction(WEBPUSH_KEY_STORE, "readwrite");
        tx.objectStore(WEBPUSH_KEY_STORE).put(fresh, deviceId);
        tx.oncomplete = () => resolve();
        tx.onerror = () => resolve();
      });
      db.close();
      return fresh;
    } catch {
      db.close();
    }
  }
  const fallback = new Uint8Array(new ArrayBuffer(32));
  crypto.getRandomValues(fallback);
  return fallback;
}

export async function clearCloudPushSealKeys(): Promise<void> {
  const db = await openKeyDB();
  if (!db) return;
  try {
    await new Promise<void>((resolve) => {
      const tx = db.transaction(WEBPUSH_KEY_STORE, "readwrite");
      tx.objectStore(WEBPUSH_KEY_STORE).clear();
      tx.oncomplete = () => resolve();
      tx.onerror = () => resolve();
    });
  } catch {
    /* ignore */
  } finally {
    db.close();
  }
}

function currentLocale(): string {
  return i18n.resolvedLanguage ?? i18n.language ?? "zh-CN";
}

export async function syncCloudPushKeyToHost(
  hostId: string,
  session: WebE2EEHostSessionLike,
  deviceId: string,
  prefs?: CloudWebPushPrefs,
): Promise<void> {
  const sealKey = await getOrCreateCloudPushSealKey(deviceId);
  await session.requestNodeApi(
    `/api/nodes/${encodeURIComponent(hostId)}/push`,
    "PUT",
    {
      platform: "web",
      token: `web:${deviceId}`,
      key: b64Encode(sealKey),
      locale: currentLocale(),
      notifyRequests: prefs?.notifyRequests ?? true,
      notifyAlerts: prefs?.notifyAlerts ?? true,
      notifyResults: prefs?.notifyResults ?? true,
      notifyFailures: prefs?.notifyFailures ?? true,
    },
  );
}

export async function enableCloudBrowserWebPush(opts: {
  controlPlaneUrl: string;
  accessToken: string;
  identity: BrowserEd25519Identity;
  sessions: ReadonlyMap<string, WebE2EEHostSessionLike>;
  prefs?: CloudWebPushPrefs;
}): Promise<CloudWebPushState> {
  if (!isWebPushSupported()) {
    throw new Error(i18n.t("hub.settings.webPushErrorUnsupported"));
  }
  const permission = await Notification.requestPermission();
  if (permission !== "granted") {
    throw new Error(i18n.t("hub.settings.webPushErrorPermission"));
  }
  const reg = await navigator.serviceWorker.register("/sw.js", { scope: "/" });
  await navigator.serviceWorker.ready;
  const vapid = await getCloudWebPushVAPIDKey(
    opts.controlPlaneUrl,
    opts.accessToken,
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
  const state = await putCloudWebPushSubscription(
    opts.controlPlaneUrl,
    opts.accessToken,
    opts.identity,
    {
      endpoint: sub.endpoint,
      keys: {
        p256dh: arrayBufferToBase64URL(sub.getKey("p256dh")),
        auth: arrayBufferToBase64URL(sub.getKey("auth")),
      },
      locale: currentLocale(),
      ...opts.prefs,
    },
  );
  // Share the local AES-256-GCM sealKey directly with every connected Host over
  // the E2EE channel; lever-cloud never receives the sealKey.
  await Promise.allSettled(
    Array.from(opts.sessions.entries()).map(([hostId, session]) =>
      syncCloudPushKeyToHost(hostId, session, opts.identity.deviceId, {
        notifyRequests: state.notifyRequests,
        notifyAlerts: opts.prefs?.notifyAlerts ?? state.notifyAlerts ?? true,
        notifyResults: state.notifyResults,
        notifyFailures: state.notifyFailures,
      }),
    ),
  );
  return state;
}

export async function updateCloudBrowserWebPushPrefs(opts: {
  controlPlaneUrl: string;
  accessToken: string;
  identity: BrowserEd25519Identity;
  sessions: ReadonlyMap<string, WebE2EEHostSessionLike>;
  prefs: CloudWebPushPrefs;
}): Promise<CloudWebPushState> {
  if (!isWebPushSupported()) {
    throw new Error(i18n.t("hub.settings.webPushErrorUnsupported"));
  }
  const reg = await navigator.serviceWorker.getRegistration("/");
  const sub = await reg?.pushManager.getSubscription();
  if (!sub) {
    return enableCloudBrowserWebPush(opts);
  }
  const state = await putCloudWebPushSubscription(
    opts.controlPlaneUrl,
    opts.accessToken,
    opts.identity,
    {
      endpoint: sub.endpoint,
      keys: {
        p256dh: arrayBufferToBase64URL(sub.getKey("p256dh")),
        auth: arrayBufferToBase64URL(sub.getKey("auth")),
      },
      locale: currentLocale(),
      ...opts.prefs,
    },
  );
  await Promise.allSettled(
    Array.from(opts.sessions.entries()).map(([hostId, session]) =>
      session.requestNodeApi(
        `/api/nodes/${encodeURIComponent(hostId)}/push`,
        "PATCH",
        {
          notifyRequests: state.notifyRequests,
          notifyAlerts: opts.prefs.notifyAlerts ?? state.notifyAlerts ?? true,
          notifyResults: state.notifyResults,
          notifyFailures: state.notifyFailures,
          locale: currentLocale(),
        },
      ),
    ),
  );
  return state;
}

export async function disableCloudBrowserWebPush(opts: {
  controlPlaneUrl: string;
  accessToken: string;
  identity: BrowserEd25519Identity;
  sessions: ReadonlyMap<string, WebE2EEHostSessionLike>;
}): Promise<void> {
  if (isWebPushSupported()) {
    try {
      const reg = await navigator.serviceWorker.getRegistration("/");
      const sub = await reg?.pushManager.getSubscription();
      if (sub) {
        await sub.unsubscribe().catch(() => {});
      }
    } catch {
      /* ignore */
    }
  }
  await Promise.allSettled([
    deleteCloudWebPushSubscription(
      opts.controlPlaneUrl,
      opts.accessToken,
      opts.identity,
    ),
    ...Array.from(opts.sessions.entries()).map(([hostId, session]) =>
      session.requestNodeApi(
        `/api/nodes/${encodeURIComponent(hostId)}/push`,
        "DELETE",
      ),
    ),
  ]);
  await clearCloudPushSealKeys();
}

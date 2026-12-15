const WEBPUSH_KEY_DB = "lever-webpush-v1";
const WEBPUSH_KEY_STORE = "keys";
const PUSH_AAD = new TextEncoder().encode("lever-push-v1");

self.addEventListener("install", () => {
  self.skipWaiting();
});

self.addEventListener("activate", (event) => {
  event.waitUntil(self.clients.claim());
});

function decodeBase64URL(raw) {
  const s = String(raw || "").trim();
  const pad = "=".repeat((4 - (s.length % 4)) % 4);
  const b64 = (s + pad).replace(/-/g, "+").replace(/_/g, "/");
  const bin = atob(b64);
  const out = new Uint8Array(bin.length);
  for (let i = 0; i < bin.length; i += 1) {
    out[i] = bin.charCodeAt(i);
  }
  return out;
}

function loadStoredSealKeys() {
  return new Promise((resolve) => {
    if (typeof indexedDB === "undefined") {
      resolve([]);
      return;
    }
    try {
      const req = indexedDB.open(WEBPUSH_KEY_DB, 1);
      req.onupgradeneeded = () => {
        const db = req.result;
        if (!db.objectStoreNames.contains(WEBPUSH_KEY_STORE)) {
          db.createObjectStore(WEBPUSH_KEY_STORE);
        }
      };
      req.onerror = () => resolve([]);
      req.onsuccess = () => {
        const db = req.result;
        try {
          const tx = db.transaction(WEBPUSH_KEY_STORE, "readonly");
          const store = tx.objectStore(WEBPUSH_KEY_STORE);
          const getAll = store.getAll();
          getAll.onsuccess = () => {
            const list = Array.isArray(getAll.result) ? getAll.result : [];
            db.close();
            resolve(list);
          };
          getAll.onerror = () => {
            db.close();
            resolve([]);
          };
        } catch {
          db.close();
          resolve([]);
        }
      };
    } catch {
      resolve([]);
    }
  });
}

async function openSealedPushPayload(payloadB64) {
  const sealed = decodeBase64URL(payloadB64);
  if (sealed.byteLength <= 28) return null;
  const iv = sealed.subarray(0, 12);
  const ciphertext = sealed.subarray(12);
  const rawKeys = await loadStoredSealKeys();
  for (const entry of rawKeys) {
    const keyBytes =
      entry instanceof Uint8Array
        ? entry
        : entry instanceof ArrayBuffer
          ? new Uint8Array(entry)
          : entry && entry.key instanceof Uint8Array
            ? entry.key
            : null;
    if (!keyBytes || keyBytes.byteLength !== 32) continue;
    try {
      const cryptoKey = await crypto.subtle.importKey(
        "raw",
        keyBytes,
        { name: "AES-GCM" },
        false,
        ["decrypt"],
      );
      const plainBuf = await crypto.subtle.decrypt(
        { name: "AES-GCM", iv, additionalData: PUSH_AAD },
        cryptoKey,
        ciphertext,
      );
      return JSON.parse(new TextDecoder().decode(plainBuf));
    } catch {
      // Try next key if multiple devices existed in this browser profile.
    }
  }
  return null;
}

function fallbackCopy(kind, locale) {
  const zh = String(locale || "").toLowerCase().startsWith("zh");
  if (kind === "request") {
    return zh ? "有待处理的审批或提问" : "Action or approval required";
  }
  if (kind === "failure") {
    return zh ? "任务执行失败或已中断" : "Run failed or interrupted";
  }
  if (kind === "result") {
    return zh ? "任务已完成" : "Task completed";
  }
  return zh ? "有新消息或待处理请求" : "New Lever notification";
}

function buildNotificationTarget(opened) {
  if (!opened || typeof opened !== "object") return null;
  const clean = (v) => (typeof v === "string" && v.trim() ? v.trim() : "");
  const hostId = clean(opened.deviceId);
  const agentId = clean(opened.agentId);
  const chatId = clean(opened.chatId);
  const topicId = clean(opened.sessionId);
  const runId = clean(opened.runId);
  const requestId = clean(opened.requestId);
  if (!hostId && !agentId && !chatId && !topicId && !runId && !requestId) {
    return null;
  }
  const target = {};
  if (hostId) target.hostId = hostId;
  if (agentId) target.agentId = agentId;
  if (chatId) target.chatId = chatId;
  if (topicId) target.topicId = topicId;
  if (runId) target.runId = runId;
  if (requestId) target.requestId = requestId;
  return target;
}

function buildNotificationUrl(target, fallbackUrl) {
  if (!target) return fallbackUrl || "/";
  const params = new URLSearchParams();
  if (target.hostId) params.set("host", target.hostId);
  if (target.agentId) params.set("agent", target.agentId);
  if (target.chatId) params.set("chat", target.chatId);
  if (target.topicId) params.set("topic", target.topicId);
  if (target.runId) params.set("run", target.runId);
  if (target.requestId) params.set("request", target.requestId);
  const qs = params.toString();
  if (!qs) return fallbackUrl || "/";
  try {
    const scope = (self.registration && self.registration.scope) || "/";
    return new URL(`#/agents?${qs}`, scope).href;
  } catch {
    return `/#/agents?${qs}`;
  }
}

self.addEventListener("push", (event) => {
  event.waitUntil(
    (async () => {
      let payload = {
        title: "Lever",
        body: "有新消息或待处理请求",
        tag: "lever",
        url: "/",
        kind: "",
        target: null,
      };
      if (event.data) {
        try {
          const parsed = event.data.json();
          if (parsed && typeof parsed === "object") {
            if (parsed.sealed && typeof parsed.payload === "string") {
              payload.kind = parsed.kind || "";
              payload.tag = parsed.tag || "lever";
              payload.url = parsed.url || "/";
              const opened = await openSealedPushPayload(parsed.payload);
              if (opened && typeof opened === "object") {
                const titleParts = [opened.agentName, opened.deviceName].filter(
                  (v) => typeof v === "string" && v.trim(),
                );
                payload.title = titleParts.join(" · ") || "Lever";
                const bodyParts = [opened.sessionTitle, opened.summary].filter(
                  (v) => typeof v === "string" && v.trim(),
                );
                payload.body =
                  bodyParts.join(" · ") ||
                  fallbackCopy(opened.kind || parsed.kind, parsed.locale);
                payload.kind = opened.kind || parsed.kind || "";
                const target = buildNotificationTarget(opened);
                if (target) {
                  payload.target = target;
                  payload.url = buildNotificationUrl(target, payload.url);
                }
              } else {
                payload.title = "Lever";
                payload.body = fallbackCopy(parsed.kind, parsed.locale);
              }
            } else {
              payload = { ...payload, ...parsed };
            }
          }
        } catch {
          const text = event.data.text();
          if (text) payload.body = text;
        }
      }
      await self.registration.showNotification(payload.title || "Lever", {
        body: payload.body || "",
        tag: payload.tag || undefined,
        data: { url: payload.url || "/", target: payload.target || null },
        requireInteraction: payload.kind === "request",
      });
    })(),
  );
});

self.addEventListener("notificationclick", (event) => {
  event.notification.close();
  const data = event.notification.data || {};
  const targetUrl = data.url || "/";
  const target = data.target || null;
  event.waitUntil(
    self.clients
      .matchAll({ type: "window", includeUncontrolled: true })
      .then(async (clients) => {
        const sameOriginClient = clients.find((client) => {
          try {
            return new URL(client.url).origin === self.location.origin;
          } catch {
            return false;
          }
        });
        const client = sameOriginClient || clients[0];
        if (client && "focus" in client) {
          if (target || (targetUrl && targetUrl !== "/")) {
            try {
              client.postMessage({
                type: "lever:push-navigate",
                url: targetUrl,
                target,
              });
            } catch {
              if (targetUrl && targetUrl !== "/" && "navigate" in client) {
                await client.navigate(targetUrl).catch(() => {});
              }
            }
          }
          return client.focus();
        }
        return self.clients.openWindow(targetUrl);
      }),
  );
});

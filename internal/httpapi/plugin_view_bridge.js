(function () {
  if (window.lever) return;

  const params = new URLSearchParams(window.location.search);
  const pathMatch = /^\/v\/([^/]+)\//.exec(window.location.pathname);
  const sessionKey = pathMatch ? "lever:view-bridge:" + pathMatch[1] : "";

  let nonce = params.get("__lever_nonce") || "";
  let parentOrigin = params.get("__lever_parent") || "";

  if (nonce && parentOrigin && sessionKey) {
    try {
      sessionStorage.setItem(
        sessionKey,
        JSON.stringify({ nonce, parentOrigin }),
      );
    } catch {
      /* Ignore storage restrictions in opaque contexts. */
    }
  } else if ((!nonce || !parentOrigin) && sessionKey) {
    try {
      const saved = JSON.parse(sessionStorage.getItem(sessionKey) || "null");
      if (saved && typeof saved.nonce === "string" && typeof saved.parentOrigin === "string") {
        nonce = nonce || saved.nonce;
        parentOrigin = parentOrigin || saved.parentOrigin;
      }
    } catch {
      /* Ignore invalid cached bootstrap info. */
    }
  }

  let port = null;
  let hostState = null;
  let seq = 0;
  const pending = new Map();
  const listeners = new Map();

  const BASE_SCROLLBAR_STYLE_ID = "lever-bridge-scrollbar";
  const BASE_SCROLLBAR_CSS = [
    "@layer lever-base {",
    "  @media (forced-colors: none) and (hover: hover) and (pointer: fine) {",
    "    @supports selector(::-webkit-scrollbar) {",
    "      *::-webkit-scrollbar { width: var(--scrollbar-size, 10px); height: var(--scrollbar-size, 10px); }",
    "      *::-webkit-scrollbar-track, *::-webkit-scrollbar-track-piece, *::-webkit-scrollbar-corner { background: transparent; }",
    "      *::-webkit-scrollbar-button { display: none; width: 0; height: 0; }",
    "      *::-webkit-scrollbar-thumb { min-width: 28px; min-height: 28px; border: var(--scrollbar-inset, 3px) solid transparent; border-radius: 999px; background-color: var(--scrollbar-thumb, color-mix(in srgb, var(--foreground, CanvasText) 20%, transparent)); background-clip: padding-box; }",
    "      *::-webkit-scrollbar-thumb:hover { border-width: var(--scrollbar-inset-hover, 2px); background-color: var(--scrollbar-thumb-hover, color-mix(in srgb, var(--foreground, CanvasText) 36%, transparent)); }",
    "      *::-webkit-scrollbar-thumb:active { border-width: var(--scrollbar-inset-hover, 2px); background-color: var(--scrollbar-thumb-active, color-mix(in srgb, var(--foreground, CanvasText) 50%, transparent)); }",
    "    }",
    "    @supports not selector(::-webkit-scrollbar) {",
    "      * { scrollbar-width: thin; scrollbar-color: var(--scrollbar-thumb, color-mix(in srgb, var(--foreground, CanvasText) 20%, transparent)) transparent; }",
    "    }",
    "  }",
    "}",
  ].join("\n");

  function ensureBaseScrollbarStyle() {
    if (document.getElementById(BASE_SCROLLBAR_STYLE_ID)) return;
    const container = document.head || document.documentElement;
    if (!container) return;
    const style = document.createElement("style");
    style.id = BASE_SCROLLBAR_STYLE_ID;
    style.textContent = BASE_SCROLLBAR_CSS;
    container.prepend(style);
  }

  function applyTheme(themeState) {
    if (!themeState) return;
    ensureBaseScrollbarStyle();
    const root = document.documentElement;
    const mode = themeState.mode === "dark" ? "dark" : "light";
    root.classList.toggle("dark", mode === "dark");
    root.dataset.theme = mode;
    root.style.colorScheme = mode;
    if (themeState.tokens && typeof themeState.tokens === "object") {
      for (const [key, value] of Object.entries(themeState.tokens)) {
        if (typeof key === "string" && key.startsWith("--") && typeof value === "string") {
          root.style.setProperty(key, value);
        }
      }
    }
  }

  function applyHostState(state) {
    if (!state || typeof state !== "object") return;
    hostState = { ...(hostState || {}), ...state };
    if (state.theme) applyTheme(state.theme);
    if (typeof state.locale === "string" && state.locale) {
      document.documentElement.lang = state.locale;
    }
    if (state.context && typeof state.context.surface === "string") {
      document.documentElement.dataset.surface = state.context.surface;
    }
  }

  function emit(name, payload) {
    const handlers = listeners.get(name);
    if (!handlers) return;
    for (const fn of [...handlers]) {
      try {
        fn(payload);
      } catch (err) {
        console.error("[lever-bridge] listener error:", err);
      }
    }
  }

  let resolveReady;
  let rejectReady;
  const readyPromise = new Promise((resolve, reject) => {
    resolveReady = resolve;
    rejectReady = reject;
  });

  function onPortMessage(event) {
    const msg = event.data;
    if (!msg || typeof msg !== "object") return;
    if (msg.type === "res") {
      const entry = pending.get(msg.id);
      if (!entry) return;
      pending.delete(msg.id);
      if (msg.ok) {
        entry.resolve(msg.data);
      } else {
        const err = new Error(
          (msg.error && msg.error.message) || "Lever bridge request failed",
        );
        err.code = (msg.error && msg.error.code) || "bridge_error";
        entry.reject(err);
      }
      return;
    }
    if (msg.type === "event") {
      if (msg.name === "theme") {
        applyHostState({ theme: msg.data });
      } else if (msg.name === "locale") {
        applyHostState({ locale: msg.data });
      } else if (msg.name === "context") {
        applyHostState({ context: msg.data });
      }
      emit(msg.name, msg.data);
    }
  }

  function onWindowMessage(event) {
    if (!parentOrigin || event.origin !== parentOrigin || event.source !== window.parent) return;
    const msg = event.data;
    if (!msg || msg.type !== "lever:init" || !event.ports || !event.ports[0]) {
      return;
    }
    if (!nonce || msg.nonce !== nonce) return;
    window.removeEventListener("message", onWindowMessage);
    port = event.ports[0];
    port.onmessage = onPortMessage;
    port.start();
    applyHostState(msg.state);
    resolveReady(hostState);
  }

  window.addEventListener("message", onWindowMessage);

  if (window.parent && window.parent !== window && nonce && parentOrigin) {
    window.parent.postMessage({ type: "lever:hello", nonce }, parentOrigin);
  } else {
    rejectReady(new Error("Lever bridge must run inside a Lever plugin view iframe"));
  }

  async function call(method, paramsObj) {
    await readyPromise;
    return new Promise((resolve, reject) => {
      const id = String(++seq);
      pending.set(id, { resolve, reject });
      port.postMessage({
        type: "req",
        id,
        method,
        params: paramsObj === undefined ? {} : paramsObj,
      });
    });
  }

  function on(eventName, handler) {
    if (typeof handler !== "function") return () => {};
    let set = listeners.get(eventName);
    if (!set) {
      set = new Set();
      listeners.set(eventName, set);
    }
    set.add(handler);
    return () => {
      set.delete(handler);
    };
  }

  window.lever = Object.freeze({
    ready: () => readyPromise,
    getHostState: () => hostState,
    on,
    call,
    backend: Object.freeze({
      invoke: (action, actionParams) =>
        call("backend.invoke", { action, params: actionParams }),
    }),
    storage: Object.freeze({
      get: (key) => call("storage.get", { key }),
      set: (key, value) =>
        call("storage.set", {
          key,
          value: typeof value === "string" ? value : JSON.stringify(value),
        }),
      delete: (key) => call("storage.delete", { key }),
      list: (prefix) => call("storage.list", { prefix: prefix || "" }),
    }),
    agents: Object.freeze({
      list: () => call("agents.list"),
    }),
    chat: Object.freeze({
      list: (agentId) => call("chat.list", { agentId: agentId || "" }),
      messages: (sessionId, options) =>
        call("chat.messages", { sessionId, ...(options || {}) }),
      compose: (options) => call("chat.compose", options),
      send: (options) => call("chat.send", options),
    }),
    tasks: Object.freeze({
      list: (options) => call("tasks.list", options || {}),
      create: (input) => call("tasks.create", input),
      update: (id, patch) => call("tasks.update", { id, patch }),
    }),
    notes: Object.freeze({
      list: () => call("notes.list"),
      get: (id) => call("notes.get", { id }),
      create: (input) => call("notes.create", input),
      update: (id, patch) => call("notes.update", { id, patch }),
    }),
    ui: Object.freeze({
      toast: (message, level) =>
        call("ui.toast", { message, level: level || "info" }),
      setTitle: (title) => call("ui.setTitle", { title }),
      setBadge: (badge) => call("ui.setBadge", { badge: badge ?? null }),
      navigate: (target) => call("ui.navigate", target),
      openExternal: (url) => call("ui.openExternal", { url }),
    }),
  });
})();

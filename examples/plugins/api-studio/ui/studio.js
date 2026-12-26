(function () {
  "use strict";

  const STORAGE_KEY = "api-studio:v1:state";
  const METHODS = ["GET", "POST", "PUT", "PATCH", "DELETE", "HEAD", "OPTIONS"];
  const SECRET_HEADER_RE =
    /^(authorization|proxy-authorization|cookie|set-cookie|x-api-key|api-key|x-auth-token|x-access-token|x-secret-key)$|token|secret|apikey|api-key/i;

  const I18N = {
    zh: {
      title: "API Studio",
      connecting: "正在连接 Lever…",
      connectFailed: "连接 Lever Bridge 失败",
      searchPlaceholder: "搜索接口或路径…",
      filterAll: "全部",
      filterError: "异常",
      filterHttp: ".http",
      newRequest: "新建请求",
      collapseSidebar: "折叠侧栏",
      expandSidebar: "展开侧栏",
      refreshHttp: "重新扫描工作区 .http 文件",
      smokeCheck: "一键巡检",
      smokeRunning: "巡检中…",
      smokeSummary: (errs, total) => `${errs} 个异常 · 共 ${total} 个`,
      jumpAgent: "跳到 Agent",
      send: "发送",
      sending: "发送中…",
      resolvedLabel: "实际地址：",
      noCorsHint: "本机后端直连 · 无 CORS 限制",
      tabBody: "Body",
      tabHeaders: "Headers",
      tabParams: "Params",
      tabEnv: "变量",
      tabHistory: "历史",
      formatJson: "格式化 JSON",
      copyCurl: "复制 cURL",
      resJson: "响应体",
      resHeaders: "Headers",
      resCurl: "脱敏 cURL",
      sendToAgent: "发给 Agent 排查",
      sendToAgentOk: "发给 Agent",
      saveReq: "保存为收藏",
      deleteReq: "删除",
      addRow: "+ 添加一行",
      noResponse: "尚未发送请求。填写地址后点击「发送」（或按 Ctrl/Cmd + Enter）。",
      sendingHint: "正通过本机后端（action-stdio-v1）发送请求…",
      noBodyHint: (m) => `${m} 请求通常不携带 Body，可切换到 Params 或 Headers 编辑参数。`,
      noHeaders: "暂无请求头",
      noParams: "暂无 Query 参数",
      noHistory: "暂无请求历史",
      noMatch: "没有匹配的接口",
      autoRedact: "自动脱敏",
      plainText: "明文",
      addVar: "+ 添加变量",
      savedGroup: "已保存收藏",
      httpGroupPrefix: "工作区",
      truncatedHint: "响应超过 1 MiB，已截断展示",
      agentTarget: "目标 Agent",
      noAgent: "暂无可用 Agent",
      bannerErr: (status, secrets, agent) =>
        `返回 ${status || "网络错误"}${secrets ? ` · 自动脱敏 ${secrets} 项凭据` : ""} · 可带完整请求与响应发给 ${agent}`,
      toastCopiedCurl: "已复制脱敏 cURL",
      toastFormatted: "JSON 已格式化",
      toastInvalidJson: "Body 不是合法 JSON",
      toastSaved: "已保存到 API Studio 收藏",
      toastComposed: (agent) => `已将脱敏后的接口诊断上下文填入 ${agent} 输入框`,
      toastNoAgent: "当前没有可用的 Agent 可发送",
      toastSmokeDone: (ok, err) => `巡检完成：${ok} 正常，${err} 异常`,
      toastDiscovered: (n) => (n > 0 ? `已发现 ${n} 条 .http 请求` : "当前工作区未发现 .http / .rest 文件"),
      colHeader: "Header",
      colValue: "Value",
      colKey: "Query Key",
      colVar: "变量名",
      colPolicy: "安全策略",
      envVarTitle: (env) => `当前环境值（${env}）`,
      fileVarHint: "来自 .http 文件（只读）",
    },
    en: {
      title: "API Studio",
      connecting: "Connecting to Lever…",
      connectFailed: "Failed to connect to Lever Bridge",
      searchPlaceholder: "Search endpoints or paths…",
      filterAll: "All",
      filterError: "Errors",
      filterHttp: ".http",
      newRequest: "New Request",
      collapseSidebar: "Collapse sidebar",
      expandSidebar: "Expand sidebar",
      refreshHttp: "Rescan workspace .http files",
      smokeCheck: "Smoke Check",
      smokeRunning: "Checking…",
      smokeSummary: (errs, total) => `${errs} error${errs === 1 ? "" : "s"} · ${total} total`,
      jumpAgent: "Open Agent",
      send: "Send",
      sending: "Sending…",
      resolvedLabel: "Target: ",
      noCorsHint: "Local backend · No CORS",
      tabBody: "Body",
      tabHeaders: "Headers",
      tabParams: "Params",
      tabEnv: "Variables",
      tabHistory: "History",
      formatJson: "Format JSON",
      copyCurl: "Copy cURL",
      resJson: "Body",
      resHeaders: "Headers",
      resCurl: "Sanitized cURL",
      sendToAgent: "Send to Agent",
      sendToAgentOk: "Ask Agent",
      saveReq: "Save Copy",
      deleteReq: "Delete",
      addRow: "+ Add row",
      noResponse: "No response yet. Enter a URL and click Send (or press Ctrl/Cmd + Enter).",
      sendingHint: "Sending request via local backend (action-stdio-v1)…",
      noBodyHint: (m) => `${m} requests usually do not carry a body. Switch to Params or Headers.`,
      noHeaders: "No headers",
      noParams: "No query parameters",
      noHistory: "No request history yet",
      noMatch: "No matching endpoints",
      autoRedact: "Auto-redact",
      plainText: "Plain",
      addVar: "+ Add variable",
      savedGroup: "Saved Requests",
      httpGroupPrefix: "Workspace",
      truncatedHint: "Response exceeded 1 MiB and was truncated",
      agentTarget: "Target Agent",
      noAgent: "No active Agent",
      bannerErr: (status, secrets, agent) =>
        `Returned ${status || "Network Error"}${secrets ? ` · ${secrets} secret(s) redacted` : ""} · Send trace to ${agent}`,
      toastCopiedCurl: "Copied sanitized cURL",
      toastFormatted: "Formatted JSON body",
      toastInvalidJson: "Body is not valid JSON",
      toastSaved: "Saved to API Studio",
      toastComposed: (agent) => `Prefilled sanitized request trace for ${agent}`,
      toastNoAgent: "No active Agent available",
      toastSmokeDone: (ok, err) => `Smoke check finished: ${ok} ok, ${err} failed`,
      toastDiscovered: (n) => (n > 0 ? `Discovered ${n} .http request(s)` : "No .http / .rest files found in scope"),
      colHeader: "Header",
      colValue: "Value",
      colKey: "Query Key",
      colVar: "Variable",
      colPolicy: "Redaction",
      envVarTitle: (env) => `Value (${env})`,
      fileVarHint: "From .http file",
    },
  };

  function defaultPersistedState() {
    return {
      activeEnv: "local",
      environments: {
        local: {
          label: "local",
          vars: [
            { key: "baseUrl", value: "http://127.0.0.1:3000", secret: false },
            { key: "token", value: "", secret: true },
          ],
        },
        staging: {
          label: "staging",
          vars: [
            { key: "baseUrl", value: "https://api.example.com", secret: false },
            { key: "token", value: "", secret: true },
          ],
        },
      },
      saved: [
        {
          id: "saved:starter-health",
          source: "saved",
          name: "Health Check",
          method: "GET",
          url: "{{baseUrl}}/health",
          headers: [
            { enabled: true, key: "Accept", value: "application/json", secret: false },
          ],
          params: [],
          body: "",
        },
      ],
      history: [],
    };
  }

  const state = {
    surface: "primary",
    locale: "zh",
    permissions: new Set(),
    context: { surface: "primary", agentId: "", chatId: "", scopePaths: [] },
    agents: [],
    selectedAgentId: "",
    persisted: defaultPersistedState(),
    discovered: [],
    discoveredFiles: [],
    discoveredVars: {},
    selectedId: "saved:starter-health",
    responses: {}, // id -> response object
    reqTab: "body",
    resTab: "pretty",
    sidebarCollapsed: false,
    filter: "all",
    search: "",
    sending: false,
    smoking: false,
  };

  function t() {
    return state.locale.startsWith("en") ? I18N.en : I18N.zh;
  }

  function esc(str) {
    return String(str ?? "")
      .replace(/&/g, "&amp;")
      .replace(/</g, "&lt;")
      .replace(/>/g, "&gt;")
      .replace(/"/g, "&quot;");
  }

  function isSecretHeaderName(name) {
    return SECRET_HEADER_RE.test(String(name || "").trim());
  }

  function allEndpoints() {
    return [...state.discovered, ...state.persisted.saved];
  }

  function ensureSelection() {
    const list = allEndpoints();
    if (!list.length) {
      const fresh = makeBlankRequest();
      state.persisted.saved.unshift(fresh);
      state.selectedId = fresh.id;
      return fresh;
    }
    const found = list.find((item) => item.id === state.selectedId);
    if (found) return found;
    state.selectedId = list[0].id;
    return list[0];
  }

  function makeBlankRequest(name) {
    return {
      id: "saved:" + Date.now() + "-" + Math.random().toString(36).slice(2, 6),
      source: "saved",
      name: name || t().newRequest,
      method: "GET",
      url: "{{baseUrl}}/",
      headers: [{ enabled: true, key: "Accept", value: "application/json", secret: false }],
      params: [],
      body: "",
    };
  }

  function currentEnvVarsMap() {
    const env = state.persisted.environments[state.persisted.activeEnv];
    const map = { ...state.discoveredVars };
    const secretValues = new Set();
    if (env && Array.isArray(env.vars)) {
      for (const v of env.vars) {
        if (!v || !v.key) continue;
        map[v.key] = v.value || "";
        if (v.secret && v.value) secretValues.add(v.value);
      }
    }
    return { map, secretValues };
  }

  function interpolate(raw, map) {
    return String(raw ?? "").replace(/\{\{\s*([A-Za-z_][A-Za-z0-9_.-]*)\s*\}\}/g, (full, name) => {
      return Object.prototype.hasOwnProperty.call(map, name) ? map[name] : full;
    });
  }

  function buildFinalUrl(ep, varMap) {
    let url = interpolate(ep.url, varMap).trim();
    const activeParams = (ep.params || []).filter((p) => p && p.enabled !== false && p.key);
    if (!activeParams.length) return url;
    const sep = url.includes("?") ? "&" : "?";
    const qs = activeParams
      .map(
        (p) =>
          encodeURIComponent(interpolate(p.key, varMap)) +
          "=" +
          encodeURIComponent(interpolate(p.value, varMap)),
      )
      .join("&");
    return url + sep + qs;
  }

  function statusKind(res) {
    if (!res) return "idle";
    if (res.networkError || res.status === 0 || res.status >= 500) return "err";
    if (res.status >= 400) return "warn";
    return "ok";
  }

  function formatBytes(n) {
    const num = Number(n || 0);
    if (num < 1024) return `${num} B`;
    if (num < 1024 * 1024) return `${(num / 1024).toFixed(1)} KB`;
    return `${(num / (1024 * 1024)).toFixed(2)} MB`;
  }

  function highlightJSON(raw) {
    let formatted = raw;
    try {
      formatted = JSON.stringify(JSON.parse(raw), null, 2);
    } catch {
      return esc(raw);
    }
    return esc(formatted).replace(
      /(&quot;)(\\u[a-zA-Z0-9]{4}|\\[^u]|[^\\&]|&(?!quot;))*(&quot;)(\s*:)?|\b(true|false|null)\b|-?\d+(?:\.\d*)?(?:[eE][+\-]?\d+)?/g,
      (match) => {
        if (match.startsWith("&quot;")) {
          if (match.endsWith(":")) return `<span class="jk">${match}</span>`;
          return `<span class="js">${match}</span>`;
        }
        if (/^(true|false|null)$/.test(match)) return `<span class="jb">${match}</span>`;
        return `<span class="jn">${match}</span>`;
      },
    );
  }

  function redactSecrets(text, secretValues) {
    let out = String(text ?? "");
    for (const val of secretValues) {
      if (val && val.length >= 4) {
        out = out.split(val).join("<REDACTED>");
      }
    }
    return out;
  }

  function sanitizeRequestForShare(ep) {
    const { map, secretValues } = currentEnvVarsMap();
    const resolvedUrl = redactSecrets(buildFinalUrl(ep, map), secretValues);
    let redactedCount = 0;
    const headers = [];
    for (const h of ep.headers || []) {
      if (!h || h.enabled === false || !h.key) continue;
      const secret = Boolean(h.secret || isSecretHeaderName(h.key));
      const resolvedVal = interpolate(h.value, map);
      const maskedVal = secret ? "<REDACTED>" : redactSecrets(resolvedVal, secretValues);
      if (secret || maskedVal !== resolvedVal) redactedCount++;
      headers.push({ key: h.key, value: maskedVal });
    }
    const body = ep.body ? redactSecrets(interpolate(ep.body, map), secretValues) : "";
    return { resolvedUrl, headers, body, redactedCount };
  }

  function buildSanitizedCurl(ep) {
    const { resolvedUrl, headers, body } = sanitizeRequestForShare(ep);
    const parts = [`curl -X ${ep.method} "${resolvedUrl}"`];
    for (const h of headers) {
      parts.push(`  -H "${h.key}: ${h.value}"`);
    }
    if (body && ep.method !== "GET" && ep.method !== "HEAD") {
      parts.push(`  -d '${body.replace(/'/g, "'\\''")}'`);
    }
    return parts.join(" \\\n");
  }

  function findTargetAgent(ep) {
    if (state.surface === "workspaceTab" && state.context.agentId) {
      const matched = state.agents.find((a) => a.id === state.context.agentId);
      return matched || { id: state.context.agentId, name: "Agent" };
    }
    if (ep && ep.scopePath) {
      const byScope = state.agents.find((a) =>
        (a.scopes || []).some((s) => s.path && ep.scopePath.startsWith(s.path)),
      );
      if (byScope) return byScope;
    }
    if (state.selectedAgentId) {
      const chosen = state.agents.find((a) => a.id === state.selectedAgentId);
      if (chosen) return chosen;
    }
    return state.agents[0] || null;
  }

  function buildAgentPrompt(ep, res) {
    const { resolvedUrl, headers, body, redactedCount } = sanitizeRequestForShare(ep);
    const hdrLines = headers.map((h) => `${h.key}: ${h.value}`).join("\n");
    const isZh = !state.locale.startsWith("en");
    const isErr = !res || res.networkError || res.status >= 400;

    let heading;
    if (isZh) {
      heading = res?.networkError
        ? `刚才在本地调用 \`${ep.method} ${resolvedUrl}\` 出现网络错误（${res.networkError}），请帮我排查本地服务或接口问题：`
        : isErr
          ? `刚才调用 \`${ep.method} ${resolvedUrl}\` 返回了 **${res.status} ${res.statusText}**（耗时 ${res.latencyMs} ms），请帮我定位根因并修复：`
          : `刚才调用 \`${ep.method} ${resolvedUrl}\` 返回 **${res.status} ${res.statusText}**（耗时 ${res.latencyMs} ms），以下是接口请求与响应上下文，请帮我分析或处理：`;
    } else {
      heading = res?.networkError
        ? `Calling \`${ep.method} ${resolvedUrl}\` failed with a network error (${res.networkError}). Please help diagnose:`
        : isErr
          ? `Calling \`${ep.method} ${resolvedUrl}\` returned **${res.status} ${res.statusText}** (${res.latencyMs} ms). Please locate the root cause and fix it:`
          : `Calling \`${ep.method} ${resolvedUrl}\` returned **${res.status} ${res.statusText}** (${res.latencyMs} ms). Here is the request/response context:`;
    }

    const reqTitle = isZh
      ? `### 请求信息${redactedCount ? `（已自动脱敏 ${redactedCount} 项凭据）` : ""}`
      : `### Request${redactedCount ? ` (${redactedCount} secret(s) redacted)` : ""}`;
    const resTitle = isZh ? "### 实际响应" : "### Response";
    const respSnippet = res?.networkError
      ? `Network Error: ${res.networkError}`
      : (res?.body || "(empty body)").slice(0, 6000);
    const respFence = res?.isJson ? "json" : "text";

    return [
      heading,
      "",
      reqTitle,
      "```http",
      `${ep.method} ${resolvedUrl}`,
      hdrLines,
      body ? `\n${body.slice(0, 4000)}` : "",
      "```",
      "",
      resTitle,
      `\`\`\`${respFence}`,
      respSnippet,
      "```",
    ]
      .filter((line, idx, arr) => !(line === "" && arr[idx - 1] === ""))
      .join("\n");
  }

  let saveTimer = null;
  function schedulePersist() {
    clearTimeout(saveTimer);
    saveTimer = setTimeout(() => {
      if (!state.permissions.has("storage:plugin")) return;
      window.lever.storage.set(STORAGE_KEY, JSON.stringify(state.persisted)).catch(() => {});
    }, 180);
  }

  async function persistNow() {
    clearTimeout(saveTimer);
    if (!state.permissions.has("storage:plugin")) return;
    await window.lever.storage.set(STORAGE_KEY, JSON.stringify(state.persisted)).catch(() => {});
  }

  function syncPrimaryBadge() {
    if (state.surface !== "primary") return;
    const errs = allEndpoints().filter((ep) => {
      const r = state.responses[ep.id];
      return r && (r.networkError || r.status >= 400);
    }).length;
    window.lever.ui
      .setBadge(errs > 0 ? { count: errs, tone: "danger" } : null)
      .catch(() => {});
  }

  async function discoverWorkspaceHttpFiles(showFeedback) {
    let scopePaths = [];
    if (state.surface === "workspaceTab") {
      scopePaths = Array.isArray(state.context.scopePaths) ? state.context.scopePaths : [];
    } else {
      const set = new Set();
      for (const a of state.agents) {
        for (const s of a.scopes || []) {
          if (s && s.path) set.add(s.path);
        }
      }
      scopePaths = [...set];
    }
    if (!scopePaths.length) {
      state.discovered = [];
      state.discoveredFiles = [];
      state.discoveredVars = {};
      render();
      return;
    }
    try {
      const data = await window.lever.backend.invoke("discover_http_files", { scopePaths });
      state.discovered = Array.isArray(data?.requests) ? data.requests : [];
      state.discoveredFiles = Array.isArray(data?.files) ? data.files : [];
      state.discoveredVars = data && typeof data.variables === "object" && data.variables ? data.variables : {};
      if (state.discovered.length && state.selectedId === "saved:starter-health") {
        state.selectedId = state.discovered[0].id;
      }
      render();
      if (showFeedback) {
        window.lever.ui.toast(t().toastDiscovered(state.discovered.length), "info");
      }
    } catch (err) {
      if (showFeedback) {
        window.lever.ui.toast(err.message || "Discovery failed", "error");
      }
    }
  }

  async function sendCurrentRequest() {
    if (state.sending) return;
    const ep = ensureSelection();
    const { map } = currentEnvVarsMap();
    const finalUrl = buildFinalUrl(ep, map);
    const headers = (ep.headers || [])
      .filter((h) => h && h.enabled !== false && h.key)
      .map((h) => ({
        enabled: true,
        key: interpolate(h.key, map),
        value: interpolate(h.value, map),
      }));
    const body = ep.method === "GET" || ep.method === "HEAD" ? "" : interpolate(ep.body || "", map);

    state.sending = true;
    render();
    try {
      const res = await window.lever.backend.invoke("send_request", {
        method: ep.method,
        url: finalUrl,
        headers,
        body,
        timeoutSeconds: 20,
      });
      state.responses[ep.id] = res;
      state.persisted.history = [
        {
          id: "hist:" + Date.now(),
          at: new Date().toLocaleTimeString([], { hour: "2-digit", minute: "2-digit", second: "2-digit" }),
          method: ep.method,
          url: ep.url,
          status: res.status,
          latencyMs: res.latencyMs,
          endpointId: ep.id,
        },
        ...(state.persisted.history || []),
      ].slice(0, 20);
      schedulePersist();
      syncPrimaryBadge();
    } catch (err) {
      state.responses[ep.id] = {
        status: 0,
        statusText: "Error",
        latencyMs: 0,
        sizeBytes: 0,
        headers: [],
        body: "",
        isJson: false,
        networkError: err.message || "Request failed",
      };
      syncPrimaryBadge();
    } finally {
      state.sending = false;
      render();
    }
  }

  async function runSmokeCheck() {
    if (state.smoking) return;
    const eps = allEndpoints().slice(0, 32);
    if (!eps.length) return;
    const { map } = currentEnvVarsMap();
    const items = eps.map((ep) => ({
      id: ep.id,
      method: ep.method,
      url: buildFinalUrl(ep, map),
      headers: (ep.headers || [])
        .filter((h) => h && h.enabled !== false && h.key)
        .map((h) => ({
          enabled: true,
          key: interpolate(h.key, map),
          value: interpolate(h.value, map),
        })),
      body: ep.method === "GET" || ep.method === "HEAD" ? "" : interpolate(ep.body || "", map),
      timeoutSeconds: 10,
    }));

    state.smoking = true;
    render();
    try {
      const data = await window.lever.backend.invoke("batch_check", { items });
      const results = Array.isArray(data?.results) ? data.results : [];
      let ok = 0;
      let err = 0;
      for (const r of results) {
        const prev = state.responses[r.id] || {};
        state.responses[r.id] = {
          ...prev,
          status: r.status,
          statusText: r.statusText,
          latencyMs: r.latencyMs,
          sizeBytes: r.sizeBytes,
          networkError: r.networkError || "",
        };
        if (r.networkError || r.status === 0 || r.status >= 400) err++;
        else ok++;
      }
      syncPrimaryBadge();
      window.lever.ui.toast(t().toastSmokeDone(ok, err), err > 0 ? "warning" : "success");
    } catch (err) {
      window.lever.ui.toast(err.message || "Smoke check failed", "error");
    } finally {
      state.smoking = false;
      render();
    }
  }

  async function sendTraceToAgent() {
    const ep = ensureSelection();
    const target = findTargetAgent(ep);
    if (!target || !target.id) {
      window.lever.ui.toast(t().toastNoAgent, "warning");
      return;
    }
    const text = buildAgentPrompt(ep, state.responses[ep.id]);
    const payload = {
      agentId: target.id,
      mode: state.surface === "workspaceTab" ? "chat" : "topic",
      text,
    };
    if (state.surface === "workspaceTab" && state.context.chatId) {
      payload.chatId = state.context.chatId;
    }
    await window.lever.chat.compose(payload);
    window.lever.ui.toast(t().toastComposed(target.name), "success");
  }

  function renderSidebar() {
    const tr = t();
    const list = allEndpoints();
    const q = state.search.trim().toLowerCase();
    const filtered = list.filter((ep) => {
      const res = state.responses[ep.id];
      if (state.filter === "error" && (!res || (!res.networkError && res.status < 400))) {
        return false;
      }
      if (state.filter === "httpfile" && ep.source !== "httpfile") return false;
      if (q) {
        const hay = `${ep.name} ${ep.url} ${ep.method} ${ep.filePath || ""}`.toLowerCase();
        if (!hay.includes(q)) return false;
      }
      return true;
    });

    const groups = new Map();
    for (const ep of filtered) {
      const key =
        ep.source === "httpfile"
          ? `${ep.filePath || ".http"}`
          : tr.savedGroup;
      if (!groups.has(key)) groups.set(key, []);
      groups.get(key).push(ep);
    }

    let groupsHtml = "";
    for (const [label, items] of groups.entries()) {
      groupsHtml += `
        <div>
          <div class="group-label">
            <span class="group-label-text" title="${esc(label)}">${esc(label)}</span>
            <span class="tabular">${items.length}</span>
          </div>
          ${items
            .map((ep) => {
              const res = state.responses[ep.id];
              const kind = statusKind(res);
              return `
                <button class="ep-row ${ep.id === state.selectedId ? "active" : ""}" data-ep-id="${esc(ep.id)}" type="button">
                  <span class="verb verb-${esc(ep.method)}">${esc(ep.method)}</span>
                  <span class="ep-info">
                    <span class="ep-name">${esc(ep.name)}</span>
                    <span class="ep-path mono">${esc(ep.url.replace("{{baseUrl}}", ""))}</span>
                  </span>
                  <span class="status-dot ${kind}" title="${res ? esc(res.networkError || String(res.status)) : ""}"></span>
                </button>
              `;
            })
            .join("")}
        </div>
      `;
    }

    const total = list.length;
    const errs = list.filter((ep) => {
      const r = state.responses[ep.id];
      return r && (r.networkError || r.status >= 400);
    }).length;

    return `
      <aside class="secondary-sidebar ${state.sidebarCollapsed ? "collapsed" : ""}" aria-label="${esc(tr.title)}">
        <div class="sidebar-header">
          <span class="sidebar-title">${esc(tr.title)}</span>
          <div style="display:flex;align-items:center;gap:2px;">
            <button class="btn btn-icon" data-act="refresh-http" title="${esc(tr.refreshHttp)}" aria-label="${esc(tr.refreshHttp)}" type="button">
              <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8"><path d="M21 12a9 9 0 1 1-2.64-6.36"/><path d="M21 3v6h-6"/></svg>
            </button>
            <button class="btn btn-icon" data-act="new-req" id="btnNewReq" title="${esc(tr.newRequest)}" aria-label="${esc(tr.newRequest)}" type="button">
              <svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><path d="M12 5v14"/><path d="M5 12h14"/></svg>
            </button>
            <button class="btn btn-icon" data-act="collapse-sidebar" title="${esc(tr.collapseSidebar)}" aria-label="${esc(tr.collapseSidebar)}" type="button">
              <svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8"><rect width="18" height="18" x="3" y="3" rx="2"/><path d="M9 3v18"/></svg>
            </button>
          </div>
        </div>
        <div class="sidebar-controls">
          <div class="search-wrap">
            <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8"><circle cx="11" cy="11" r="8"/><path d="m21 21-4.3-4.3"/></svg>
            <input class="search-input" id="epSearch" value="${esc(state.search)}" placeholder="${esc(tr.searchPlaceholder)}" />
          </div>
          <div class="segmented" style="width:100%;">
            <button data-act="filter" data-val="all" class="${state.filter === "all" ? "active" : ""}" style="flex:1" type="button">${esc(tr.filterAll)}</button>
            <button data-act="filter" data-val="error" class="${state.filter === "error" ? "active" : ""}" style="flex:1" type="button">${esc(tr.filterError)}</button>
            <button data-act="filter" data-val="httpfile" class="${state.filter === "httpfile" ? "active" : ""}" style="flex:1" type="button">${esc(tr.filterHttp)}</button>
          </div>
        </div>
        <div class="sidebar-list" id="sidebarList">
          ${groupsHtml || `<div class="empty-state">${esc(tr.noMatch)}</div>`}
        </div>
        <div class="sidebar-footer">
          <span class="sidebar-summary tabular">${state.smoking ? esc(tr.smokeRunning) : esc(tr.smokeSummary(errs, total))}</span>
          <button class="btn btn-sm" id="btnSmokeCheck" data-act="smoke" ${state.smoking || !total ? "disabled" : ""} type="button">${esc(tr.smokeCheck)}</button>
        </div>
      </aside>
    `;
  }

  function renderReqTabContent(ep) {
    const tr = t();
    if (state.reqTab === "body") {
      if (ep.method === "GET" || ep.method === "HEAD") {
        return `<div class="empty-state">${esc(tr.noBodyHint(ep.method))}</div>`;
      }
      return `<textarea class="body-editor" id="bodyEditor" spellcheck="false" placeholder='{"key": "value"}'>${esc(ep.body || "")}</textarea>`;
    }

    if (state.reqTab === "headers") {
      const rows = (ep.headers || [])
        .map((h, idx) => {
          const isSec = Boolean(h.secret || isSecretHeaderName(h.key));
          return `
            <tr>
              <td style="width:26px;"><input type="checkbox" ${h.enabled !== false ? "checked" : ""} data-kv="headers" data-field="enabled" data-idx="${idx}" /></td>
              <td><input class="kv-input" value="${esc(h.key)}" placeholder="Header-Name" data-kv="headers" data-field="key" data-idx="${idx}" /></td>
              <td><input class="kv-input" value="${esc(h.value)}" placeholder="Value" data-kv="headers" data-field="value" data-idx="${idx}" /></td>
              <td style="width:74px;text-align:right;">${isSec ? `<span class="secret-pill">${esc(tr.autoRedact)}</span>` : ""}</td>
              <td style="width:28px;"><button class="btn btn-icon" data-act="del-kv" data-kv="headers" data-idx="${idx}" type="button" aria-label="${esc(tr.deleteReq)}">×</button></td>
            </tr>
          `;
        })
        .join("");
      return `
        <table class="kv-table">
          <thead><tr><th></th><th>${esc(tr.colHeader)}</th><th>${esc(tr.colValue)}</th><th></th><th></th></tr></thead>
          <tbody>${rows || `<tr><td colspan="5" class="empty-state">${esc(tr.noHeaders)}</td></tr>`}</tbody>
        </table>
        <div class="kv-add-row">
          <button class="btn btn-sm btn-ghost" data-act="add-kv" data-kv="headers" type="button">${esc(tr.addRow)}</button>
        </div>
      `;
    }

    if (state.reqTab === "params") {
      const rows = (ep.params || [])
        .map(
          (p, idx) => `
          <tr>
            <td style="width:26px;"><input type="checkbox" ${p.enabled !== false ? "checked" : ""} data-kv="params" data-field="enabled" data-idx="${idx}" /></td>
            <td><input class="kv-input" value="${esc(p.key)}" placeholder="param" data-kv="params" data-field="key" data-idx="${idx}" /></td>
            <td><input class="kv-input" value="${esc(p.value)}" placeholder="value" data-kv="params" data-field="value" data-idx="${idx}" /></td>
            <td style="width:28px;"><button class="btn btn-icon" data-act="del-kv" data-kv="params" data-idx="${idx}" type="button" aria-label="${esc(tr.deleteReq)}">×</button></td>
          </tr>
        `,
        )
        .join("");
      return `
        <table class="kv-table">
          <thead><tr><th></th><th>${esc(tr.colKey)}</th><th>${esc(tr.colValue)}</th><th></th></tr></thead>
          <tbody>${rows || `<tr><td colspan="4" class="empty-state">${esc(tr.noParams)}</td></tr>`}</tbody>
        </table>
        <div class="kv-add-row">
          <button class="btn btn-sm btn-ghost" data-act="add-kv" data-kv="params" type="button">${esc(tr.addRow)}</button>
        </div>
      `;
    }

    if (state.reqTab === "env") {
      const env = state.persisted.environments[state.persisted.activeEnv];
      const vars = env?.vars || [];
      const rows = vars
        .map(
          (v, idx) => `
          <tr>
            <td><input class="kv-input" value="${esc(v.key)}" placeholder="baseUrl" data-env-idx="${idx}" data-field="key" /></td>
            <td><input class="kv-input" type="${v.secret ? "password" : "text"}" value="${esc(v.value)}" placeholder="http://127.0.0.1:3000" data-env-idx="${idx}" data-field="value" /></td>
            <td style="width:94px;">
              <button class="btn btn-sm btn-ghost" data-act="toggle-var-secret" data-idx="${idx}" type="button">
                <span class="secret-pill">${esc(v.secret ? tr.autoRedact : tr.plainText)}</span>
              </button>
            </td>
            <td style="width:28px;"><button class="btn btn-icon" data-act="del-var" data-idx="${idx}" type="button">×</button></td>
          </tr>
        `,
        )
        .join("");

      const fileVarRows = Object.entries(state.discoveredVars)
        .map(
          ([k, v]) => `
          <tr>
            <td class="mono">{{${esc(k)}}}</td>
            <td class="mono" style="color:var(--muted-foreground);">${esc(v)}</td>
            <td colspan="2"><span class="secret-pill">${esc(tr.fileVarHint)}</span></td>
          </tr>
        `,
        )
        .join("");

      return `
        <table class="kv-table">
          <thead><tr><th>${esc(tr.colVar)}</th><th>${esc(tr.envVarTitle(env?.label || state.persisted.activeEnv))}</th><th>${esc(tr.colPolicy)}</th><th></th></tr></thead>
          <tbody>${rows}${fileVarRows}</tbody>
        </table>
        <div class="kv-add-row">
          <button class="btn btn-sm btn-ghost" data-act="add-var" type="button">${esc(tr.addVar)}</button>
        </div>
      `;
    }

    const hist = state.persisted.history || [];
    if (!hist.length) return `<div class="empty-state">${esc(tr.noHistory)}</div>`;
    return hist
      .map(
        (h) => `
        <div class="history-row" data-act="pick-history" data-ep-id="${esc(h.endpointId)}">
          <div style="display:flex;align-items:center;gap:8px;min-width:0;">
            <span class="verb verb-${esc(h.method)}">${esc(h.method)}</span>
            <span class="mono" style="overflow:hidden;text-overflow:ellipsis;white-space:nowrap;">${esc(h.url)}</span>
          </div>
          <div style="display:flex;align-items:center;gap:8px;flex-shrink:0;color:var(--muted-foreground);" class="tabular">
            <span>${h.status || "ERR"}</span>
            <span>${h.latencyMs} ms</span>
            <span>${esc(h.at)}</span>
          </div>
        </div>
      `,
      )
      .join("");
  }

  function renderResContent(ep) {
    const tr = t();
    if (state.sending) {
      return `<div class="loading-state"><span class="spinner"></span><span>${esc(tr.sendingHint)}</span></div>`;
    }
    const res = state.responses[ep.id];
    if (!res) {
      return `<div class="empty-state">${esc(tr.noResponse)}</div>`;
    }

    const isErr = Boolean(res.networkError || res.status === 0 || res.status >= 400);
    const { redactedCount } = sanitizeRequestForShare(ep);
    const targetAgent = findTargetAgent(ep);
    const banner = isErr
      ? `
        <div class="handoff-banner ${res.status >= 400 && res.status < 500 ? "warn" : ""}">
          <div class="handoff-banner-text">
            <span>${esc(tr.bannerErr(res.status, redactedCount, targetAgent ? targetAgent.name : "Agent"))}</span>
          </div>
          <button class="btn btn-sm btn-primary" id="btnSendAgentBanner" data-act="send-agent" ${!targetAgent ? "disabled" : ""} type="button">${esc(tr.sendToAgent)}</button>
        </div>
      `
      : "";

    if (state.resTab === "headers") {
      const rows = (res.headers || [])
        .map(
          (h) => `<tr><td class="mono" style="font-weight:500;">${esc(h.key)}</td><td class="mono" style="color:var(--subtle-foreground);">${esc(h.value)}</td></tr>`,
        )
        .join("");
      return `${banner}<table class="kv-table"><thead><tr><th>Header</th><th>Value</th></tr></thead><tbody>${rows || `<tr><td colspan="2" class="empty-state">${esc(tr.noHeaders)}</td></tr>`}</tbody></table>`;
    }

    if (state.resTab === "curl") {
      return `${banner}<pre class="json-pre">${esc(buildSanitizedCurl(ep))}</pre>`;
    }

    if (res.networkError) {
      return `${banner}<pre class="json-pre">${esc(res.networkError)}</pre>`;
    }

    const truncNote = res.truncated
      ? `<div style="margin-bottom:8px;font-size:11.5px;color:var(--muted-foreground);">${esc(tr.truncatedHint)}</div>`
      : "";
    const bodyHtml = res.isJson ? highlightJSON(res.body) : esc(res.body || "(empty body)");
    return `${banner}${truncNote}<pre class="json-pre" id="responseBody">${bodyHtml}</pre>`;
  }

  function render() {
    const app = document.getElementById("app");
    const tr = t();
    const ep = ensureSelection();
    const isPrimary = state.surface === "primary";
    const { map } = currentEnvVarsMap();
    const resolvedUrl = buildFinalUrl(ep, map);
    const res = state.responses[ep.id];
    const kind = statusKind(res);
    const targetAgent = findTargetAgent(ep);
    const envKeys = Object.keys(state.persisted.environments);

    app.dataset.surface = state.surface;

    const contextLeft = isPrimary
      ? `
        ${state.sidebarCollapsed ? `<button class="btn btn-icon" data-act="expand-sidebar" title="${esc(tr.expandSidebar)}" aria-label="${esc(tr.expandSidebar)}" type="button"><svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8"><rect width="18" height="18" x="3" y="3" rx="2"/><path d="M9 3v18"/></svg></button>` : ""}
        <input class="req-name-input" id="reqNameInput" value="${esc(ep.name)}" aria-label="Request Name" />
        ${ep.source === "httpfile" ? `<span class="source-badge mono">${esc(ep.filePath || ".http")}</span>` : ""}
      `
      : `
        <select class="select-pill" id="tabEpPicker" aria-label="Endpoint">
          ${allEndpoints()
            .map((item) => {
              const r = state.responses[item.id];
              const suffix = r ? ` (${r.status || "ERR"})` : "";
              return `<option value="${esc(item.id)}" ${item.id === ep.id ? "selected" : ""}>[${esc(item.method)}] ${esc(item.name)}${suffix}</option>`;
            })
            .join("")}
        </select>
        <button class="btn btn-icon" data-act="new-req" title="${esc(tr.newRequest)}" aria-label="${esc(tr.newRequest)}" type="button">
          <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><path d="M12 5v14"/><path d="M5 12h14"/></svg>
        </button>
        <button class="btn btn-icon" data-act="refresh-http" title="${esc(tr.refreshHttp)}" aria-label="${esc(tr.refreshHttp)}" type="button">
          <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8"><path d="M21 12a9 9 0 1 1-2.64-6.36"/><path d="M21 3v6h-6"/></svg>
        </button>
      `;

    const agentSelectHtml =
      isPrimary && state.agents.length
        ? `
          <select class="select-pill" id="agentPicker" aria-label="${esc(tr.agentTarget)}" style="max-width:140px;">
            ${state.agents
              .map(
                (a) =>
                  `<option value="${esc(a.id)}" ${targetAgent && targetAgent.id === a.id ? "selected" : ""}>${esc(a.name)}</option>`,
              )
              .join("")}
          </select>
        `
        : "";

    const contextRight = `
      <div class="segmented">
        ${envKeys
          .map(
            (key) =>
              `<button data-act="set-env" data-val="${esc(key)}" class="${state.persisted.activeEnv === key ? "active" : ""}" type="button">${esc(state.persisted.environments[key].label || key)}</button>`,
          )
          .join("")}
      </div>
      ${agentSelectHtml}
      ${isPrimary && targetAgent && state.permissions.has("ui:navigate") ? `<button class="btn btn-sm" data-act="jump-agent" type="button">${esc(tr.jumpAgent)}</button>` : ""}
      ${ep.source === "httpfile" ? `<button class="btn btn-sm" data-act="save-copy" type="button">${esc(tr.saveReq)}</button>` : `<button class="btn btn-sm btn-ghost" data-act="del-req" type="button">${esc(tr.deleteReq)}</button>`}
    `;

    const verbColorKey =
      ep.method === "PUT" || ep.method === "PATCH"
        ? "patch"
        : ["GET", "POST", "DELETE"].includes(ep.method)
          ? ep.method.toLowerCase()
          : "other";

    app.innerHTML = `
      ${isPrimary ? renderSidebar() : ""}
      <div class="studio-main">
        <div class="context-bar">
          <div class="context-left">${contextLeft}</div>
          <div class="context-right">${contextRight}</div>
        </div>

        <div class="url-bar-wrap">
          <div class="url-bar">
            <div class="url-compound">
              <select class="method-select" id="methodSelect" style="color:var(--verb-${verbColorKey});" aria-label="HTTP Method">
                ${METHODS.map((m) => `<option value="${m}" ${m === ep.method ? "selected" : ""}>${m}</option>`).join("")}
              </select>
              <input class="url-input" id="urlInput" value="${esc(ep.url)}" spellcheck="false" placeholder="http://127.0.0.1:3000/api/..." aria-label="Request URL" />
            </div>
            <button class="btn btn-primary send-btn" id="btnSend" data-act="send" ${state.sending ? "disabled" : ""} type="button">
              ${state.sending ? esc(tr.sending) : esc(tr.send)}
            </button>
          </div>
          <div class="resolved-preview">
            <span class="resolved-url mono" id="resolvedUrl">${esc(tr.resolvedLabel)}${esc(resolvedUrl)}</span>
            <span style="flex-shrink:0;" id="ctxMeta">${
              !isPrimary && state.context.scopePaths?.length
                ? esc(state.discoveredFiles.length ? `.http (${state.discovered.length})` : tr.noCorsHint)
                : esc(tr.noCorsHint)
            }</span>
          </div>
        </div>

        <div class="studio-split">
          <section class="req-section">
            <div class="section-bar">
              <div class="segmented">
                <button data-act="req-tab" data-val="body" class="${state.reqTab === "body" ? "active" : ""}" type="button">${esc(tr.tabBody)}</button>
                <button data-act="req-tab" data-val="headers" class="${state.reqTab === "headers" ? "active" : ""}" type="button">${esc(tr.tabHeaders)} (${(ep.headers || []).length})</button>
                <button data-act="req-tab" data-val="params" class="${state.reqTab === "params" ? "active" : ""}" type="button">${esc(tr.tabParams)} (${(ep.params || []).length})</button>
                <button data-act="req-tab" data-val="env" class="${state.reqTab === "env" ? "active" : ""}" type="button">${esc(tr.tabEnv)}</button>
                <button data-act="req-tab" data-val="history" class="${state.reqTab === "history" ? "active" : ""}" type="button">${esc(tr.tabHistory)}</button>
              </div>
              <div class="section-bar-actions">
                ${state.reqTab === "body" && ep.method !== "GET" && ep.method !== "HEAD" ? `<button class="btn btn-sm btn-ghost" data-act="format-json" type="button">${esc(tr.formatJson)}</button>` : ""}
                <button class="btn btn-sm btn-ghost" data-act="copy-curl" type="button">${esc(tr.copyCurl)}</button>
              </div>
            </div>
            <div class="section-content">${renderReqTabContent(ep)}</div>
          </section>

          <section class="res-section">
            <div class="section-bar">
              <div class="res-metrics" id="responseMetrics">
                ${
                  res
                    ? `
                      <span class="status-pill ${kind} tabular" id="responseStatus">${
                        res.networkError
                          ? esc(res.statusText || "Error")
                          : `${res.status} ${esc(res.statusText)}`
                      }</span>
                      <span class="tabular">${res.latencyMs} ms</span>
                      <span class="tabular">${formatBytes(res.sizeBytes)}</span>
                    `
                    : `<span class="status-pill idle" id="responseStatus">${esc(tr.resJson)}</span>`
                }
              </div>
              <div class="section-bar-actions">
                <div class="segmented">
                  <button data-act="res-tab" data-val="pretty" class="${state.resTab === "pretty" ? "active" : ""}" type="button">${esc(tr.resJson)}</button>
                  <button data-act="res-tab" data-val="headers" class="${state.resTab === "headers" ? "active" : ""}" type="button">${esc(tr.resHeaders)}</button>
                  <button data-act="res-tab" data-val="curl" class="${state.resTab === "curl" ? "active" : ""}" type="button">${esc(tr.resCurl)}</button>
                </div>
                ${
                  res && !res.networkError && res.status > 0 && res.status < 400
                    ? `<button class="btn btn-sm" id="btnSendAgentOk" data-act="send-agent" ${!targetAgent ? "disabled" : ""} type="button">${esc(tr.sendToAgentOk)}</button>`
                    : ""
                }
              </div>
            </div>
            <div class="section-content">${renderResContent(ep)}</div>
          </section>
        </div>
      </div>
    `;
  }

  function updateResolvedPreviewOnly() {
    const el = document.getElementById("resolvedUrl");
    if (!el) return;
    const ep = ensureSelection();
    const { map } = currentEnvVarsMap();
    el.textContent = t().resolvedLabel + buildFinalUrl(ep, map);
  }

  // Event delegation
  document.addEventListener("click", async (e) => {
    const epRow = e.target.closest("[data-ep-id]");
    if (epRow && !epRow.dataset.act) {
      state.selectedId = epRow.dataset.epId;
      render();
      return;
    }

    const btn = e.target.closest("[data-act]");
    if (!btn) return;
    const act = btn.dataset.act;
    const ep = ensureSelection();

    if (act === "send") {
      await sendCurrentRequest();
    } else if (act === "req-tab") {
      state.reqTab = btn.dataset.val;
      render();
    } else if (act === "res-tab") {
      state.resTab = btn.dataset.val;
      render();
    } else if (act === "set-env") {
      state.persisted.activeEnv = btn.dataset.val;
      schedulePersist();
      render();
    } else if (act === "filter") {
      state.filter = btn.dataset.val;
      render();
    } else if (act === "collapse-sidebar") {
      state.sidebarCollapsed = true;
      render();
    } else if (act === "expand-sidebar") {
      state.sidebarCollapsed = false;
      render();
    } else if (act === "new-req") {
      const fresh = makeBlankRequest();
      state.persisted.saved.unshift(fresh);
      state.selectedId = fresh.id;
      await persistNow();
      render();
      document.getElementById("urlInput")?.focus();
    } else if (act === "save-copy") {
      const clone = {
        ...JSON.parse(JSON.stringify(ep)),
        id: "saved:" + Date.now(),
        source: "saved",
      };
      delete clone.filePath;
      delete clone.scopePath;
      state.persisted.saved.unshift(clone);
      state.selectedId = clone.id;
      await persistNow();
      render();
      window.lever.ui.toast(t().toastSaved, "success");
    } else if (act === "del-req") {
      state.persisted.saved = state.persisted.saved.filter((item) => item.id !== ep.id);
      delete state.responses[ep.id];
      await persistNow();
      syncPrimaryBadge();
      render();
    } else if (act === "add-kv") {
      const kind = btn.dataset.kv;
      if (!Array.isArray(ep[kind])) ep[kind] = [];
      ep[kind].push({ enabled: true, key: "", value: "", secret: false });
      schedulePersist();
      render();
    } else if (act === "del-kv") {
      const kind = btn.dataset.kv;
      const idx = Number(btn.dataset.idx);
      if (Array.isArray(ep[kind])) ep[kind].splice(idx, 1);
      schedulePersist();
      render();
    } else if (act === "add-var") {
      const env = state.persisted.environments[state.persisted.activeEnv];
      if (env) {
        env.vars.push({ key: "", value: "", secret: false });
        schedulePersist();
        render();
      }
    } else if (act === "del-var") {
      const env = state.persisted.environments[state.persisted.activeEnv];
      if (env) {
        env.vars.splice(Number(btn.dataset.idx), 1);
        schedulePersist();
        render();
      }
    } else if (act === "toggle-var-secret") {
      const env = state.persisted.environments[state.persisted.activeEnv];
      const item = env?.vars?.[Number(btn.dataset.idx)];
      if (item) {
        item.secret = !item.secret;
        schedulePersist();
        render();
      }
    } else if (act === "format-json") {
      try {
        ep.body = JSON.stringify(JSON.parse(ep.body || ""), null, 2);
        schedulePersist();
        render();
        window.lever.ui.toast(t().toastFormatted, "success");
      } catch {
        window.lever.ui.toast(t().toastInvalidJson, "warning");
      }
    } else if (act === "copy-curl") {
      try {
        await navigator.clipboard.writeText(buildSanitizedCurl(ep));
        window.lever.ui.toast(t().toastCopiedCurl, "success");
      } catch {
        state.resTab = "curl";
        render();
      }
    } else if (act === "send-agent") {
      await sendTraceToAgent();
    } else if (act === "jump-agent") {
      const target = findTargetAgent(ep);
      if (target && target.id) {
        await window.lever.ui.navigate({ target: "agent", agentId: target.id });
      }
    } else if (act === "smoke") {
      await runSmokeCheck();
    } else if (act === "refresh-http") {
      await discoverWorkspaceHttpFiles(true);
    } else if (act === "pick-history") {
      const id = btn.dataset.epId;
      if (allEndpoints().some((x) => x.id === id)) {
        state.selectedId = id;
        render();
      }
    }
  });

  document.addEventListener("input", (e) => {
    const el = e.target;
    const ep = ensureSelection();
    if (el.id === "epSearch") {
      state.search = el.value;
      const list = document.getElementById("sidebarList");
      if (list) {
        const scrollTop = list.scrollTop;
        render();
        const search = document.getElementById("epSearch");
        if (search) {
          search.focus();
          search.setSelectionRange(search.value.length, search.value.length);
        }
        const nextList = document.getElementById("sidebarList");
        if (nextList) nextList.scrollTop = scrollTop;
      }
    } else if (el.id === "urlInput") {
      ep.url = el.value;
      updateResolvedPreviewOnly();
      if (ep.source === "saved") schedulePersist();
    } else if (el.id === "reqNameInput") {
      ep.name = el.value;
      const activeName = document.querySelector(".ep-row.active .ep-name");
      if (activeName) activeName.textContent = ep.name;
      if (ep.source === "saved") schedulePersist();
    } else if (el.id === "bodyEditor") {
      ep.body = el.value;
      if (ep.source === "saved") schedulePersist();
    } else if (el.dataset.kv) {
      const kind = el.dataset.kv;
      const idx = Number(el.dataset.idx);
      const field = el.dataset.field;
      const row = ep[kind]?.[idx];
      if (row) {
        row[field] = el.value;
        if (kind === "headers" && field === "key") {
          row.secret = isSecretHeaderName(row.key);
        }
        if (kind === "params") updateResolvedPreviewOnly();
        if (ep.source === "saved") schedulePersist();
      }
    } else if (el.dataset.envIdx !== undefined) {
      const env = state.persisted.environments[state.persisted.activeEnv];
      const item = env?.vars?.[Number(el.dataset.envIdx)];
      if (item) {
        item[el.dataset.field] = el.value;
        updateResolvedPreviewOnly();
        schedulePersist();
      }
    }
  });

  document.addEventListener("change", (e) => {
    const el = e.target;
    const ep = ensureSelection();
    if (el.id === "methodSelect") {
      ep.method = el.value;
      if (ep.source === "saved") schedulePersist();
      render();
    } else if (el.id === "tabEpPicker") {
      state.selectedId = el.value;
      render();
    } else if (el.id === "agentPicker") {
      state.selectedAgentId = el.value;
      render();
    } else if (el.dataset.kv && el.dataset.field === "enabled") {
      const row = ep[el.dataset.kv]?.[Number(el.dataset.idx)];
      if (row) {
        row.enabled = el.checked;
        if (el.dataset.kv === "params") updateResolvedPreviewOnly();
        if (ep.source === "saved") schedulePersist();
      }
    }
  });

  document.addEventListener("keydown", (e) => {
    if ((e.metaKey || e.ctrlKey) && e.key === "Enter") {
      e.preventDefault();
      sendCurrentRequest();
    }
  });

  async function boot() {
    const hostState = await window.lever.ready();
    state.surface = hostState.context?.surface || (hostState.viewId === "runner" ? "workspaceTab" : "primary");
    state.locale = String(hostState.locale || "zh-CN");
    state.permissions = new Set(hostState.permissions || []);
    state.context = hostState.context || { surface: state.surface };

    window.lever.on("locale", (loc) => {
      state.locale = String(loc || "zh-CN");
      render();
    });
    window.lever.on("context", (ctx) => {
      const prevScopes = JSON.stringify(state.context?.scopePaths || []);
      state.context = ctx || { surface: state.surface };
      const nextScopes = JSON.stringify(state.context?.scopePaths || []);
      render();
      if (state.surface === "workspaceTab" && prevScopes !== nextScopes) {
        discoverWorkspaceHttpFiles(false);
      }
    });

    if (state.permissions.has("storage:plugin")) {
      try {
        const raw = await window.lever.storage.get(STORAGE_KEY);
        if (raw) {
          const parsed = JSON.parse(raw);
          if (parsed && typeof parsed === "object") {
            const base = defaultPersistedState();
            state.persisted = {
              activeEnv: parsed.activeEnv && parsed.environments?.[parsed.activeEnv] ? parsed.activeEnv : base.activeEnv,
              environments: parsed.environments && Object.keys(parsed.environments).length ? parsed.environments : base.environments,
              saved: Array.isArray(parsed.saved) && parsed.saved.length ? parsed.saved : base.saved,
              history: Array.isArray(parsed.history) ? parsed.history.slice(0, 20) : [],
            };
          }
        }
      } catch {
        state.persisted = defaultPersistedState();
      }
    }

    if (state.permissions.has("agents:read")) {
      try {
        const agents = await window.lever.agents.list();
        state.agents = Array.isArray(agents) ? agents.filter((a) => !a.archived) : [];
        if (state.agents.length && !state.selectedAgentId) {
          state.selectedAgentId = state.agents[0].id;
        }
      } catch {
        state.agents = [];
      }
    }

    ensureSelection();
    render();
    discoverWorkspaceHttpFiles(false);
  }

  boot().catch((err) => {
    const app = document.getElementById("app");
    if (app) {
      app.innerHTML = `<div class="boot-state">${esc(t().connectFailed)}: ${esc(err.message)}</div>`;
    }
  });
})();

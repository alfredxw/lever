import { Buffer } from "node:buffer";
import { createHash, randomUUID } from "node:crypto";
import { realpath } from "node:fs/promises";
import { validateHeaderName, validateHeaderValue } from "node:http";
import { isAbsolute, resolve } from "node:path";
import { StringDecoder } from "node:string_decoder";

/**
 * Cordis plugin bridging DeepSeek Harness core services to ACP v1 stdio with
 * real-time token streaming, native mid-turn steering, and per-model metadata.
 */
export const name = "lever-dsh-acp";
export const inject = ["agents", "llm", "sessionPersistence", "sessions", "loader"];

const PROTOCOL_VERSION = 1;
const DEFAULT_SESSION_LIST_PAGE_SIZE = 100;
const MODEL_CONFIG_ID = "model";
const REASONING_CONFIG_ID = "reasoning_effort";
const PROVIDER_DEFAULT_REASONING_VALUE = "";
const LEGACY_FLASH_MODEL = '["deepseek-official","deepseek-v4-flash"]';
const CURRENT_FLASH_MODEL = '["deepseek-official","deepseek-flash"]';
const IMAGE_MEDIA_TYPES = ["image/png", "image/jpeg", "image/webp", "image/gif"];
const CANONICAL_BASE64 = /^(?:[A-Za-z0-9+/]{4})*(?:[A-Za-z0-9+/]{2}==|[A-Za-z0-9+/]{3}=)?$/;
const VALID_SERVER_NAME = /^[A-Za-z0-9_-]{1,32}$/;

class RpcError extends Error {
  constructor(code, message) {
    super(message);
    this.name = "RpcError";
    this.code = code;
  }
}

const invalidParams = (detail) => new RpcError(-32602, detail);
const methodNotFound = (detail) => new RpcError(-32601, detail);
const internalError = (detail) => new RpcError(-32603, detail);

class ContentError extends Error {
  constructor(message, kind, options) {
    super(message, options);
    this.name = "ContentError";
    this.kind = kind;
  }
}

class JsonRpcStdioPeer {
  constructor(input, output) {
    this.input = input;
    this.output = output;
    this.buffer = "";
    this.decoder = new StringDecoder("utf8");
    this.nextId = 1;
    this.pending = new Map();
    this.inflightRequests = new Map();
    this.requestHandler = undefined;
    this.notificationHandler = undefined;
    this.closed = false;
    this.onCloseCallbacks = [];
    this.onData = this.onData.bind(this);
    this.onEnd = this.onEnd.bind(this);
    this.onError = this.onError.bind(this);
  }

  start() {
    this.input.on("data", this.onData);
    this.input.on("end", this.onEnd);
    this.input.on("error", this.onError);
  }

  onRequest(handler) {
    this.requestHandler = handler;
  }

  onNotification(handler) {
    this.notificationHandler = handler;
  }

  onClose(cb) {
    this.onCloseCallbacks.push(cb);
  }

  notify(method, params) {
    if (this.closed) return Promise.resolve();
    this.write(params === undefined ? { jsonrpc: "2.0", method } : { jsonrpc: "2.0", method, params });
    return Promise.resolve();
  }

  request(method, params) {
    if (this.closed) return Promise.reject(new Error("JSON-RPC stdio closed"));
    const id = `srv_${this.nextId++}`;
    return new Promise((resolvePromise, rejectPromise) => {
      this.pending.set(id, { resolve: resolvePromise, reject: rejectPromise });
      try {
        this.write({ jsonrpc: "2.0", id, method, params });
      } catch (error) {
        this.pending.delete(id);
        rejectPromise(error instanceof Error ? error : new Error(String(error)));
      }
    });
  }

  close() {
    if (this.closed) return;
    this.closed = true;
    this.input.off("data", this.onData);
    this.input.off("end", this.onEnd);
    this.input.off("error", this.onError);
    for (const controller of this.inflightRequests.values()) {
      controller.abort(new Error("ACP connection closed"));
    }
    this.inflightRequests.clear();
    const pending = [...this.pending.values()];
    this.pending.clear();
    const err = new Error("ACP connection closed");
    for (const waiter of pending) waiter.reject(err);
    for (const cb of this.onCloseCallbacks) {
      try {
        cb();
      } catch {}
    }
  }

  write(frame) {
    if (this.closed) return;
    this.output.write(`${JSON.stringify(frame)}\n`);
  }

  onData(chunk) {
    this.buffer += typeof chunk === "string" ? chunk : this.decoder.write(chunk);
    this.drainLines();
  }

  onEnd() {
    this.buffer += this.decoder.end();
    this.drainLines();
    this.close();
  }

  onError() {
    this.close();
  }

  drainLines() {
    for (;;) {
      const idx = this.buffer.indexOf("\n");
      if (idx < 0) break;
      const line = this.buffer.slice(0, idx).trim();
      this.buffer = this.buffer.slice(idx + 1);
      if (line.length > 0) this.dispatchLine(line);
    }
  }

  dispatchLine(line) {
    let frame;
    try {
      frame = JSON.parse(line);
    } catch {
      return;
    }
    if (!frame || typeof frame !== "object" || Array.isArray(frame)) return;
    const hasId = typeof frame.id === "string" || typeof frame.id === "number";
    const hasMethod = typeof frame.method === "string";
    if (hasId && hasMethod) {
      this.handleIncomingRequest(frame.id, frame.method, normalizeParams(frame.params));
      return;
    }
    if (hasId) {
      this.handleIncomingResponse(frame.id, frame);
      return;
    }
    if (hasMethod) {
      Promise.resolve(this.notificationHandler?.(frame.method, normalizeParams(frame.params))).catch(() => {});
    }
  }

  async handleIncomingRequest(id, method, params) {
    const controller = new AbortController();
    this.inflightRequests.set(id, controller);
    try {
      if (!this.requestHandler) throw methodNotFound(`method not found: ${method}`);
      const result = await this.requestHandler(method, params, controller.signal);
      this.write({ jsonrpc: "2.0", id, result: result ?? {} });
    } catch (error) {
      const code = error instanceof RpcError ? error.code : -32603;
      const message = error instanceof Error ? error.message : String(error);
      this.write({ jsonrpc: "2.0", id, error: { code, message } });
    } finally {
      this.inflightRequests.delete(id);
    }
  }

  handleIncomingResponse(id, frame) {
    const waiter = this.pending.get(id);
    if (!waiter) return;
    this.pending.delete(id);
    if (frame.error && typeof frame.error === "object") {
      const code = typeof frame.error.code === "number" ? frame.error.code : -32603;
      const msg = typeof frame.error.message === "string" ? frame.error.message : "JSON-RPC error";
      waiter.reject(new RpcError(code, msg));
      return;
    }
    waiter.resolve(frame.result);
  }
}

function normalizeParams(params) {
  return params && typeof params === "object" && !Array.isArray(params) ? params : {};
}

function modelValue(provider, model) {
  return JSON.stringify([provider, model]);
}

function decodeImage(block) {
  if (!IMAGE_MEDIA_TYPES.includes(block.mimeType)) {
    throw new ContentError("image mimeType must be image/png, image/jpeg, image/webp, or image/gif", "invalid");
  }
  if (typeof block.data !== "string" || !CANONICAL_BASE64.test(block.data)) {
    throw new ContentError("image data must be canonical base64", "invalid");
  }
  const data = Buffer.from(block.data, "base64");
  if (data.toString("base64") !== block.data) {
    throw new ContentError("image data must be canonical base64", "invalid");
  }
  return { data, mediaType: block.mimeType };
}

async function assertImageRoute(ctx, route, signal) {
  const provider = route?.provider;
  const model = route?.model;
  const llm = ctx.get("llm");
  if (provider === undefined || model === undefined || llm === undefined) {
    throw new ContentError("the current model route could not be resolved for image input", "invalid");
  }
  let info;
  try {
    info = await llm.resolveModelInfo(provider, model, signal);
  } catch (error) {
    throw new ContentError("the current model route could not be verified for image input", "internal", { cause: error });
  }
  if (!Array.isArray(info?.inputModalities) || !info.inputModalities.includes("image")) {
    throw new ContentError(`model "${model}" does not declare image input`, "invalid");
  }
}

async function detectImageSupport(ctx, initialRoute) {
  const attachments = ctx.get("attachments");
  const llm = ctx.get("llm");
  if (attachments === undefined || llm === undefined) return false;
  if (!attachments.imageLimits?.mediaTypes?.some((mt) => IMAGE_MEDIA_TYPES.includes(mt))) {
    return false;
  }
  if (initialRoute?.provider && initialRoute?.model) {
    try {
      const info = await llm.resolveModelInfo(initialRoute.provider, initialRoute.model);
      if (info?.inputModalities?.includes("image") === true) return true;
    } catch {}
  }
  for (const provider of llm.listProviders()) {
    let models;
    try {
      models = await llm.listModels(provider.id);
    } catch {
      continue;
    }
    for (const model of models) {
      try {
        const info = await llm.resolveModelInfo(provider.id, model.id);
        if (info?.inputModalities?.includes("image") === true) return true;
      } catch {}
    }
  }
  return false;
}

function resourceLinkText(block) {
  return `\n[resource_link name=${JSON.stringify(block.name)} uri=${JSON.stringify(block.uri)}]\n`;
}

async function admitPrompt(ctx, deps, route, prompt, imageEnabled, signal) {
  if (!Array.isArray(prompt)) {
    throw new ContentError("prompt must be an array of content blocks", "invalid");
  }
  const images = [];
  for (const block of prompt) {
    switch (block?.type) {
      case "text":
      case "resource_link":
        break;
      case "image":
        if (!imageEnabled) {
          throw new ContentError("inline image prompts were not advertised by this connection", "invalid");
        }
        images.push(decodeImage(block));
        break;
      case "audio":
        throw new ContentError("audio prompt content is not supported", "invalid");
      case "resource":
        throw new ContentError("embedded resource prompt content is not supported", "invalid");
      default:
        throw new ContentError("unsupported ACP prompt content", "invalid");
    }
  }
  let refs = [];
  if (images.length > 0) {
    const attachments = ctx.get("attachments");
    if (attachments === undefined) {
      throw new ContentError("no attachment store is mounted", "invalid");
    }
    await assertImageRoute(ctx, route, signal);
    signal?.throwIfAborted();
    try {
      refs = await attachments.saveImages(images);
    } catch (error) {
      if (deps.isImageAdmissionError?.(error)) {
        throw new ContentError(error.message, "invalid", { cause: error });
      }
      throw new ContentError("unable to persist the prompt image batch", "internal", { cause: error });
    }
    signal?.throwIfAborted();
  }
  const content = [];
  let pendingText = "";
  let imageIndex = 0;
  const flushText = () => {
    if (pendingText.length === 0) return;
    content.push({ type: "text", text: pendingText });
    pendingText = "";
  };
  for (const block of prompt) {
    switch (block.type) {
      case "text":
        pendingText += block.text ?? "";
        break;
      case "resource_link":
        pendingText += resourceLinkText(block);
        break;
      case "image":
        flushText();
        content.push({ type: "image", attachment: refs[imageIndex++] });
        break;
      default:
        break;
    }
  }
  flushText();
  if (!content.some((block) => block.type === "image" || (block.type === "text" && block.text.trim().length > 0))) {
    throw new ContentError("empty prompt", "invalid");
  }
  return content;
}

async function assistantImageToAcp(ctx, block) {
  const attachments = ctx.get("attachments");
  if (attachments === undefined) {
    throw new ContentError("cannot deliver assistant image: no attachment store is mounted", "internal");
  }
  let stored;
  try {
    stored = await attachments.readImage(block.attachment);
  } catch (error) {
    throw new ContentError("cannot deliver assistant image: the attachment is unavailable or corrupt", "internal", { cause: error });
  }
  return {
    type: "image",
    data: Buffer.from(stored.data).toString("base64"),
    mimeType: stored.ref.mediaType,
  };
}

function normalizeServerName(raw) {
  if (typeof raw !== "string" || raw.trim().length === 0 || /[\u0000-\u001f\u007f]/.test(raw)) {
    throw invalidParams("mcpServers contains an invalid server name");
  }
  if (VALID_SERVER_NAME.test(raw)) return raw;
  const base = raw
    .normalize("NFKD")
    .replace(/[^A-Za-z0-9_-]+/g, "_")
    .replace(/^_+|_+$/g, "")
    .slice(0, 20) || "server";
  const digest = createHash("sha256").update(raw).digest("hex").slice(0, 8);
  return `${base}_${digest}`.slice(0, 32);
}

function entriesToRecord(entries, field, kind) {
  const result = Object.create(null);
  const seen = new Set();
  for (const entry of entries ?? []) {
    if (kind === "header") {
      try {
        validateHeaderName(entry.name);
        validateHeaderValue(entry.name, entry.value);
      } catch {
        throw invalidParams(`${field} contains an invalid header entry`);
      }
    } else if (
      typeof entry.name !== "string" ||
      entry.name.length === 0 ||
      entry.name.includes("=") ||
      entry.name.includes("\0") ||
      typeof entry.value !== "string" ||
      entry.value.includes("\0")
    ) {
      throw invalidParams(`${field} contains an invalid environment entry`);
    }
    const key = kind === "header" ? entry.name.toLowerCase() : entry.name;
    if (seen.has(key)) throw invalidParams(`${field} contains duplicate name: ${entry.name}`);
    seen.add(key);
    result[entry.name] = entry.value;
  }
  return result;
}

function assertHttpUrl(value, field) {
  try {
    const parsed = new URL(value);
    if (parsed.protocol !== "http:" && parsed.protocol !== "https:") throw new Error("unsupported protocol");
  } catch {
    throw invalidParams(`${field} must be an absolute HTTP(S) URL`);
  }
}

async function mountMcpServers(agentCtx, deps, servers, sessionCwd) {
  if (!Array.isArray(servers) || servers.length === 0) return;
  const McpClient = deps.McpClient;
  const names = new Set();
  const configs = servers.map((server, index) => {
    const serverName = normalizeServerName(server?.name);
    if (names.has(serverName)) {
      throw invalidParams(`mcpServers contains duplicate normalized name: ${serverName}`);
    }
    names.add(serverName);
    const validate = (fn) => {
      try {
        return fn();
      } catch (error) {
        throw invalidParams(`mcpServers[${index}] is invalid: ${error instanceof Error ? error.message : String(error)}`);
      }
    };
    if (!("type" in server) || server.type === undefined) {
      if (typeof server.command !== "string" || !isAbsolute(server.command)) {
        throw invalidParams(`mcpServers[${index}].command must be an absolute path`);
      }
      const env = entriesToRecord(server.env, `mcpServers[${index}].env`, "environment");
      return {
        ...validate(() =>
          McpClient.Config({
            transport: "stdio",
            serverName,
            command: server.command,
            args: server.args ?? [],
            env,
            cwd: sessionCwd,
            failOnStartupError: true,
          }),
        ),
        env,
      };
    }
    if (server.type === "http") {
      assertHttpUrl(server.url, `mcpServers[${index}].url`);
      const headers = entriesToRecord(server.headers, `mcpServers[${index}].headers`, "header");
      return {
        ...validate(() =>
          McpClient.Config({
            transport: "streamable-http",
            serverName,
            url: server.url,
            headers,
            failOnStartupError: true,
          }),
        ),
        headers,
      };
    }
    throw invalidParams(`mcpServers[${index}] transport ${server.type} is not supported`);
  });
  for (const cfg of configs) {
    await agentCtx.plugin(McpClient, cfg);
  }
}

function modelInfoMeta(info) {
  if (!info) return undefined;
  const meta = {};
  if (Array.isArray(info.inputModalities)) {
    meta.images = info.inputModalities.includes("image");
  }
  const contextWindow = info.context?.contextWindow ?? info.contextWindow;
  if (typeof contextWindow === "number" && contextWindow > 0) {
    meta.contextWindow = contextWindow;
  }
  if (info.reasoning !== undefined) {
    meta.efforts = (info.reasoning.efforts ?? [])
      .map((effort) => String(effort.id))
      .filter((id) => id.length > 0);
    meta.defaultEffort =
      info.reasoning.defaultEffort === undefined ? "" : String(info.reasoning.defaultEffort);
  } else {
    meta.efforts = [];
    meta.defaultEffort = "";
  }
  return Object.keys(meta).length > 0 ? meta : undefined;
}

class ModelControl {
  constructor(llm, deps, initial) {
    this.llm = llm;
    this.deps = deps;
    this.selected = initial;
    this.turnSelection = undefined;
    this.tail = Promise.resolve();
    this.hasResolvedState = false;
    const getCurrent = () => this.turnSelection?.selection ?? this.selected;
    const setCurrent = (value) => {
      this.selected = value;
    };
    this.selection = {
      get current() {
        return getCurrent();
      },
      set current(value) {
        setCurrent(value);
      },
      assembled: undefined,
    };
  }

  install(agentCtx) {
    this.deps.installModelSelection(agentCtx, this.selection);
  }

  snapshot() {
    return this.selected === undefined ? undefined : { ...this.selected };
  }

  pinTurn(turn, selection) {
    this.turnSelection = { turn, selection: { ...selection } };
  }

  releaseTurn(turn) {
    if (this.turnSelection?.turn === turn) this.turnSelection = undefined;
  }

  options(signal) {
    return this.serialize(async () => (await this.state(signal)).options);
  }

  set(configId, value, signal) {
    return this.serialize(async () => {
      if (typeof value !== "string") throw invalidParams(`${configId} requires a select value`);
      const current = this.selected;
      if (current === undefined) throw invalidParams("this session has no model selection");
      if (configId === MODEL_CONFIG_ID) {
        const { choices } = await this.state(signal);
        let selected = choices.get(value);
        if (selected === undefined && value === LEGACY_FLASH_MODEL) {
          selected = choices.get(CURRENT_FLASH_MODEL);
        }
        if (selected === undefined) throw invalidParams(`unknown model option: ${value}`);
        await this.resolveSelection(selected, signal);
        this.selected = selected;
      } else if (configId === REASONING_CONFIG_ID) {
        const info = await this.llm.resolveModelInfo(current.provider, current.model, signal);
        const providerDefault =
          value === PROVIDER_DEFAULT_REASONING_VALUE && info?.reasoning?.defaultEffort === undefined;
        if (
          info?.reasoning === undefined ||
          (!providerDefault && !info.reasoning.efforts.some((effort) => effort.id === value))
        ) {
          throw invalidParams(`unknown reasoning effort for ${current.provider}/${current.model}: ${value}`);
        }
        this.selected = await this.resolveSelection(
          {
            provider: current.provider,
            model: current.model,
            ...(providerDefault ? {} : { reasoningEffort: this.deps.ReasoningEffortId(value) }),
          },
          signal,
        );
      } else {
        throw invalidParams(`unknown session config option: ${configId}`);
      }
      return (await this.state(signal)).options;
    });
  }

  serialize(operation) {
    const result = this.tail.then(operation);
    this.tail = result.then(() => undefined, () => undefined);
    return result;
  }

  async state(signal) {
    const selected = this.selected;
    if (selected === undefined) return { choices: new Map(), options: [] };
    let resolved;
    let routeAvailable = true;
    try {
      resolved = await this.resolveSelection(selected, signal);
      this.hasResolvedState = true;
    } catch (error) {
      if (!this.hasResolvedState) throw error;
      resolved = selected;
      routeAvailable = false;
    }
    const choices = new Map();
    const groups = await Promise.all(
      this.llm.listProviders().map(async (provider) => {
        try {
          const models = await this.llm.listModels(provider.id);
          const entries = await Promise.all(
            models.map(async (model) => {
              const value = modelValue(provider.id, model.id);
              choices.set(value, { provider: provider.id, model: model.id });
              let info;
              try {
                info = await this.llm.resolveModelInfo(provider.id, model.id, signal);
              } catch {}
              const meta = modelInfoMeta(info);
              return {
                value,
                name: model.name,
                ...(model.description === undefined ? {} : { description: model.description }),
                ...(meta === undefined ? {} : { _meta: meta }),
              };
            }),
          );
          return { group: provider.id, name: provider.name, options: entries };
        } catch {
          return { group: provider.id, name: provider.name, options: [] };
        }
      }),
    );
    const currentValue = modelValue(resolved.provider, resolved.model);
    if (!choices.has(currentValue)) {
      choices.set(currentValue, { provider: resolved.provider, model: resolved.model });
      let group = groups.find((item) => item.group === resolved.provider);
      if (group === undefined) {
        group = { group: resolved.provider, name: resolved.provider, options: [] };
        groups.push(group);
      }
      let currentInfo;
      if (routeAvailable) {
        try {
          currentInfo = await this.llm.resolveModelInfo(resolved.provider, resolved.model, signal);
        } catch {}
      }
      const meta = modelInfoMeta(currentInfo);
      group.options.unshift({
        value: currentValue,
        name: resolved.model,
        ...(meta === undefined ? {} : { _meta: meta }),
      });
    }
    const options = [
      {
        id: MODEL_CONFIG_ID,
        name: "Model",
        category: "model",
        type: "select",
        currentValue,
        options: groups.filter((group) => group.options.length > 0),
      },
    ];
    const info = routeAvailable
      ? await this.llm.resolveModelInfo(resolved.provider, resolved.model, signal)
      : undefined;
    if (info?.reasoning !== undefined) {
      options.push({
        id: REASONING_CONFIG_ID,
        name: "Reasoning effort",
        category: "thought_level",
        type: "select",
        currentValue:
          resolved.reasoningEffort === undefined
            ? PROVIDER_DEFAULT_REASONING_VALUE
            : String(resolved.reasoningEffort),
        options: [
          ...(info.reasoning.defaultEffort === undefined
            ? [{ value: PROVIDER_DEFAULT_REASONING_VALUE, name: "Provider default" }]
            : []),
          ...info.reasoning.efforts.map((effort) => ({
            value: String(effort.id),
            name: effort.name,
            ...(effort.description === undefined ? {} : { description: effort.description }),
          })),
        ],
      });
    }
    return { choices, options };
  }

  async resolveSelection(selection, signal) {
    const resolved = await this.llm.resolveCallConfig(selection, signal);
    return {
      provider: resolved.provider,
      model: resolved.model,
      ...(resolved.reasoningEffort === undefined ? {} : { reasoningEffort: resolved.reasoningEffort }),
    };
  }
}

function turnEndToStopReason(reason) {
  switch (reason?.kind) {
    case "completed":
      return "end_turn";
    case "max-tokens":
      return "max_tokens";
    case "aborted":
      return "end_turn";
    case "interrupted":
      return "cancelled";
    case "blocked":
    case "error":
      return "end_turn";
    default:
      return "end_turn";
  }
}

function parseToolArguments(value) {
  try {
    return JSON.parse(value);
  } catch {
    return value;
  }
}

function toolCallUpdate(event) {
  return {
    sessionUpdate: "tool_call",
    toolCallId: event.data.callId,
    title: event.data.name,
    kind: "other",
    status: "in_progress",
    rawInput: parseToolArguments(event.data.arguments),
  };
}

async function toolResultUpdate(ctx, event) {
  const message = event.data.message;
  const content = [];
  for (const block of message.content ?? []) {
    if (block.type === "text") {
      if (block.text.length > 0) {
        content.push({ type: "content", content: { type: "text", text: block.text } });
      }
    } else if (block.type === "image") {
      content.push({ type: "content", content: await assistantImageToAcp(ctx, block) });
    }
  }
  return {
    sessionUpdate: "tool_call_update",
    toolCallId: message.toolCallId,
    status: message.isError === true ? "failed" : "completed",
    content,
  };
}

function usageUpdate(ctx, session, event) {
  if (event.data.usage === undefined) return undefined;
  const size = session.requestContext()?.contextWindow;
  const meter = ctx.get("tokenMeter");
  if (size === undefined || meter === undefined) return undefined;
  return {
    sessionUpdate: "usage_update",
    used: meter.measure(session).totalTokens,
    size,
  };
}

function selectionForLogged(logged, fallback) {
  if (logged === undefined) return fallback;
  return {
    provider: logged.config.provider,
    model: logged.config.model,
    ...(logged.config.reasoningEffort === undefined || logged.adapterDefaults?.reasoningEffort === true
      ? {}
      : { reasoningEffort: logged.config.reasoningEffort }),
  };
}

class BridgeSession {
  constructor(ctx, deps, handle, modelControl, notify) {
    this.ctx = ctx;
    this.deps = deps;
    this.agent = handle.agent;
    this.disposeAgent = () => handle.dispose();
    this.modelControl = modelControl;
    this.notify = notify;
    this.outputTail = Promise.resolve();
    this.inflight = undefined;
    this.closing = undefined;
    this.pendingSelections = new Map();
    this.streamAttempt = undefined;
  }

  static async create(ctx, deps, options) {
    const modelControl = new ModelControl(ctx.llm, deps, options.fallbackSelection);
    const handle = await ctx.agents.create({
      sessionId: options.sessionId,
      meta: { cwd: options.cwd },
      agentOptions: options.agentOptions,
      signal: options.signal,
      setup: async (agentCtx) => {
        modelControl.install(agentCtx);
        await mountMcpServers(agentCtx, deps, options.mcpServers, options.cwd);
      },
    });
    return new BridgeSession(ctx, deps, handle, modelControl, options.notify);
  }

  static async resume(ctx, deps, options) {
    let modelControl;
    const handle = await ctx.agents.resume({
      resumeSessionId: options.sessionId,
      agentOptions: options.agentOptions,
      signal: options.signal,
      setup: async (agentCtx, agent) => {
        let initial = selectionForLogged(agent.session.requestHeader(), options.fallbackSelection);
        if (initial?.provider === "deepseek-official" && initial?.model === "deepseek-v4-flash") {
          try {
            await ctx.llm.resolveCallConfig(initial, options.signal);
          } catch {
            initial = { ...initial, model: "deepseek-flash" };
          }
        }
        modelControl = new ModelControl(ctx.llm, deps, initial);
        modelControl.install(agentCtx);
        await mountMcpServers(agentCtx, deps, options.mcpServers, options.cwd);
      },
    });
    if (modelControl === undefined) {
      await handle.dispose();
      throw internalError("session/resume did not compose model selection");
    }
    return new BridgeSession(ctx, deps, handle, modelControl, options.notify);
  }

  owns(agent) {
    return this.agent === agent;
  }

  ownsSession(session) {
    return this.agent.session === session;
  }

  assertActive() {
    if (this.closing !== undefined) {
      throw invalidParams(`session is closing: ${this.agent.session.id}`);
    }
  }

  configOptions(signal) {
    this.assertActive();
    return this.modelControl.options(signal);
  }

  setConfig(configId, value, signal) {
    this.assertActive();
    return this.modelControl.set(configId, value, signal);
  }

  topologyChanged() {
    if (this.closing !== undefined) return;
    this.modelControl
      .options()
      .then((configOptions) => {
        if (this.closing !== undefined) return;
        this.enqueueUpdate({ sessionUpdate: "config_option_update", configOptions });
      })
      .catch((error) => {
        this.ctx.logger?.warn(`acp: config-option update failed: ${this.deps.errorChain(error)}`);
      });
  }

  enqueueUpdate(update) {
    const sessionId = this.agent.session.id;
    const previous = this.outputTail;
    this.outputTail = previous
      .then(() => this.notify({ sessionId, update }))
      .catch((error) => {
        this.ctx.logger?.warn(`acp: session update failed: ${this.deps.errorChain(error)}`);
      });
  }

  canSteer() {
    return (
      this.closing === undefined &&
      this.inflight !== undefined &&
      this.inflight.messageQueued &&
      !this.inflight.admissionController.signal.aborted &&
      this.inflight.endReason === undefined &&
      this.agent.status === "running"
    );
  }

  async steer(params, imageEnabled, requestSignal) {
    this.assertActive();
    if (!this.canSteer()) {
      return { outcome: "promptRequired" };
    }
    const promptSelection = this.modelControl.snapshot();
    const signal = requestSignal ?? new AbortController().signal;
    let content;
    try {
      content = await admitPrompt(this.ctx, this.deps, promptSelection, params.prompt, imageEnabled, signal);
    } catch (error) {
      if (error instanceof ContentError) {
        throw error.kind === "invalid" ? invalidParams(error.message) : internalError(error.message);
      }
      throw error;
    }
    if (signal.aborted || !this.canSteer()) {
      return { outcome: "promptRequired" };
    }
    if (this.ctx.agents.get(this.agent.id) !== this.agent) {
      return { outcome: "promptRequired" };
    }
    const message = this.deps.createUserMessage({ content, source: { kind: "user" } });
    if (promptSelection !== undefined) {
      this.pendingSelections.set(message.id, promptSelection);
    }
    try {
      this.agent.steer(message);
    } catch (error) {
      this.pendingSelections.delete(message.id);
      throw internalError(`steer was not queued: ${error instanceof Error ? error.message : String(error)}`);
    }
    return { outcome: "injected" };
  }

  async prompt(params, imageEnabled, requestSignal) {
    this.assertActive();
    if (this.inflight !== undefined) {
      throw invalidParams("a prompt is already in flight for this session");
    }
    const completion = Promise.withResolvers();
    const admission = Promise.withResolvers();
    const admissionController = new AbortController();
    const inflight = {
      resolve: completion.resolve,
      reject: completion.reject,
      messageId: undefined,
      messageQueued: false,
      turn: undefined,
      endReason: undefined,
      admissionDone: admission.promise,
      finishAdmission: admission.resolve,
      admissionController,
      cancellationDone: Promise.withResolvers(),
      cancelStartedIdle: false,
      settlementStarted: false,
      outputError: undefined,
      agentError: undefined,
    };
    this.inflight = inflight;
    const onRequestAbort = () => this.cancelPrompt("ACP prompt request cancelled");
    requestSignal?.addEventListener("abort", onRequestAbort, { once: true });
    if (requestSignal?.aborted === true) onRequestAbort();
    try {
      let admissionFailure;
      const promptSelection = this.modelControl.snapshot();
      try {
        if (this.ctx.agents.get(this.agent.id) !== this.agent) {
          throw internalError("prompt was not queued: the agent was disposed outside the bridge");
        }
        const content = await admitPrompt(
          this.ctx,
          this.deps,
          promptSelection,
          params.prompt,
          imageEnabled,
          admissionController.signal,
        );
        admissionController.signal.throwIfAborted();
        if (this.ctx.agents.get(this.agent.id) !== this.agent) {
          throw internalError("prompt was not queued: the agent was disposed outside the bridge");
        }
        const message = this.deps.createUserMessage({ content, source: { kind: "user" } });
        inflight.messageId = message.id;
        inflight.messageQueued = true;
        if (promptSelection !== undefined) {
          this.pendingSelections.set(message.id, promptSelection);
        }
        try {
          this.agent.followup(message);
        } catch (error) {
          inflight.messageQueued = false;
          this.pendingSelections.delete(message.id);
          throw error;
        }
      } catch (error) {
        admissionFailure = error;
      } finally {
        inflight.finishAdmission();
      }
      if (inflight.admissionController.signal.aborted) {
        this.settleAfterQuiescence(inflight);
        return { stopReason: await completion.promise };
      }
      if (admissionFailure !== undefined) {
        this.inflight = undefined;
        if (admissionFailure instanceof ContentError) {
          throw admissionFailure.kind === "invalid"
            ? invalidParams(admissionFailure.message)
            : internalError(admissionFailure.message);
        }
        if (admissionFailure instanceof RpcError) throw admissionFailure;
        throw internalError(`prompt was not queued: ${admissionFailure?.message ?? String(admissionFailure)}`);
      }
      this.settleAfterQuiescence(inflight);
      return { stopReason: await completion.promise };
    } finally {
      requestSignal?.removeEventListener("abort", onRequestAbort);
    }
  }

  cancel() {
    const inflight = this.inflight;
    this.cancelPrompt("ACP prompt cancelled");
    if (inflight === undefined) this.agent.cancel({ kind: "user" });
  }

  onAssistantStream(frame) {
    if (!frame || this.closing !== undefined) return;
    if (this.inflight === undefined || this.inflight.admissionController.signal.aborted) return;
    const attemptId = String(frame.attemptId ?? "");
    if (frame.type === "start") {
      this.streamAttempt = {
        attemptId,
        turn: frame.turn,
        step: frame.step,
        blocks: new Map(),
        order: [],
        emittedAny: false,
        committed: false,
      };
      return;
    }
    if (frame.type === "end") {
      if (this.streamAttempt?.attemptId === attemptId) {
        this.streamAttempt = undefined;
      }
      return;
    }
    if (frame.type !== "chunk" || !this.streamAttempt || this.streamAttempt.attemptId !== attemptId) {
      return;
    }
    const chunk = frame.chunk;
    if (!chunk || typeof chunk !== "object") return;
    const ensureBlock = (index, type) => {
      let entry = this.streamAttempt.blocks.get(index);
      if (!entry) {
        entry = { type, sentText: "" };
        this.streamAttempt.blocks.set(index, entry);
        this.streamAttempt.order.push(index);
      }
      return entry;
    };
    const emitDelta = (index, type, text) => {
      if (typeof text !== "string" || text.length === 0) return;
      const entry = ensureBlock(index, type);
      entry.sentText += text;
      this.streamAttempt.emittedAny = true;
      this.enqueueUpdate({
        sessionUpdate: type === "reasoning" ? "agent_thought_chunk" : "agent_message_chunk",
        messageId: attemptId,
        content: { type: "text", text },
      });
    };
    if (chunk.type === "text-delta") {
      emitDelta(chunk.index, "text", chunk.text);
    } else if (chunk.type === "reasoning-delta") {
      emitDelta(chunk.index, "reasoning", chunk.text);
    } else if (chunk.type === "block-end" && chunk.block) {
      const b = chunk.block;
      if ((b.type === "text" || b.type === "reasoning") && typeof b.text === "string" && b.text.length > 0) {
        const entry = this.streamAttempt.blocks.get(chunk.index);
        const already = entry?.sentText ?? "";
        if (already.length === 0) {
          emitDelta(chunk.index, b.type, b.text);
        } else if (b.text.length > already.length && b.text.startsWith(already)) {
          emitDelta(chunk.index, b.type, b.text.slice(already.length));
        }
      }
    }
  }

  consumeStreamForCommitted(turn, step) {
    const attempt = this.streamAttempt;
    if (!attempt || attempt.committed || attempt.turn !== turn || attempt.step !== step) {
      return undefined;
    }
    attempt.committed = true;
    const sentReasoning = [];
    const sentText = [];
    for (const index of attempt.order) {
      const entry = attempt.blocks.get(index);
      if (!entry) continue;
      if (entry.type === "reasoning") sentReasoning.push(entry.sentText);
      else if (entry.type === "text") sentText.push(entry.sentText);
    }
    return {
      attemptId: attempt.attemptId,
      emittedAny: attempt.emittedAny,
      sentReasoning,
      sentText,
    };
  }

  onSessionEvent(session, event) {
    if (event.type === "turn/start" && this.inflight?.turn !== undefined) {
      this.inflight.turn = event.data.turn;
      this.inflight.endReason = undefined;
    }
    try {
      if (event.type === "assistant/message") {
        const inflight = this.inflight?.turn === event.data.turn ? this.inflight : undefined;
        const streamed = this.consumeStreamForCommitted(event.data.turn, event.data.step);
        const messageId = streamed?.emittedAny ? streamed.attemptId : event.data.message.id;
        const delivery = this.outputTail.then(async () => {
          const updates = [];
          for (const block of event.data.message.content ?? []) {
            if (block.type === "reasoning") {
              const sent = streamed ? streamed.sentReasoning.shift() ?? "" : "";
              if (block.text.length === 0) continue;
              let text = "";
              if (sent.length === 0) text = block.text;
              else if (block.text.length > sent.length && block.text.startsWith(sent)) {
                text = block.text.slice(sent.length);
              }
              if (text.length > 0) {
                updates.push({
                  sessionUpdate: "agent_thought_chunk",
                  messageId,
                  content: { type: "text", text },
                });
              }
              continue;
            }
            if (block.type === "text") {
              const sent = streamed ? streamed.sentText.shift() ?? "" : "";
              if (block.text.length === 0) continue;
              let text = "";
              if (sent.length === 0) text = block.text;
              else if (block.text.length > sent.length && block.text.startsWith(sent)) {
                text = block.text.slice(sent.length);
              }
              if (text.length > 0) {
                updates.push({
                  sessionUpdate: "agent_message_chunk",
                  messageId,
                  content: { type: "text", text },
                });
              }
              continue;
            }
            if (block.type === "image") {
              const imgContent = await assistantImageToAcp(this.ctx, block);
              updates.push({
                sessionUpdate: "agent_message_chunk",
                messageId,
                content: imgContent,
              });
            }
          }
          const usage = usageUpdate(this.ctx, session, event);
          if (usage !== undefined) updates.push(usage);
          for (const update of updates) {
            await this.notify({ sessionId: this.agent.session.id, update });
          }
        });
        this.outputTail = delivery.catch((error) => {
          if (inflight !== undefined) inflight.outputError ??= error;
          this.ctx.logger?.warn(`acp: assistant output conversion failed: ${this.deps.errorChain(error)}`);
        });
      } else if (event.type === "tool/call") {
        this.enqueueUpdate(toolCallUpdate(event));
      } else if (event.type === "tool/result") {
        const previous = this.outputTail;
        this.outputTail = previous
          .then(async () =>
            this.notify({
              sessionId: this.agent.session.id,
              update: await toolResultUpdate(this.ctx, event),
            }),
          )
          .catch((error) => {
            this.ctx.logger?.warn(`acp: tool-result update delivery failed: ${this.deps.errorChain(error)}`);
          });
      }
    } finally {
      const inflight = this.inflight;
      if (inflight !== undefined && event.type === "turn/end" && inflight.turn === event.data.turn) {
        inflight.endReason = event.data.reason;
        inflight.agentError = undefined;
      }
      if (event.type === "turn/end") {
        this.streamAttempt = undefined;
        this.modelControl.releaseTurn(event.data.turn);
      }
    }
  }

  onInboxClaimed(message, turn) {
    if (this.inflight !== undefined && this.inflight.messageId === message.id) {
      this.inflight.turn = turn;
    }
    const selection = this.pendingSelections.get(message.id);
    this.pendingSelections.delete(message.id);
    if (selection !== undefined) {
      this.modelControl.pinTurn(turn, selection);
    }
  }

  onAgentError(error) {
    const inflight = this.inflight;
    if (inflight === undefined || !inflight.messageQueued) return;
    inflight.agentError = new Error(this.deps.errorChain(error));
    this.settleAfterQuiescence(inflight);
  }

  onAgentStatus(status) {
    const inflight = this.inflight;
    if (inflight === undefined || !inflight.messageQueued || !inflight.admissionController.signal.aborted) {
      return;
    }
    if (status === "idle" || inflight.cancelStartedIdle) {
      inflight.cancellationDone.resolve(this.outputTail);
    }
  }

  drainUpdates() {
    return this.outputTail;
  }

  close(detail) {
    if (this.closing !== undefined) return this.closing;
    this.closing = (async () => {
      const failures = [];
      const inflight = this.inflight;
      this.cancelPrompt(detail);
      if (inflight === undefined || !inflight.messageQueued) {
        this.agent.cancel({ kind: "user" });
      }
      try {
        await inflight?.admissionDone;
        await this.agent.whenIdle();
        await this.outputTail;
      } catch (error) {
        failures.push(new Error("ACP session activity drain failed", { cause: error }));
      }
      const subagents = this.ctx.get("subagents");
      try {
        await subagents?.drainDescendants([this.agent]);
      } catch (error) {
        failures.push(new Error("subagent teardown failed", { cause: error }));
      }
      try {
        await this.ctx.sessions.flush(this.agent.session);
      } catch (error) {
        failures.push(new Error("ACP session persistence flush failed", { cause: error }));
      }
      try {
        await this.disposeAgent();
      } catch (error) {
        failures.push(error);
      }
      this.pendingSelections.clear();
      this.streamAttempt = undefined;
      if (failures.length === 1) throw failures[0];
      if (failures.length > 1) {
        throw new AggregateError(
          failures,
          `ACP session teardown failed: ${failures.map((f) => this.deps.errorChain(f)).join("; ")}`,
        );
      }
    })();
    return this.closing;
  }

  cancelPrompt(detail) {
    const inflight = this.inflight;
    if (inflight === undefined) return;
    const firstCancellation = !inflight.admissionController.signal.aborted;
    if (firstCancellation) inflight.cancelStartedIdle = this.agent.status === "idle";
    inflight.admissionController.abort(new Error(detail));
    this.settleAfterQuiescence(inflight);
    if (!inflight.messageQueued) {
      inflight.cancellationDone.resolve();
      return;
    }
    this.agent.cancel({ kind: "user" });
    if (firstCancellation) {
      const done = inflight.cancellationDone;
      this.agent.whenIdle().then(() => done.resolve(this.outputTail), done.reject);
    }
  }

  settleAfterQuiescence(inflight) {
    if (inflight.settlementStarted) return;
    inflight.settlementStarted = true;
    (async () => {
      await inflight.admissionDone;
      if (inflight.messageQueued) {
        const subagents = this.ctx.get("subagents");
        const cancelled = inflight.cancellationDone.promise;
        const isCancelled = () => inflight.admissionController.signal.aborted;
        const idleAt = (seq) => this.agent.status === "idle" && this.agent.session.seq === seq;
        while (true) {
          await Promise.race([this.agent.whenIdle(), cancelled]);
          if (isCancelled()) break;
          const idleSeq = this.agent.session.seq;
          const children = await Promise.race([subagents?.waitForChildren(this.agent), cancelled]);
          if (isCancelled()) break;
          if (children || !idleAt(idleSeq)) continue;
          await this.outputTail;
          if (isCancelled() || idleAt(idleSeq)) break;
        }
        if (isCancelled()) await cancelled;
      }
      if (this.inflight !== inflight) return;
      this.inflight = undefined;
      if (inflight.admissionController.signal.aborted) {
        inflight.resolve("cancelled");
        return;
      }
      if (inflight.outputError !== undefined) {
        inflight.reject(internalError(`assistant output delivery failed: ${inflight.outputError.message}`));
        return;
      }
      if (inflight.agentError !== undefined) {
        inflight.reject(internalError(`turn failed: ${inflight.agentError.message}`));
        return;
      }
      const end = inflight.endReason;
      if (end === undefined) inflight.resolve("cancelled");
      else if (end.kind === "error") inflight.reject(internalError(`turn failed: ${end.error.message}`));
      else inflight.resolve(turnEndToStopReason(end));
    })().catch((error) => {
      if (this.inflight !== inflight) return;
      this.inflight = undefined;
      inflight.reject(internalError(`prompt settlement failed: ${this.deps.errorChain(error)}`));
    });
  }
}

function validateWorkspaceParams(params) {
  if (typeof params.cwd !== "string" || !isAbsolute(params.cwd)) {
    throw invalidParams(`cwd must be an absolute path: ${params.cwd}`);
  }
  if (Array.isArray(params.additionalDirectories) && params.additionalDirectories.length > 0) {
    throw invalidParams("additionalDirectories is not supported");
  }
}

async function sameDirectory(left, right) {
  if (left === undefined || right === undefined) return false;
  try {
    const [realLeft, realRight] = await Promise.all([realpath(left), realpath(right)]);
    return realLeft === realRight;
  } catch {
    return resolve(left) === resolve(right);
  }
}

function decodeSessionListCursor(value) {
  if (value === undefined || value === null) return undefined;
  if (typeof value !== "string" || !/^[A-Za-z0-9_-]+$/.test(value)) {
    throw invalidParams("session/list cursor is invalid");
  }
  try {
    const decoded = JSON.parse(Buffer.from(value, "base64url").toString("utf8"));
    const createdAt = Array.isArray(decoded) ? decoded[0] : undefined;
    const sessionId = Array.isArray(decoded) ? decoded[1] : undefined;
    if (
      !Array.isArray(decoded) ||
      decoded.length !== 2 ||
      typeof createdAt !== "number" ||
      !Number.isSafeInteger(createdAt) ||
      createdAt < 0 ||
      typeof sessionId !== "string" ||
      sessionId.length === 0 ||
      Buffer.from(JSON.stringify(decoded), "utf8").toString("base64url") !== value
    ) {
      throw new Error("invalid cursor");
    }
    return { createdAt, sessionId };
  } catch {
    throw invalidParams("session/list cursor is invalid");
  }
}

function encodeSessionListCursor(entry) {
  return Buffer.from(JSON.stringify([entry.createdAt, entry.sessionId]), "utf8").toString("base64url");
}

function compareSessionIds(left, right) {
  return Buffer.compare(Buffer.from(left), Buffer.from(right));
}

function isAfterSessionListCursor(entry, cursor) {
  return (
    entry.createdAt < cursor.createdAt ||
    (entry.createdAt === cursor.createdAt && compareSessionIds(entry.sessionId, cursor.sessionId) > 0)
  );
}

async function resolveDefaultRoute(ctx, config) {
  const llm = ctx.get("llm");
  if (!llm) return undefined;
  const tryCandidate = async (candidate) => {
    if (!candidate?.provider || !candidate?.model) return undefined;
    try {
      const resolved = await llm.resolveCallConfig(candidate);
      return {
        provider: resolved.provider,
        model: resolved.model,
        ...(resolved.reasoningEffort === undefined ? {} : { reasoningEffort: resolved.reasoningEffort }),
      };
    } catch {
      return undefined;
    }
  };
  const fromAgentDefault = await tryCandidate(ctx.get("agentDefaultModel")?.currentSelection?.());
  if (fromAgentDefault) return fromAgentDefault;
  const fromConfig = await tryCandidate(
    config?.provider && config?.model ? { provider: config.provider, model: config.model } : undefined,
  );
  if (fromConfig) return fromConfig;
  let firstFallback;
  for (const provider of llm.listProviders()) {
    let models;
    try {
      models = await llm.listModels(provider.id);
    } catch {
      continue;
    }
    for (const model of models) {
      const resolved = await tryCandidate({ provider: provider.id, model: model.id });
      if (!resolved) continue;
      if (!firstFallback) firstFallback = resolved;
      try {
        const info = await llm.resolveModelInfo(resolved.provider, resolved.model);
        if (info?.inputModalities?.includes("image") === true) return resolved;
      } catch {}
    }
  }
  return firstFallback;
}

export function apply(ctx, config = {}) {
  const persistence = ctx.sessionPersistence;
  const sessionListPageSize =
    Number.isSafeInteger(config?.sessionListPageSize) && config.sessionListPageSize >= 1
      ? config.sessionListPageSize
      : DEFAULT_SESSION_LIST_PAGE_SIZE;

  const peer = new JsonRpcStdioPeer(process.stdin, process.stdout);
  const sessions = new Map();
  const activating = new Set();
  let closed = false;
  let depsPromise;
  let deps;
  let imagePromptEnabled = false;
  let defaultRoute;

  const loadDeps = () => {
    depsPromise ??= (async () => {
      await ctx.get("loader")?.await();
      const [brand, llm, agent, attachment, McpClient] = await Promise.all([
        ctx.loader.import("@deepseek-ai/dsh-brand"),
        ctx.loader.import("@deepseek-ai/dsh-llm"),
        ctx.loader.import("@deepseek-ai/dsh-agent"),
        ctx.loader.import("@deepseek-ai/dsh-attachment"),
        ctx.loader.import("@deepseek-ai/dsh-mcp-client"),
      ]);
      deps = {
        brandString: brand.brandString,
        ReasoningEffortId: llm.ReasoningEffortId,
        createUserMessage: llm.createUserMessage,
        errorChain: llm.errorChain ?? ((e) => (e instanceof Error ? e.message : String(e))),
        installModelSelection: agent.installModelSelection,
        isImageAdmissionError: attachment.isImageAdmissionError,
        McpClient,
      };
      return deps;
    })();
    return depsPromise;
  };

  const ownedRecord = (agent) => {
    const record = sessions.get(agent?.session?.id);
    return record?.owns(agent) === true ? record : undefined;
  };

  const assertOpen = () => {
    if (closed) throw internalError("the ACP bridge has been disposed");
  };

  const requireSession = (sessionId) => {
    const record = sessions.get(sessionId);
    if (record === undefined) throw invalidParams(`unknown session: ${sessionId}`);
    return record;
  };

  const notify = (notification) => peer.notify("session/update", notification);

  ctx.on("session/event", (session, event) => {
    const record = sessions.get(session.header.id);
    if (record?.ownsSession(session) === true) record.onSessionEvent(session, event);
  });
  ctx.on(
    "agent/assistant-stream",
    ({ agent, frame }) => {
      ownedRecord(agent)?.onAssistantStream(frame);
    },
    { global: true },
  );
  ctx.on("agent/inbox/claimed", ({ agent, message, turn }) => {
    ownedRecord(agent)?.onInboxClaimed(message, turn);
  });
  ctx.on("agent/error", ({ agent, error }) => {
    ownedRecord(agent)?.onAgentError(error);
  });
  ctx.on("agent/status", ({ agent, status }) => {
    ownedRecord(agent)?.onAgentStatus(status);
  });
  ctx.on("llm/adapters-updated", () => {
    for (const record of sessions.values()) record.topologyChanged();
  });
  ctx.on("approval/request", (request, next) => {
    const record = ownedRecord(request.agent);
    if (record === undefined || request.callId === undefined) return next();
    const callId = request.callId;
    return record
      .drainUpdates()
      .then(() =>
        peer.request("session/request_permission", {
          sessionId: record.agent.session.id,
          toolCall: { toolCallId: callId },
          options: [
            { optionId: "allow-once", name: "Allow once", kind: "allow_once" },
            { optionId: "reject-once", name: "Reject", kind: "reject_once" },
          ],
        }),
      )
      .then((res) => {
        const outcome = res?.outcome;
        if (!outcome || outcome.outcome === "cancelled") return "cancelled";
        return outcome.optionId === "allow-once" ? "allowed-once" : "rejected";
      });
  });

  const agentOptionsFor = (route) => ({
    ...(route?.provider !== undefined ? { provider: route.provider } : {}),
    ...(route?.model !== undefined ? { model: route.model } : {}),
    ...(route?.reasoningEffort !== undefined ? { reasoningEffort: route.reasoningEffort } : {}),
  });

  peer.onRequest(async (method, params, signal) => {
    switch (method) {
      case "initialize": {
        await loadDeps();
        defaultRoute = await resolveDefaultRoute(ctx, config);
        imagePromptEnabled = await detectImageSupport(ctx, defaultRoute);
        return {
          protocolVersion: PROTOCOL_VERSION,
          agentInfo: { name: "deepseek-harness-acp", version: "0.1.0-lever" },
          agentCapabilities: {
            mcpCapabilities: { http: true },
            promptCapabilities: {
              image: imagePromptEnabled,
              audio: false,
              embeddedContext: false,
            },
            sessionCapabilities: {
              close: {},
              list: {},
              resume: {},
            },
          },
          authMethods: [],
          _meta: {
            steering: {
              supported: true,
              idleBehaviors: ["promptRequired"],
            },
          },
        };
      }
      case "authenticate":
        return {};
      case "session/new": {
        assertOpen();
        const d = await loadDeps();
        validateWorkspaceParams(params);
        const sessionId = d.brandString(randomUUID());
        const record = await BridgeSession.create(ctx, d, {
          sessionId,
          cwd: params.cwd,
          mcpServers: params.mcpServers ?? [],
          agentOptions: agentOptionsFor(defaultRoute),
          fallbackSelection: defaultRoute,
          signal,
          notify,
        });
        if (closed) {
          await record.close("connection closed during session/new");
          throw internalError("connection closed during session/new");
        }
        sessions.set(sessionId, record);
        try {
          const configOptions = await record.configOptions(signal);
          assertOpen();
          await ctx.sessions.flush(record.agent.session);
          assertOpen();
          return { sessionId, configOptions };
        } catch (error) {
          sessions.delete(sessionId);
          await record.close("session/new activation failed");
          throw error;
        }
      }
      case "session/resume": {
        assertOpen();
        const d = await loadDeps();
        validateWorkspaceParams(params);
        const sessionId = d.brandString(params.sessionId);
        if (sessions.has(sessionId) || activating.has(sessionId) || ctx.sessions.get(sessionId) !== undefined) {
          throw invalidParams(`session is already active: ${sessionId}`);
        }
        activating.add(sessionId);
        try {
          const persisted = (await persistence.stat(sessionId, { signal }))?.header;
          if (persisted === undefined || persisted.origin === "subagent" || persisted.parentSession !== undefined) {
            throw invalidParams(`session is not resumable: ${sessionId}`);
          }
          if (!(await sameDirectory(persisted.cwd, params.cwd))) {
            throw invalidParams(`session cwd does not match: ${params.cwd}`);
          }
          const record = await BridgeSession.resume(ctx, d, {
            sessionId,
            cwd: params.cwd,
            mcpServers: params.mcpServers ?? [],
            agentOptions: agentOptionsFor(defaultRoute),
            fallbackSelection: defaultRoute,
            signal,
            notify,
          });
          if (!(await sameDirectory(record.agent.session.header.cwd, params.cwd))) {
            await record.close("session/resume cwd mismatch");
            throw invalidParams(`session cwd does not match: ${params.cwd}`);
          }
          if (closed) {
            await record.close("connection closed during session/resume");
            throw internalError("connection closed during session/resume");
          }
          sessions.set(sessionId, record);
          try {
            return { configOptions: await record.configOptions(signal) };
          } catch (error) {
            sessions.delete(sessionId);
            await record.close("session/resume option discovery failed");
            throw error;
          }
        } finally {
          activating.delete(sessionId);
        }
      }
      case "session/list": {
        assertOpen();
        if (params.cwd !== undefined && params.cwd !== null && !isAbsolute(params.cwd)) {
          throw invalidParams(`cwd must be an absolute path: ${params.cwd}`);
        }
        const cursor = decodeSessionListCursor(params.cursor);
        const listed = await persistence.list({ signal });
        const entries = (
          await Promise.all(
            listed.map(async ({ header }) => {
              if (
                sessions.has(header.id) ||
                activating.has(header.id) ||
                ctx.sessions.get(header.id) !== undefined ||
                header.origin === "subagent" ||
                header.parentSession !== undefined ||
                header.cwd === undefined ||
                !isAbsolute(header.cwd)
              ) {
                return undefined;
              }
              if (params.cwd !== undefined && params.cwd !== null && !(await sameDirectory(header.cwd, params.cwd))) {
                return undefined;
              }
              return { sessionId: header.id, cwd: header.cwd, createdAt: header.createdAt };
            }),
          )
        )
          .filter((entry) => entry !== undefined)
          .sort((a, b) => b.createdAt - a.createdAt || compareSessionIds(a.sessionId, b.sessionId));
        const remaining = cursor === undefined ? entries : entries.filter((entry) => isAfterSessionListCursor(entry, cursor));
        const page = remaining.slice(0, sessionListPageSize);
        const next = remaining.length > page.length ? page.at(-1) : undefined;
        return {
          sessions: page.map(({ sessionId, cwd }) => ({ sessionId, cwd })),
          ...(next === undefined ? {} : { nextCursor: encodeSessionListCursor(next) }),
        };
      }
      case "session/set_config_option": {
        assertOpen();
        const d = await loadDeps();
        return {
          configOptions: await requireSession(d.brandString(params.sessionId)).setConfig(
            params.configId,
            params.value,
            signal,
          ),
        };
      }
      case "session/close": {
        assertOpen();
        const d = await loadDeps();
        const sessionId = d.brandString(params.sessionId);
        const record = requireSession(sessionId);
        try {
          await record.close("ACP session closed");
        } catch (error) {
          throw internalError(`session close failed: ${d.errorChain(error)}`);
        } finally {
          if (sessions.get(sessionId) === record) sessions.delete(sessionId);
        }
        return {};
      }
      case "session/prompt": {
        assertOpen();
        const d = await loadDeps();
        return requireSession(d.brandString(params.sessionId)).prompt(params, imagePromptEnabled, signal);
      }
      case "_session/steering": {
        assertOpen();
        const d = await loadDeps();
        return requireSession(d.brandString(params.sessionId)).steer(params, imagePromptEnabled, signal);
      }
      default:
        throw methodNotFound(`unknown ACP method: ${method}`);
    }
  });

  peer.onNotification((method, params) => {
    if (method === "session/cancel" && deps && typeof params.sessionId === "string") {
      sessions.get(deps.brandString(params.sessionId))?.cancel();
    }
  });

  let quiescing;
  const quiesce = () => {
    if (quiescing !== undefined) return quiescing;
    closed = true;
    peer.close();
    const records = [...sessions.values()];
    quiescing = (async () => {
      const disposals = await Promise.allSettled(records.map((record) => record.close("ACP bridge disposed")));
      for (const record of records) {
        if (sessions.get(record.agent.session.id) === record) {
          sessions.delete(record.agent.session.id);
        }
      }
      const failures = disposals.filter((r) => r.status === "rejected").map((r) => r.reason);
      if (failures.length === 1) throw failures[0];
      if (failures.length > 1) {
        const fmt = deps?.errorChain ?? ((e) => (e instanceof Error ? e.message : String(e)));
        throw new AggregateError(
          failures,
          `ACP agent teardown failed for ${failures.length} session(s): ${failures.map(fmt).join("; ")}`,
        );
      }
    })();
    return quiescing;
  };

  peer.onClose(() => {
    quiesce().catch((error) => {
      ctx.logger?.warn(`acp: connection-close teardown failed: ${String(error)}`);
    });
  });

  peer.start();
  ctx.effect(() => quiesce, "lever-dsh-acp.connection");
}

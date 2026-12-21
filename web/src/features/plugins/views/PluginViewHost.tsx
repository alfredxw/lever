import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import { APIError, clientApi } from "@/api/client";
import { useHost } from "@/api/hostContext";
import type {
  Agent,
  Chat,
  Conversation,
  PluginStorageEntry,
  PluginViewActionResponse,
  PluginViewContext,
  PluginViewSession,
} from "@/api/types.gen";
import { ErrorNotice, Loading } from "@/components/common";
import {
  assertPluginExternalUrl,
  createPluginExternalOpenLimiter,
} from "./pluginExternalGuard";
import {
  parsePluginViewSetBadgeParams,
  type PluginViewBadge,
  type PluginViewDescriptor,
} from "./pluginViewsModel";

export type PluginChatComposeInput = {
  agentId: string;
  chatId?: string;
  mode?: "chat" | "topic";
  text: string;
};

export type PluginChatSendInput = {
  agentId: string;
  chatId?: string;
  mode?: "chat" | "topic";
  text: string;
  commandId?: string;
};

export type PluginNavigateTarget =
  | { target: "agent"; agentId: string }
  | { target: "chat"; agentId: string; chatId: string }
  | { target: "topic"; agentId: string; chatId: string; sessionId: string }
  | { target: "task"; taskId?: string }
  | { target: "file"; agentId: string; rootId?: string; path: string }
  | { target: "view"; pluginId: string; viewId: string };

export type PluginBridgeHostActions = {
  agents: readonly Agent[];
  chats: readonly Chat[];
  conversations: readonly Conversation[];
  onCompose: (input: PluginChatComposeInput) => void;
  onSend: (
    input: PluginChatSendInput,
  ) => Promise<{ chatId: string; runId: string; sessionId: string }>;
  onNavigate: (target: PluginNavigateTarget) => void;
};

const SYNCED_CSS_TOKENS = [
  "--background",
  "--foreground",
  "--card",
  "--card-foreground",
  "--muted",
  "--muted-foreground",
  "--border",
  "--primary",
  "--primary-foreground",
  "--destructive",
  "--panel-background",
  "--control-hover",
  "--control-selected",
  "--scrollbar-size",
  "--scrollbar-size-thin",
  "--scrollbar-inset",
  "--scrollbar-inset-hover",
  "--scrollbar-thumb",
  "--scrollbar-thumb-hover",
  "--scrollbar-thumb-active",
  "--radius",
  "--font-sans",
] as const;

function readThemeState(dark: boolean) {
  const style = getComputedStyle(document.documentElement);
  const tokens: Record<string, string> = {};
  for (const name of SYNCED_CSS_TOKENS) {
    const value = style.getPropertyValue(name).trim();
    if (value) tokens[name] = value;
  }
  return {
    mode: dark ? "dark" : "light",
    tokens,
  } as const;
}

type BridgeRequest = {
  type: "req";
  id: string;
  method: string;
  params?: Record<string, unknown>;
};

function isPluginFrameVisible(
  iframe: HTMLIFrameElement | null,
  visibleProp: boolean,
): boolean {
  if (!visibleProp) return false;
  if (
    typeof document !== "undefined" &&
    document.visibilityState !== "visible"
  ) {
    return false;
  }
  if (!iframe || !iframe.isConnected) return false;
  if (iframe.closest("[hidden], [inert]") !== null) return false;
  if (iframe.getClientRects().length === 0) return false;
  return true;
}

export function PluginViewHost({
  descriptor,
  dark,
  context,
  reloadKey = 0,
  visible = true,
  host,
  onTitleChange,
  onBadgeChange,
}: {
  descriptor: PluginViewDescriptor;
  dark: boolean;
  context: PluginViewContext;
  reloadKey?: number;
  visible?: boolean;
  host: PluginBridgeHostActions;
  onTitleChange?: (title: string) => void;
  onBadgeChange?: (badge: PluginViewBadge | null) => void;
}) {
  const { i18n } = useTranslation();
  const iframeRef = useRef<HTMLIFrameElement>(null);
  const portRef = useRef<MessagePort | null>(null);
  const externalOpenLimiterRef = useRef<() => boolean>(
    createPluginExternalOpenLimiter(),
  );
  const hostRuntime = useHost();
  const [localReload, setLocalReload] = useState(0);

  const permissions = useMemo(
    () => new Set(descriptor.view.permissions ?? []),
    [descriptor.view.permissions],
  );

  const sessionQuery = useQuery({
    queryKey: [
      "plugin-view-session",
      descriptor.pluginId,
      descriptor.view.id,
      descriptor.pluginRevision,
      reloadKey,
      localReload,
    ],
    queryFn: ({ client, signal }) =>
      clientApi<PluginViewSession>(
        client,
        `/plugins/${encodeURIComponent(descriptor.pluginId)}/views/${encodeURIComponent(descriptor.view.id)}/session`,
        {},
        "POST",
        signal,
      ),
    staleTime: Infinity,
    gcTime: 0,
    retry: false,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
  });

  const hostRef = useRef(host);
  hostRef.current = host;
  const contextRef = useRef(context);
  contextRef.current = context;
  const darkRef = useRef(dark);
  darkRef.current = dark;
  const localeRef = useRef(i18n.language);
  localeRef.current = i18n.language;
  const visibleRef = useRef(visible);
  visibleRef.current = visible;
  const onTitleChangeRef = useRef(onTitleChange);
  onTitleChangeRef.current = onTitleChange;
  const onBadgeChangeRef = useRef(onBadgeChange);
  onBadgeChangeRef.current = onBadgeChange;

  useEffect(() => {
    return () => {
      onBadgeChangeRef.current?.(null);
    };
  }, [
    descriptor.pluginId,
    descriptor.view.id,
    descriptor.pluginRevision,
    reloadKey,
    localReload,
  ]);

  const requirePermission = useCallback(
    (perm: string) => {
      if (!permissions.has(perm)) {
        const err = new Error(`Missing required permission: ${perm}`);
        (err as Error & { code?: string }).code = "permission_denied";
        throw err;
      }
    },
    [permissions],
  );

  const handleRequest = useCallback(
    async (method: string, params: Record<string, unknown>) => {
      const pluginPath = `/plugins/${encodeURIComponent(descriptor.pluginId)}`;
      switch (method) {
        case "backend.invoke": {
          if (descriptor.view.backend?.driver !== "action-stdio-v1") {
            const err = new Error("This view does not declare a backend");
            (err as Error & { code?: string }).code = "backend_unavailable";
            throw err;
          }
          const action = String(params.action ?? "").trim();
          if (!action) throw new Error("Action name is required");
          const res = await hostRuntime.api<PluginViewActionResponse>(
            `${pluginPath}/views/${encodeURIComponent(descriptor.view.id)}/actions/${encodeURIComponent(action)}`,
            {
              params: params.params ?? {},
              context: contextRef.current,
            },
            "POST",
          );
          return res.data;
        }
        case "storage.get": {
          requirePermission("storage:plugin");
          const key = String(params.key ?? "");
          const res = await hostRuntime.api<{ entry: PluginStorageEntry | null }>(
            `${pluginPath}/storage?key=${encodeURIComponent(key)}`,
          );
          return res.entry ? res.entry.value : null;
        }
        case "storage.set": {
          requirePermission("storage:plugin");
          const key = String(params.key ?? "");
          const value = String(params.value ?? "");
          return hostRuntime.api<PluginStorageEntry>(
            `${pluginPath}/storage`,
            { key, value },
            "PUT",
          );
        }
        case "storage.delete": {
          requirePermission("storage:plugin");
          const key = String(params.key ?? "");
          return hostRuntime.api<{ deleted: boolean }>(
            `${pluginPath}/storage?key=${encodeURIComponent(key)}`,
            undefined,
            "DELETE",
          );
        }
        case "storage.list": {
          requirePermission("storage:plugin");
          const prefix = String(params.prefix ?? "");
          const res = await hostRuntime.api<{ entries: PluginStorageEntry[] }>(
            `${pluginPath}/storage${prefix ? `?prefix=${encodeURIComponent(prefix)}` : ""}`,
          );
          return res.entries;
        }
        case "agents.list": {
          requirePermission("agents:read");
          return hostRef.current.agents.map((agent) => ({
            id: agent.id,
            name: agent.name,
            archived: Boolean(agent.archived),
            description: agent.profile.instructions?.slice(0, 240) ?? "",
            scopes: agent.profile.roots.map((root) => ({
              id: root.id,
              path: root.path,
            })),
          }));
        }
        case "chat.list": {
          requirePermission("chat:read");
          const agentId = String(params.agentId ?? "");
          const chats = hostRef.current.chats.filter(
            (chat) => !agentId || chat.agentId === agentId,
          );
          return chats.map((chat) => ({
            id: chat.id,
            agentId: chat.agentId,
            title: chat.title,
            source: chat.source,
            updatedAt: chat.updatedAt,
          }));
        }
        case "chat.messages": {
          requirePermission("chat:read");
          const sessionId = String(params.sessionId ?? "").trim();
          if (!sessionId) throw new Error("sessionId is required");
          const limit = Math.max(
            1,
            Math.min(50, Number(params.limit ?? 20) || 20),
          );
          return hostRuntime.api<unknown>(
            `/sessions/${encodeURIComponent(sessionId)}?limit=${limit}`,
          );
        }
        case "chat.compose": {
          requirePermission("chat:compose");
          const agentId = String(params.agentId ?? "").trim();
          const text = String(params.text ?? "");
          if (!agentId) throw new Error("agentId is required");
          hostRef.current.onCompose({
            agentId,
            chatId: params.chatId ? String(params.chatId) : undefined,
            mode: params.mode === "topic" ? "topic" : "chat",
            text,
          });
          return { composed: true };
        }
        case "chat.send": {
          requirePermission("chat:send");
          const agentId = String(params.agentId ?? "").trim();
          const text = String(params.text ?? "").trim();
          if (!agentId || !text) {
            throw new Error("agentId and text are required");
          }
          return hostRef.current.onSend({
            agentId,
            chatId: params.chatId ? String(params.chatId) : undefined,
            mode: params.mode === "topic" ? "topic" : "chat",
            text,
            commandId: params.commandId ? String(params.commandId) : undefined,
          });
        }
        case "tasks.list": {
          requirePermission("tasks:read");
          return hostRuntime.api<unknown>("/tasks/issues");
        }
        case "tasks.create": {
          requirePermission("tasks:write");
          return hostRuntime.api<unknown>("/tasks/issues", params, "POST");
        }
        case "tasks.update": {
          requirePermission("tasks:write");
          const id = String(params.id ?? "").trim();
          if (!id) throw new Error("task id is required");
          return hostRuntime.api<unknown>(
            `/tasks/issues/${encodeURIComponent(id)}`,
            params.patch ?? {},
            "PATCH",
          );
        }
        case "notes.list": {
          requirePermission("notes:read");
          return hostRuntime.api<unknown>("/tasks/notes");
        }
        case "notes.get": {
          requirePermission("notes:read");
          const id = String(params.id ?? "").trim();
          if (!id) throw new Error("note id is required");
          return hostRuntime.api<unknown>(`/tasks/notes/${encodeURIComponent(id)}`);
        }
        case "notes.create": {
          requirePermission("notes:write");
          return hostRuntime.api<unknown>("/tasks/notes", params, "POST");
        }
        case "notes.update": {
          requirePermission("notes:write");
          const id = String(params.id ?? "").trim();
          if (!id) throw new Error("note id is required");
          return hostRuntime.api<unknown>(
            `/tasks/notes/${encodeURIComponent(id)}`,
            params.patch ?? {},
            "PATCH",
          );
        }
        case "ui.toast": {
          const message = String(params.message ?? "").slice(0, 240);
          const level = String(params.level ?? "info");
          if (!message) return { ok: true };
          if (level === "success") toast.success(message);
          else if (level === "error") toast.error(message);
          else if (level === "warning") toast.warning(message);
          else toast(message);
          return { ok: true };
        }
        case "ui.setTitle": {
          const title = String(params.title ?? "").trim().slice(0, 60);
          if (title) onTitleChangeRef.current?.(title);
          return { ok: true };
        }
        case "ui.setBadge": {
          onBadgeChangeRef.current?.(parsePluginViewSetBadgeParams(params));
          return { ok: true };
        }
        case "ui.navigate": {
          requirePermission("ui:navigate");
          hostRef.current.onNavigate(params as unknown as PluginNavigateTarget);
          return { ok: true };
        }
        case "ui.openExternal": {
          if (!isPluginFrameVisible(iframeRef.current, visibleRef.current)) {
            const err = new Error(
              "External links can only be opened while the plugin view is visible",
            );
            (err as Error & { code?: string }).code = "view_not_visible";
            throw err;
          }
          const safeUrl = assertPluginExternalUrl(String(params.url ?? ""));
          if (!externalOpenLimiterRef.current()) {
            const err = new Error("Too many external links opened too quickly");
            (err as Error & { code?: string }).code = "rate_limited";
            throw err;
          }
          window.open(safeUrl, "_blank", "noopener,noreferrer");
          return { ok: true };
        }
        default: {
          const err = new Error(`Unsupported bridge method: ${method}`);
          (err as Error & { code?: string }).code = "unknown_method";
          throw err;
        }
      }
    },
    [
      descriptor.pluginId,
      descriptor.view.backend?.driver,
      descriptor.view.id,
      hostRuntime,
      requirePermission,
    ],
  );

  // Establish MessageChannel handshake once the sandboxed iframe sends lever:hello.
  useEffect(() => {
    const session = sessionQuery.data;
    if (!session) return;

    const closePort = () => {
      if (portRef.current) {
        portRef.current.onmessage = null;
        portRef.current.close();
        portRef.current = null;
      }
    };

    const onMessage = (event: MessageEvent) => {
      const iframe = iframeRef.current;
      if (!iframe || event.source !== iframe.contentWindow) return;
      if (event.origin !== session.origin) return;
      const msg = event.data;
      if (!msg || msg.type !== "lever:hello" || msg.nonce !== session.nonce) {
        return;
      }

      closePort();
      const channel = new MessageChannel();
      portRef.current = channel.port1;
      channel.port1.onmessage = async (portEvent: MessageEvent) => {
        const req = portEvent.data as BridgeRequest;
        if (!req || req.type !== "req" || typeof req.id !== "string") return;
        try {
          const data = await handleRequest(req.method, req.params ?? {});
          channel.port1.postMessage({ type: "res", id: req.id, ok: true, data });
        } catch (error) {
          const code =
            error instanceof APIError
              ? error.code || String(error.status)
              : ((error as { code?: string })?.code ?? "bridge_error");
          const message =
            error instanceof Error ? error.message : String(error);
          channel.port1.postMessage({
            type: "res",
            id: req.id,
            ok: false,
            error: { code, message },
          });
        }
      };
      channel.port1.start();

      const state = {
        pluginId: descriptor.pluginId,
        viewId: descriptor.view.id,
        permissions: descriptor.view.permissions ?? [],
        hasBackend: descriptor.view.backend?.driver === "action-stdio-v1",
        theme: readThemeState(darkRef.current),
        locale: localeRef.current,
        context: contextRef.current,
      };
      iframe.contentWindow?.postMessage(
        { type: "lever:init", nonce: session.nonce, state },
        session.origin,
        [channel.port2],
      );
    };

    window.addEventListener("message", onMessage);
    return () => {
      window.removeEventListener("message", onMessage);
      closePort();
    };
  }, [
    sessionQuery.data,
    descriptor.pluginId,
    descriptor.view.id,
    descriptor.view.permissions,
    descriptor.view.backend?.driver,
    handleRequest,
  ]);

  // Sync theme token updates.
  useEffect(() => {
    const id = requestAnimationFrame(() => {
      portRef.current?.postMessage({
        type: "event",
        name: "theme",
        data: readThemeState(dark),
      });
    });
    return () => cancelAnimationFrame(id);
  }, [dark]);

  // Sync locale updates.
  useEffect(() => {
    portRef.current?.postMessage({
      type: "event",
      name: "locale",
      data: i18n.language,
    });
  }, [i18n.language]);

  // Sync view context updates (especially for workspaceTab).
  const contextKey = JSON.stringify(context);
  useEffect(() => {
    portRef.current?.postMessage({
      type: "event",
      name: "context",
      data: contextRef.current,
    });
  }, [contextKey]);

  // Optional lightweight agent activity push for events:subscribe views.
  const activitySignature = useMemo(() => {
    if (!permissions.has("events:subscribe")) return "";
    return host.conversations
      .map(
        (item) =>
          `${item.id}:${item.messageAt}:${item.unreadSequence}:${item.readSequence ?? 0}`,
      )
      .join("|");
  }, [permissions, host.conversations]);

  useEffect(() => {
    if (!permissions.has("events:subscribe") || !portRef.current) return;
    portRef.current.postMessage({
      type: "event",
      name: "agent.activity",
      data: hostRef.current.conversations.map((item) => ({
        id: item.id,
        agentId: item.agentId,
        chatId: item.chatId,
        kind: item.kind,
        title: item.title,
        messageAt: item.messageAt,
        unread: item.unreadSequence > (item.readSequence ?? 0),
      })),
    });
  }, [permissions, activitySignature]);

  if (sessionQuery.isPending) {
    return (
      <div className="plugin-view-state">
        <Loading />
      </div>
    );
  }

  if (sessionQuery.error || !sessionQuery.data) {
    return (
      <div className="plugin-view-state">
        <ErrorNotice
          error={sessionQuery.error ?? new Error("Unable to load plugin view")}
          retry={() => setLocalReload((value) => value + 1)}
        />
      </div>
    );
  }

  return (
    <iframe
      ref={iframeRef}
      key={sessionQuery.data.token}
      src={sessionQuery.data.url}
      title={descriptor.view.title}
      className="plugin-view-frame"
      sandbox="allow-scripts allow-forms allow-same-origin allow-downloads allow-popups allow-popups-to-escape-sandbox"
      referrerPolicy="no-referrer"
    />
  );
}

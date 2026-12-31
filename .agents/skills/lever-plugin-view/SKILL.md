---
name: lever-plugin-view
description: 为 Lever 创建自定义 UI 插件（左侧一级菜单 primary 或 Agent 工作区标签页 workspaceTab），接入隔离沙箱、Host Bridge、持久化存储与可选 action-stdio-v1 本机后端。当用户要求为 Lever 制作自定义页面、专属工作台、侧栏菜单插件或工作区工具标签页时使用。
---

# 创建 Lever 自定义 UI 插件（Plugin Views）

Lever 的自定义 UI 插件是语言无关的本地目录或 Git 仓库包：前端运行在 Go 后端托管的独立 loopback 端口隔离 iframe 中，通过 `window.lever` Bridge 与宿主通信，可选通过 `action-stdio-v1` 调用本机脚本或外部接口。

## 标准目录结构

```text
my-plugin/
├── lever-plugin.json
├── ui/
│   ├── index.html          # 入口页面（可引用同目录 JS/CSS/WASM/图片）
│   └── icon.svg            # 可选单色 SVG 图标（也可直接用 Lucide 图标名）
└── bin/
    └── handler             # 可选 action-stdio-v1 本机可执行后端（需 chmod +x）
```

## 清单模板（`lever-plugin.json`）

```json
{
  "manifestVersion": 1,
  "id": "user.my-workbench",
  "name": "My Workbench",
  "version": "0.1.0",
  "description": "个人定制场景工作台",
  "contributes": {
    "views": [
      {
        "id": "main",
        "title": "我的工作台",
        "surface": "primary",
        "icon": "book-open",
        "entry": "ui/index.html",
        "backend": {
          "driver": "action-stdio-v1",
          "command": "bin/handler"
        },
        "permissions": [
          "storage:plugin",
          "agents:read",
          "chat:compose",
          "ui:navigate"
        ],
        "connectOrigins": [
          "https://api.example.com"
        ]
      }
    ]
  }
}
```

### 字段约束

- 每个插件最多声明 16 个视图，`title` 最多 60 字符，`permissions` 最多 16 项。
- `surface`：`"primary"`（自动固定到左侧一级菜单，用户可拖拽排序或取消固定）或 `"workspaceTab"`（出现在 Agent 工作区工具菜单，可与 Chat 分栏并行打开）。
- `icon`：Lever 内置 Lucide kebab-case 图标子集（约 59 个常用图标，如 `book-open`、`sparkles`、`layout-dashboard`、`kanban`、`database`、`radar`；未收录名称会回退为 `puzzle`）或包内相对 `.svg` 文件（≤ 32 KiB，宿主自动净化为单色 `currentColor` 线性图标，仅允许基本图形元素，禁止 `<script>`、外链和文字节点）。
- `entry`：包内相对 `.html` / `.htm` 路径，静态资源根为 `entry` 所在目录，不能访问隐藏文件或 `lever-plugin.json`。
- `permissions`：按最小权限声明：
  - `storage:plugin`：插件私有 SQLite KV（`lever.storage.get/set/delete/list`；键 1–256 字节、值 ≤ 256 KiB、单插件最多 1000 个键）
  - `agents:read`：`lever.agents.list()`
  - `chat:read`：`lever.chat.list(agentId?)`、`lever.chat.messages(sessionId, { limit })`
  - `chat:compose`：`lever.chat.compose({ agentId, chatId?, mode?: "chat" | "topic", text })`（预填草稿，由用户确认发送）
  - `chat:send`（高权限）：`lever.chat.send({ agentId, chatId?, mode?, text, commandId? })`
  - `tasks:read` / `tasks:write`：`lever.tasks.list/create/update`
  - `notes:read` / `notes:write`：`lever.notes.list/get/create/update`
  - `ui:navigate`：`lever.ui.navigate({ target: "agent" | "chat" | "topic" | "task" | "file" | "view", ... })`
  - `events:subscribe`：`lever.on("agent.activity", fn)`
- `connectOrigins`（可选，最多 32 项）：允许前端直连的 `http(s)://[*.]host[:port]` origin（支持前缀子域通配符如 `https://*.example.com`，不能包含路径、凭据或裸通配符）。需要绕过 CORS 或使用本机凭据/CLI 时，优先使用 `backend: action-stdio-v1`。
- `backend.timeoutSeconds`（可选）：单次 `action-stdio-v1` 调用超时秒数，范围 `0–600`（`0` 或省略为默认 60 秒）。

## 前端页面接入

在 HTML `<head>` 引入宿主静态服务内置的样式与 Bridge SDK：

```html
<link rel="stylesheet" href="/__lever/theme.css" />
<script src="/__lever/bridge.js"></script>
```

- 宿主自动同步深浅主题（`.dark` 类与 `--background`、`--foreground`、`--border`、`--muted`、`--panel-background` 等变量）和当前语言。
- 调用 `await window.lever.ready()` 获取 `{ pluginId, viewId, permissions, hasBackend, theme, locale, context }`（其中 `theme` 为 `{ mode: "dark" | "light", tokens }`）；亦可随时通过 `window.lever.getHostState()` 读取当前状态。
- 无需额外权限的内置 UI / 事件方法：`window.lever.ui.toast(message, level?)`、`window.lever.ui.setTitle(title)`、`window.lever.ui.setBadge(badge)`（Primary View 左侧导航角标）、`window.lever.ui.openExternal(url)`（仅可见状态生效并受限流保护），以及 `window.lever.on("theme" | "locale" | "context", fn)`。
- `workspaceTab` 视图通过 `window.lever.on("context", (ctx) => ...)` 响应当前 `agentId`、`chatId`、`sessionId` 与 `scopePaths`。
- 遵循 Lever 黑白灰阶中性配色，不要给按钮加发光外圈。

## 本机后端协议（`action-stdio-v1`）

`bin/handler` 必须带可执行位（`chmod +x`）。每次前端调用 `window.lever.backend.invoke(action, params)` 时（`action` 须匹配 `^[a-z0-9][a-z0-9._-]{0,127}$`，单插件最大并发 4 路），宿主剥离控制面环境变量后拉起进程并通过 stdin 传入单条 JSON：

```json
{
  "protocolVersion": 1,
  "pluginId": "user.my-workbench",
  "installId": "<install-id>",
  "viewId": "main",
  "action": "list_items",
  "params": {},
  "context": { "surface": "primary", "agentId": "...", "scopePaths": ["..."] }
}
```

环境变量提供 `LEVER_PLUGIN_DIR`、`LEVER_PLUGIN_DATA_DIR`（持久化数据目录）和 `LEVER_PLUGIN_CACHE_DIR`。程序默认在 60 秒内（可在清单 `backend.timeoutSeconds` 配置最高 600 秒）向 stdout 输出单条 JSON（上限 4 MiB）：

- 成功：`{ "data": ... }`
- 错误：`{ "error": { "code": "bad_request", "message": "说明", "status": 400 } }`

## 安装与调试

1. 本地安装：打开 Lever **插件 → 安装插件 → 插件目录** 选择插件目录。
2. 迭代调试：修改静态页面后在左侧菜单右键点击「刷新视图」立即生效；修改 `lever-plugin.json` 后在插件详情页点击「重新读取清单」。
3. 完整参考见仓库示例 [examples/plugins/api-studio/](../../../examples/plugins/api-studio/)。

# API Studio（Lever 官方插件与自定义视图参考实现）

`API Studio` 是一个开箱即用的本地 HTTP 接口调试与 Agent 联调插件，同时完整演示 Lever 自定义视图插件（`contributes.views`）的核心能力：一级菜单视图、Agent 工作区分栏标签页、`action-stdio-v1` 本机后端、`storage:plugin` 持久化存储、`agents:read`、`chat:compose`、`ui:navigate` 与左侧导航角标。

## 主要功能

- **本机无 CORS 真实请求（`action-stdio-v1`）**：通过零外部依赖的 Python 3 标准库后端发真实 `http(s)` 请求，可直接调试任意 `localhost` 端口或内网服务。
- **自动发现工作区 `.http` / `.rest` 文件**：自动扫描当前 Agent（工作区分栏）或所有活跃 Agent（全局视图）工作目录内的 `.http` / `.rest` 请求定义及 `@var = value` 文件变量。
- **环境与变量替换**：内置 `local` / `staging` 环境，支持在 URL、Query Params、Header 和 Body 中使用 `{{baseUrl}}`、`{{token}}` 等占位符并实时预览解析后的目标地址。
- **自动脱敏一键发给 Agent 排查（`chat:compose`）**：当接口返回 `4xx / 5xx` 或网络错误（以及 `status < 400` 需生成类型/文档时），自动脱敏 `Authorization`、`Cookie`、`X-API-Key` 及标记为敏感的变量，将结构化请求与响应直接填入对应 Agent 输入框由你确认发送。
- **批量冒烟巡检与导航角标（`ui.setBadge`）**：在一级菜单侧栏可一键巡检当前接口列表，并将异常数实时同步到左侧导航红点角标。

## 视图结构

- `studio`（`surface: "primary"`）：固定在左侧一级菜单，采用 Agents 式可折叠二级侧栏，跨工作区管理接口、环境变量、`.http` 文件和批量巡检。
- `runner`（`surface: "workspaceTab"`）：在 Agent 工作区工具菜单中打开，与 Chat 左右分栏并行联调，自动跟随当前 `agentId`、`chatId` 和 `scopePaths`。

## 本地安装

1. 在 macOS / Linux 上确保后端脚本具有可执行权限：`chmod +x bin/handler`（Windows 由 Lever 自动按 `#!` 解释器启动）。
2. 打开 Lever **插件 → 安装插件 → 插件目录**，选择当前目录即可；也可直接从 **插件 → 插件市场** 的官方精选目录安装。

# 运行时基础能力与差异

Lever 有五种驱动、六类用户可选连接：DeepSeek Harness 与自定义 ACP 共用 ACP 驱动。下表区分「同一轮追加」「暂停后继续同一轮」和「在同一会话发起下一轮」；三者不可互相替代。

| 连接 | 运行中追加（Steer） | 暂停 / 继续同一轮 | 下一轮上下文 | 上下文分叉（Fork） | 文件 / 附加工作目录 | Skills |
| --- | --- | --- | --- | --- | --- | --- |
| Codex | 原生 `turn/steer` | 支持普通回复 | 原生会话 | 原生 `thread/fork`（含任意历史轮 `lastTurnId`） | 文件路径、原生多目录 | 引用、加载、按名称或路径禁用 |
| Claude Code | 原生 `priority: next`，在工具安全点追加，以消息 UUID 回显确认；不中断在途工具 | 支持普通回复 | 原生会话 | 最新轮原生 `--fork-session`；历史中间轮或父会话推进后自动降级历史交接 | 文件路径、原生多目录 | 引用、加载、按名称或路径禁用 |
| Pi | 原生 RPC `steer`，等待本轮消费或扩展处理确认 | 未提供同轮恢复 | 原生会话文件 | 原生 JSONL 会话树分叉（含任意历史轮） | 文件路径、附加目录路径提示 | 引用、原生加载、按名称或路径禁用 |
| Antigravity | 本机 `agy acp` 1.5.0+ 支持；后台命令、子代理或其后续回复尚未结束时仍可追加 | 未提供同轮恢复 | 按 ACP 握手 | 最新轮按 ACP 握手走原生 `session/fork`；历史中间轮降级历史交接 | 文件或原生音频，按握手传入；目录同 ACP | 支持项目及用户 `skills.json`、继承和过滤；经 `SkillContext` 注入，显式引用优先使用已确认的原生命令 |
| DeepSeek Harness | 内置 ACP 桥接支持原生 `agent.steer`（`_session/steering`）；回退到原生 `deepseek-harness-acp` 0.0.1 时仅 Queue | 未提供同轮恢复 | 按 ACP 握手 | 按 ACP 握手；未声明时走历史交接 | 按 ACP 握手 | 通过 `SkillContext` 加载已启用技能目录并支持显式引用 |
| 自定义 ACP | 已声明并具备可靠回执的适配器支持；其余仅 Queue | ACP v1 无通用同轮恢复 | 按 ACP 握手 | 按 ACP 握手走 `session/fork`；其余或历史中间轮走历史交接 | 按 ACP 握手 | 通用 ACP 为显式引用（Trae CLI 等已适配连接通过 `SkillContext` 加载） |

所有连接均支持 Queue、停止、Chat / Topic 历史和流式执行记录。**Steer 是给指定的当前轮次补充输入；Queue 是等它结束再开下一轮。** 支持 Steer 的连接启动时，可以先选「当前执行就绪后追加」。消息绑定该轮，原生就绪后才投递；主动 Queue 的消息不会自动变成 Steer。若目标轮在点击前已结束，保留草稿并提示重新选择；已接受但尚未领取或明确拒绝的追加回到普通队列，送达不明则不重发。等待审批、切换连接或权限、引用需要独立授权的 Lever 资源时只能 Queue。模型、推理和速度档位的更改留给下一轮。

| 无法统一的能力 | 实际边界 |
| --- | --- |
| ACP Steer | 标准 `session/prompt` 不是通用的并发追加接口。独立托管的 AGY 不继承本机 CLI 能力。对 `_session/steering`，要求握手同时声明支持 Steer 和 `promptRequired` 空闲回退；只声明 Steer 的连接仅在已确认实现相同契约的 `codex-acp` 2.4.0+、`claude-agent-acp` 0.65.0+ 启用。不会拿取消后重发冒充 Steer。 |
| Claude 的长工具 | 输入可在执行期间发出，但要等原生安全点消费。Lever 不为加快响应强制取消工具，或把仍归本轮进程所有的前台子代理强行移到后台。 |
| ACP 会话恢复 | 支持 `session/resume` 或 `session/load` 时续接原生会话；两者皆无时创建新会话并显式交接 Lever 历史。已有绑定无法恢复时报错，不静默换会话。 |
| 上下文分叉 | 任意已完成回复均可分叉为独立新话题，同一节点可多次分叉且支持链式分叉。优先使用各运行时原生分叉（Codex `thread/fork` 支持任意历史轮；Pi 按会话树节点提取分支文件；Claude Code 在最新轮使用 `--fork-session` 并在首轮执行前校验父会话未前进；Codex `thread/fork` 以及握手声明 `sessionCapabilities.fork` 的 Antigravity / 自定义 ACP 均在后台异步执行原生分叉，同时立即返回新话题并在首轮发送前完成衔接；其中仅支持末尾分叉的场景若父会话在落盘前抢先推进则自动失效并安全降级）。不支持原生分叉、从历史中间轮分叉到仅支持末尾分叉的运行时，或首轮前切换 Provider 时，自动降级为 `HandoffFrom` 历史交接。分叉仅隔离对话上下文，不自动回滚工作区磁盘文件。 |
| 本机 Antigravity 的 401 | 普通请求因 `UNAUTHENTICATED` 结束，且原生记录能确认本次输入、错误位置和工具状态时，Lever 用新的 `agy` 进程在原会话发一次接续消息，保留同一条 Lever 回复，不重发原请求或附件。这不是 ACP 的同轮恢复接口。若仍需 Google 登录，运行 `agy acp --login` 后在原会话发「继续」。 |
| 附件与多目录 | ACP 声明 `promptCapabilities.audio` 时发送支持格式的原生音频块；否则只发文件引用，不声称模型已听取。本机实测 `agy acp` 1.5.12 声明 `audio: false`，即使支持嵌入一般文件也不会绕过此限制。多目录不受支持时只提供路径，不授予目录访问权。Pi 与 DeepSeek Harness 图像输入取决于所选模型。 |
| 技能策略 | 通用 ACP 没有统一的技能目录注入及逐项禁用契约；其中 Antigravity、DeepSeek Harness 与 Trae CLI 通过 `SkillContext` 注入已启用技能目录。AGY 的项目清单可发现工作区内的包，不能借 `inherits`、绝对路径或符号链接授权读取其他目录。独立配置的用户清单可以显式指定外部包。 |
| 权限、推理与 Fast | Pi 提供询问、自动接受内置编辑、完全访问三种工具策略，下一轮生效；这不是操作系统沙箱或 AI 审核。监督模式加载失败不会发送提示。Pi 按模型声明的 `serviceTiers` 提供对应速度档位（`priority` / `fast` 对应 Fast，`ultrafast` 对应 Ultrafast），普通请求不改写档位。AGY 与 DeepSeek Harness（在原生 ACP 未声明权限模式时）提供下轮生效的权限预设；其他 ACP 按会话声明暴露模式，不能等价映射就不展示。 |
| Lever 工具 | ACP 按握手走 HTTP 或 stdio。Pi 有原生 MCP 注册时用原生服务，否则将**本轮授权**的 MCP 工具注册为 Pi 工具。显式禁用 MCP 或工具时不提供依赖它们的操作；独立的历史 CLI 凭据不能拿来调用这些工具。 |
| 托管外部 MCP | 在「插件 → MCP 服务器」统一配置（支持粘贴 `mcpServers` JSON、表单配置、从本机 CLI 只读发现一键导入、逐工具开关与「自动 / 直连 / 按需」加载模式），密钥加密保存在宿主机本地 Vault（`<dataDir>/secrets/`，XChaCha20-Poly1305 加密，由系统钥匙串/DPAPI/Secret Service 保护主密钥，无头环境回退 `0600` 密钥文件，不入 SQLite、不回传界面）。宿主网关自动将已探测的工具定义缓存至本机 `<dataDir>/mcp-cache/`，使 `tools/list` 在首次真正调用工具前不提前启动上游进程；在默认「自动」模式下，小规模配置（≤4k tokens 且 ≤20 工具）与直连官方 API 的 Claude Code 保持直连，超阈值时自动将大包 MCP 折入无状态 `/mcp/hub` 按需检索网关（`search_tools` / `call_readonly_tool` / `call_tool`），全会话工具面固定以保住 Prompt Cache，覆盖全部 6 类运行时并缓解 Antigravity 等工具 schema 预算上限。支持 `agentScope` 切换「全部 Agent（含后续新建）」与「仅指定 Agent」。内部只读任务（`DisableWriteTools`）不注入外部 MCP；只读/计划模式仅暴露 `ReadOnlyHint` 工具。 |
| 浏览器与桌面控制 | 在「设置 → 浏览器与桌面」统一配置浏览器方案——可选 CLI/Skill 模式（`playwright-cli` 扩展接入或独立浏览器、Ego Lite `ego-browser`、`agent-browser` CLI，通过会话级 `lever-browser` Skill 或内联指令注入）或 MCP 预设（`chrome-devtools-mcp` 连接本机 Chrome、`@playwright/mcp`、`agent-browser` MCP，与 CLI 模式互斥）——以及桌面控制（`cua-driver`，支持一键安装）。桌面控制在默认自动模式、全部 Agent、未禁用 `lever-cua` 技能且无工具限制、非工作区隔离/自定义启动配置且驱动已就绪时，通过会话级 `lever-cua` Skill 使用原生 CLI，命令受 Shell 权限约束；其余情形或运行时不支持 Skill 时沿用托管 MCP。关闭桌面控制会停止注入，不会撤销系统 Shell 本身的权限。Claude Code 另支持在连接配置中切换原生 `--chrome`（下一轮生效）；因 Claude CLI 会丢弃 MCP elicitation 回复中的 `_meta.persist`，Lever 在常驻进程内按 `(serverName, message)` 缓存非 Lever 服务器的「本会话允许」授权。Codex 原生 browser-use / computer-use 依赖其内置插件与 `openai/form` elicitation；不可回答的 `browser_auth`（如 `credential_id`）返回 `cancel` 而非 `decline`。 |
| 辅助文本模型 | 在「设置 → 辅助模型」独立配置（支持 OpenAI 兼容与 Anthropic 协议），密钥加密保存在宿主机本地 Vault（`<dataDir>/secrets/`，不入 SQLite、不同步至远端设备或云端），请求禁止 HTTP 3xx 重定向且变更 Base URL 不复用旧密钥。一期接入会话 / Topic 自动起标题：配置后全部 6 类运行时统一走无工具 HTTP 直连（含原本无自动标题的 Pi），仅发送可见首句（≤2048 字）；Antigravity / ACP 支持切换「专用模型优先」与「原生推送优先」（后者若首轮未推送原生标题，会在回合完成后自动补齐）。默认关闭失败回退，防止本机 Ollama 不可用时悄悄发往云端主力运行时。 |

原生契约：[Google Antigravity ACP](https://antigravity.google/docs/ide/extensions/acp/)、[Pi RPC](https://docs.pi.dev/latest/rpc-commands)、[ACP Prompt Turn](https://agentclientprotocol.com/protocol/prompt-turn)、[Codex ACP steering](https://github.com/agentclientprotocol/codex-acp/blob/main/docs/steering.md)。

# 用命令行操作 Lever

启动与 CLI 同版本的 Lever 后端后，在终端运行 `lever --help`（查看版本可用 `lever version [--json|--short]`）。用 `lever <命令组> --help` 查看操作，继续加上子命令查看参数（注：当前 `remote` 子命令打印 `--help` 后会以退出码 1 返回）。工作区命令默认返回 JSON。下面的 shell 变量代表上一步返回的标识符。

## 找到需要处理的工作

```sh
lever whoami
lever capabilities
lever status
lever inbox list
lever run list --status failed --since 24h
lever run list --agent "$agent" --limit 20
lever run get --id "$run"
lever run result --id "$run" --output text
lever run tree --id "$run"
```

`status` 返回本机工作区的运行计数、活动任务、待处理请求数和最近一天失败数。`run list` 按创建顺序倒排，`--since` 按创建时间筛选，接受 Go 时长或 RFC 3339 时间。`--before` 使用上一页最后一项的 `sequence`。队列列表沿用此规则。用 `run get` 查看依赖和工具记录，用 `run result` 获取执行状态、回复正文和错误。

`run tree` 的 `outgoing` 以父运行 ID 为键，包含本机多轮委派和远端回执。远端任务显示本机能看到的状态，跨设备的下级委派不会继续展开。`delegation list --run "$run"` 查询委派记录，`delegation stop --id "$delegation"` 停止本机委派。远端停止和回答使用 `remoteRowId`。

## 回答问题和审批

```sh
lever request list --run "$run"
lever request get --id "$request"
lever request answer --id "$request" --text '使用当前分支'
lever request answer --id "$request" --answers - < answers.json
```

`--text` 用于单个问题。多个问题采用问题 ID 到答案数组的 JSON 对象，如 `{"branch":["main"]}`。私密输入通过标准输入传入。权限审批须先核对目标与操作，再选择 `request approve --id "$request"` 或 `request deny --id "$request"`。有原生选项时按请求内容指定 `--option`。旧脚本使用 `run answer --request "$request"` 时须显式传入 `--allow=true` 或 `--allow=false`。

`inbox list` 分别列出运行请求、脚本决策和远程委派请求。本机操作者可用 `decision answer --id "$decision" --json -` 提交包含 `allow`、`selected`、`note` 的决定。远程委派使用 `delegation remote-answer --id "$remoteRowId" --json -`，输入包含 `requestId`、`answer` 及可选的 `allowRun`。

## 发送、等待和重试

```sh
lever chat send --chat "$chat" --text '结合这份资料继续分析' \
  --file ./report.pdf --ref "note:$note" --quote "$run" \
  --command-id "$key" --check --timeout 10m
lever run wait --id "$run" --check
```

`--file` 和 `--ref` 都可以重复传入。引用支持 `note:ID`、`noteTask:ID`、`issue:ID`、`session:ID` 或完整引用 JSON。`--attachment` 使用已上传的附件 ID。`--quote` 默认引用该轮助手回复，引用用户输入时加 `--quote-role user`。上传遵循桌面端的个数、大小及运行时限制。

`chat send --wait` 与 `--check` 创建成功后都会立即将 `run <id>` 写入标准错误，标准输出保留 JSON。只传 `--wait` 或单独使用 `run wait` 时，成功取得状态即返回 0。脚本需要判断本轮是否完成时加 `--check`。运行控制还支持 `run stop`、`run pause`、`run resume` 以及通知控制 `run notify` / `run silence`。

| 严格等待退出码 | 含义 |
| --- | --- |
| 0 | 本轮完成。业务结果仍需查看回复或验证产物 |
| 1 | 运行失败、状态不明或其他错误 |
| 3 | 等待超时，任务可能仍在运行 |
| 4 | 等待时本机服务不可达 |
| 5 | 需要输入 |
| 6 | 已暂停 |
| 7 | 已取消或中断 |

传输重试要复用相同的 `--command-id`、输入和文件。确认失败或中断后，使用 `run retry --id "$run" --command-id "$retryKey"` 发起一次新的重试意图。对同一次重试复用同一个键。后端根据运行时能力决定能否接续原轮。`run cancel-retry` 取消自动重试。

用 `queue list --session "$session"` 查看队列，`queue remove --id "$run"` 移除排队项，`queue run-now --id "$run"` 解除上游依赖，保留会话内的排队顺序。`queue resume --session "$session"` 恢复队列。`queue send --id "$queued" --steer-run "$active"` 请求追加到指定轮次。目标轮已结束或无法追加时查看错误和队列状态。

## 搜索和会话管理

```sh
lever search '同步问题' --agent "$agent"
lever search '同步问题' --scope all
lever chat list --before "$lastChat"
lever topic page --chat "$chat" --limit 20
lever session list --chat "$chat"
lever session history --id "$session"
lever session fork --id "$session" --run "$run"
```

默认搜索消息。全局搜索同时匹配 Agent、自动化、任务、对话和话题标题，以及笔记标题和正文。笔记目录离线时，结果中会包含 `notesError`。`topic page` 通过 `nextBefore` 翻页，`session list` 和 `delegation list` 使用上一页最后一项的 `cursor`。

`chat create|get|rename` 与 `topic list|create|get|reply|rename` 用于管理对话和话题（话题操作需传入 `--chat`）。`session get|inherited|pin|unpin|read|clear` 沿用桌面端的置顶、已读和清除标记。已读和清除需指定 `--sequence`，不要用列表分页游标代替。分叉规则见[运行时能力](provider-capabilities.md)。

笔记支持 `notes list|get|create|update|append` 以及 `search --query`、`move --id … --project …`、`archive`、`delete` 和 `restore`。删除移入笔记回收目录。管理指定 Agent 的记忆时先执行 `memory get|read --agent "$agent"`，按需使用 `memory append|replace|set` 或 `memory utterances|suggest|auto-update`；用 `memory review --agent "$agent" --id "$suggestion" --action accept` 接受建议，或用 `dismiss` 忽略（`unignore` 恢复）。只有用户明确要求时才修改记忆。

## 工作区资源、自动化、巡检与脚本交互

```sh
# Agent、项目、看板工作项（无单独 board 命令，使用 issues / work-items）与任务来源
lever agent list|get|create|update
lever project list|get|create|update|delete          # 别名：projects
lever issues list|get|create|update|delete|dispatch  # 别名：work-items
lever task-sources types|list|get|create|update|enable|disable|sync|delete|inspect|preview|lark-preview  # 别名：sources

# 自动化、会话巡检、Topic 证据卡与事件/上下文流
lever automations list|get|create|update|enable|disable|archive|run|history|emit|import-codex
lever watch list|create|update|pause|resume|stop
lever evidence list|set|remove
lever events tail --chat "$chat" --timeout 30s
lever context find|read|ref

# 脚本人工介入与通知（ask 退出码：0 确认 / 1 错误 / 2 参数错误 / 3 超时 / 4 本机服务不可达 / 130 中断撤回）
lever ask '确认发布到生产环境？' --confirm --timeout 5m
lever notify '构建完成' '产物已校验'
lever decision raise|get|list|answer|withdraw

# 内置个人渠道、插件资源来源、配对设备文件传输与诊断足迹
lever larkx status|chats|search|send
lever resources list|query|read
lever transfer list|send|fetch
lever diagnostics footprints
```

## 配置与诊断

```sh
lever doctor
lever providers discover
lever providers test --id "$provider"
lever providers capabilities --id "$provider"
lever providers usage --id "$provider" --refresh
lever stats --scope lever --since 7d --by model
lever settings list
lever settings get auto-retry
```

- `doctor` 汇总后端版本、节点、目录、密钥库状态、运行时、插件、最近的 MCP 探测记录和近期失败（支持 `--agent`、`--provider`、`--footprints`）。运行时探测检查安装及可获取的登录状态。真实模型调用需要单独验证。MCP 主动探测使用 `mcp test --id`（另支持 `mcp list|discover|remove`）。
- 用量时间范围支持 `24h`、`7d`、`30d`、`90d`。按 `agent`、`model`、`provider` 或 `project` 分组。费用沿用本地用量统计的估算。指定 `--scope lever` 只看 Lever。
- `providers list|models|types|get|add|update|remove` 和 `mcp add|update` 使用对应的配置 JSON。新建 MCP 连接时在 JSON 中指定唯一的 `id`，新建运行时连接时省略 `id`。更新时传入 `--id` 和完整配置，避免把查询返回的探测字段写回。凭据用 `--json -` 从标准输入传入。停用和启用可直接使用 `disable|enable --id`（适用于 `providers`、`mcp`、`plugins`）。
- `skills list|get|install|remove` 管理本机技能目录（`install --directory`）。`skills attach|detach` 为指定 Agent 管理目录，`enable|disable --agent <id> --name <skill>` 按技能名控制可用性。`skills subscribe|unsubscribe|check|update` 管理技能订阅（`check|update` 使用 `skills subscriptions` 返回的订阅 ID）。
- `plugins list|preview-update|check|update|reload|remove` 管理插件生命周期；`plugins install --json -` 接受本机插件目录对象，如 `{"directory":"/path/to/plugin"}`。远端安装先用 `plugins preview --json -` 传入来源 URL、版本等信息。核对清单、风险与阻塞项后，选择 `plugins apply --preview "$id"` 或 `plugins discard --preview "$id"`。
- 全局设置按组读取和保存。修改前先读出完整对象，编辑后使用 `lever settings set auto-retry --json - < settings.json`。权限与防护设置、脚本决策回答和远程委派回答限本机操作者。

## 远程连接与无界面节点（LAN / SSH / 自建中继 / Lever Cloud）

```sh
# 无界面执行节点守护与 SSH 桥接（详见 deploy/relay/README.md）
lever serve [--listen 127.0.0.1:8091] [--advertise host:port] [--data-dir PATH] [--ca-cert PEM] [--json]
lever serve --daemon | --stdio

# SSH 远端主机、端口转发与跨设备拷贝
lever remote ssh list|test|add|deploy|upgrade|wake|reconnect
lever remote expose|forward|ssh-proxy|cp
lever remote status|peers|pair|ticket|access|agents|browse-roots|trusted|trust|untrust|lan|delegation|inbox|accept|decline

# 自建加密中继（Self-hosted Relay）
printf '%s\n' "$RELAY_SECRET" | lever remote relay set --endpoint https://relay.example.com --secret-stdin
# 自签名证书可附加 --tls-pin "$tlsPin"；自定义 QUIC UDP 端口可加 --quic-port 8443
lever remote relay status
lever remote relay pair --host-id "$hostId" --host-pub "$hostPub" --code "$code"
printf '%s\n' "$ENROLL_TOKEN" | lever remote relay enroll --endpoint https://relay.example.com --host "$hostId" --token-stdin
lever remote relay disconnect

# Lever Cloud 托管连接与设备管理
lever remote cloud login --email you@example.com
lever remote cloud verify --email you@example.com --code "$otp" --role workstation
# 或 OAuth 登录（无图形界面主机加 --no-open 打印链接）
lever remote cloud login --provider github --no-open --role executor
# 或通过已有可信设备生成的一次性邀请链接加入（通过标准输入传入，避免泄露到命令行历史）
printf '%s\n' "$INVITE_LINK" | lever remote cloud join-invite --role executor --link-stdin
lever remote cloud status
lever remote cloud devices
lever remote cloud config --region asia-northeast1
lever remote cloud logout
```

- `remote relay set` 配置自建中继（推荐用 `--secret-stdin` 从标准输入传入密钥，避免留在 Shell 历史），与另一台同样接入该 Relay 的设备通过 `remote relay pair` 或一次性 `remote relay enroll` 完成端到端身份配对；详见 [Relay 部署说明](../deploy/relay/README.md)。
- `remote cloud` 覆盖邮箱验证码与 OAuth 登录、一次性邀请加入（`join-invite --link-stdin`）、区域或自建 BYO 中继配置（`config --region` / `--custom-relay` / `--relay-tls-pin`）与设备状态查询；另提供 `profile`、`sessions`、`providers`、`identities`、`link`/`unlink`、`register`、`reset-root`/`recover-root`、`sync`、`checkout`/`portal`、`delete-account` 等账号管理子命令。（注：当前版本中接受位置参数的 `remote cloud endorse`、`approve-qr`、`revoke`、`rename`、`drain`、`sessions revoke` 与不带 `--link-stdin` 的 `join-invite` 因参数校验限制无法直接传位置参数，新设备背书、Web 扫码批准与设备吊销请在桌面端或移动端完成。）
- 自定义数据目录的后台执行节点建议在子命令前统一传入全局 `--data-dir <路径>` 或设置环境变量 `LEVER_DATA_DIR`（自建 CA 可通过 `--ca-cert` 或 `LEVER_CA_CERT` 指定）。

Agent 使用当前轮的执行身份。普通写入沿用交互审批、只读限制和无人值守策略。`request approve|deny|answer`、`run answer`、`decision answer` 与 `delegation remote-answer` 均限本机操作者调用，执行中的 Agent 无法回答任何审批或提问请求。`capabilities` 给出工作区命令的一般授权模式，具体操作还受资源状态和运行时能力限制。

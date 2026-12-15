# 用命令行操作 Lever

启动与 CLI 同版本的 Lever 后端后，在终端运行 `lever --help`。用 `lever <命令组> --help` 查看操作，继续加上子命令查看参数。工作区命令默认返回 JSON。下面的 shell 变量代表上一步返回的标识符。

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

`inbox list` 分别列出运行请求、脚本决策和远程委派请求。本机操作者可用 `decision answer --id "$decision" --json -` 提交包含 `allow`、`selected`、`note` 的决定。远程委派使用 `delegation remote-answer --id "$remoteRowId" --json -`，输入包含 `requestId` 和 `answer`。

## 发送、等待和重试

```sh
lever chat send --chat "$chat" --text '结合这份资料继续分析' \
  --file ./report.pdf --ref "note:$note" --quote "$run" \
  --command-id "$key" --check --timeout 10m
lever run wait --id "$run" --check
```

`--file` 和 `--ref` 都可以重复传入。引用支持 `note:ID`、`issue:ID`、`session:ID` 或完整引用 JSON。`--attachment` 使用已上传的附件 ID。`--quote` 默认引用该轮助手回复，引用用户输入时加 `--quote-role user`。上传遵循桌面端的个数、大小及运行时限制。

`chat send --check` 自动等待，创建成功后立即将运行 ID 写入标准错误，标准输出保留 JSON。只传 `--wait` 或单独使用 `run wait` 时，成功取得状态即返回 0。脚本需要判断本轮是否完成时加 `--check`。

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

`chat rename` 和 `topic rename` 可修改标题，话题还需传入所属 `--chat`。`session pin`、`unpin`、`read`、`clear` 沿用桌面端的置顶、已读和清除标记。已读和清除需指定 `--sequence`，不要用列表分页游标代替。分叉规则见[运行时能力](provider-capabilities.md)。

笔记支持 `notes search --query`、`move --id … --project …`、`archive`、`delete` 和 `restore`。删除移入笔记回收目录。管理指定 Agent 的记忆时先执行 `memory get --agent "$agent"`。用 `memory review --agent "$agent" --id "$suggestion" --action accept` 接受建议，或用 `dismiss` 忽略。只有用户明确要求时才修改记忆。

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

- `doctor` 汇总后端版本、节点、目录、运行时、插件、最近的 MCP 探测记录和近期失败。运行时探测检查安装及可获取的登录状态。真实模型调用需要单独验证。MCP 主动探测使用 `mcp test --id`。
- 用量时间范围支持 `24h`、`7d`、`30d`、`90d`。按 `agent`、`model`、`provider` 或 `project` 分组。费用沿用本地用量统计的估算。指定 `--scope lever` 只看 Lever。
- `providers add|update` 和 `mcp add|update` 使用对应的配置 JSON。新建 MCP 连接时在 JSON 中指定唯一的 `id`，新建运行时连接时省略 `id`。更新时传入 `--id` 和完整配置，避免把查询返回的探测字段写回。凭据用 `--json -` 从标准输入传入。停用和启用可直接使用 `disable|enable --id`。
- `skills install --directory` 注册本机技能目录。`skills attach|detach` 为指定 Agent 管理目录，`enable|disable` 按技能名控制可用性。`skills check|update` 使用 `skills subscriptions` 返回的订阅 ID。
- `plugins install --json -` 接受本机插件目录对象，如 `{"directory":"/path/to/plugin"}`。远端安装先用 `plugins preview --json -` 传入来源 URL、版本等信息。核对清单、风险与阻塞项后，选择 `plugins apply --preview "$id"` 或 `plugins discard --preview "$id"`。
- 全局设置按组读取和保存。修改前先读出完整对象，编辑后使用 `lever settings set auto-retry --json - < settings.json`。权限与防护设置、脚本决策回答和远程委派回答限本机操作者。

## 远程连接（盲中继与 Lever Cloud）

```sh
# 自建独立零知识盲中继（Standalone Relay）
lever remote relay set --endpoint https://relay.example.com --secret-stdin < relay.secret
# 自签名证书可附加 --tls-pin "$tlsPin"；自定义 QUIC UDP 端口可加 --quic-port 8443
lever remote relay status
lever remote relay pair --host-id "$hostId" --host-pub "$hostPub" --code "$code"
lever remote relay disconnect

# Lever Cloud 托管连接与设备管理
lever remote cloud login --email you@example.com
lever remote cloud verify --email you@example.com --code "$otp" --role workstation
# 或 OAuth 登录（无图形界面主机加 --no-open 打印链接）
lever remote cloud login --provider github --no-open --role executor
# 或通过已有可信设备生成的一次性邀请链接加入
lever remote cloud join-invite --role executor 'leverdevice://cloud-invite?...'
lever remote cloud status
lever remote cloud devices
lever remote cloud endorse "$deviceId"
lever remote cloud approve-qr 'leverdevice://web-auth?...'
lever remote cloud config --region asia-northeast1
lever remote cloud revoke "$deviceId"
lever remote cloud logout
```

- `remote relay set` 配置独立盲中继（推荐用 `--secret-stdin` 从标准输入传入密钥，避免留在 Shell 历史），与另一台同样接入该 Relay 的设备通过 `remote relay pair` 完成端到端身份配对；详见 [Relay 部署说明](../deploy/relay/README.md)。
- `remote cloud` 覆盖邮箱验证码与 OAuth 登录、一次性邀请加入（`join-invite`）、基于 Ed25519 背书链的新设备批准（`endorse`）、Cloud Web 扫码审批（`approve-qr`）、区域或自建 BYO 中继配置（`config --region` / `--custom-relay`）与设备吊销（`revoke`）。自定义数据目录的后台执行节点可统一传入 `--data-dir`。

Agent 使用当前轮的执行身份。普通写入沿用交互审批、只读限制和无人值守策略。执行中的 Agent 不能回答自己发起的请求。`capabilities` 给出工作区命令的一般授权模式，具体操作还受资源状态和运行时能力限制。

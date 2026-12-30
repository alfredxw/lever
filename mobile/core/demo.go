package main

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"lever/internal/model"
	p "lever/internal/remoteproto"
)

const (
	demoKey         = "demo-mode-v1"
	demoNodeID      = "demo-macbook"
	demoSpaceID     = "demo-space"
	demoUserID      = "demo-user"
	demoMobileID    = "demo-mobile"
	demoHostName    = "MacBook Pro (Demo)"
	demoEpoch       = "demo-epoch-1"
	demoRootID      = "demo-root-lever"
	demoRootPath    = "/workspace/lever-app"
)

// isDemoPairLink recognizes the canonical offline demo QR / deep link:
// leverdevice://pair?demo=1 (or demo=true).
func isDemoPairLink(link string) bool {
	u, err := url.Parse(strings.TrimSpace(link))
	if err != nil || u.Scheme != "leverdevice" || u.Host != "pair" || u.User != nil {
		return false
	}
	q := u.Query()
	v := strings.ToLower(strings.TrimSpace(q.Get("demo")))
	return v == "1" || v == "true"
}

type demoVirtualFile struct {
	Path    string
	Content string
	Version string
}

type demoAttachment struct {
	Meta model.Attachment
	Data []byte
}

type demoState struct {
	mu           sync.Mutex
	epoch        string
	seq          int64
	active       bool
	stopCh       chan struct{}
	agents       []model.Agent
	archived     []model.Agent
	chats        []model.Chat
	sessions     []model.Session
	runs         []model.Run
	requests     []model.Request
	receipts     map[string]p.Receipt
	readSeq      map[string]int64
	clearedSeq   map[string]int64
	pinnedAt     map[string]int64
	starred      map[string][]string
	delegation   model.DelegationSettings
	permission   model.PermissionSettings
	pushSettings p.PushSettings
	agentMemory  map[string]string
	issues       []model.Issue
	notes        []model.TaskNote
	noteHandover map[string]model.NoteHandover
	noteAssets   map[string][]byte
	attachments  map[string]demoAttachment
	avatars      map[string][]byte
	views        []model.TaskView
	sources      []model.TaskSource
	reminders    model.TaskReminderSettings
	bookmarkNote string
	draftNote    string
	worksOrg     model.WorksOrganizationSettings
	automations  []model.Automation
	autoRuns     []model.AutomationRun
	autoMemory   map[string]string
	files        map[string]*demoVirtualFile
	diffPatch    string
	diffFiles    []model.DiffFile
	commits      []model.GitCommit
}

func newDemoState(zh bool) *demoState {
	tr := func(z, e string) string {
		if zh {
			return z
		}
		return e
	}
	now := time.Now().UTC()
	ts := func(offset time.Duration) string {
		return now.Add(offset).Format(time.RFC3339)
	}
	boolPtr := func(v bool) *bool { return &v }
	intPtr := func(v int) *int { return &v }

	root := model.Root{ID: demoRootID, Path: demoRootPath}
	scope := model.Scope{Roots: []model.Root{root}, PrimaryRootID: demoRootID}

	agents := []model.Agent{
		{
			NodeID: demoNodeID,
			ID:     "agent-dev",
			Name:   "Build & Release",
			Avatar: &model.Avatar{Kind: "lucide", Value: "Terminal", Color: "gradient-coast"},
			Profile: model.Profile{
				ProjectID:         "proj-lever",
				Description:       "iOS / Go Core build verification, release checklist & code review",
				Instructions:      "Assist with release engineering, SwiftUI performance, and Go Core tests.",
				Scope:             scope,
				Provider:          "codex",
				Model:             "gpt-5.4",
				Effort:            "high",
				Permission:        "auto",
				Skills:            []string{"release-check", "ios-build"},
				Delegations:       []model.DelegationRule{},
				AcceptDelegations: boolPtr(true),
				MemoryEnabled:     boolPtr(true),
			},
			CreatedAt: ts(-72 * time.Hour),
			UpdatedAt: ts(-4 * time.Minute),
		},
		{
			NodeID: demoNodeID,
			ID:     "agent-design",
			Name:   "Product & Design",
			Avatar: &model.Avatar{Kind: "lucide", Value: "Sparkles", Color: "gradient-prism"},
			Profile: model.Profile{
				ProjectID:         "proj-lever",
				Description:       "Mobile onboarding, UX flows, and monochrome design review",
				Instructions:      "Keep UI minimal, crisp, and consistent in Light and Dark themes.",
				Scope:             scope,
				Provider:          "claude",
				Model:             "claude-sonnet-4-6",
				Effort:            "medium",
				Permission:        "auto",
				Skills:            []string{"ui-review"},
				Delegations:       []model.DelegationRule{},
				AcceptDelegations: boolPtr(true),
				MemoryEnabled:     boolPtr(true),
			},
			CreatedAt: ts(-60 * time.Hour),
			UpdatedAt: ts(-18 * time.Minute),
		},
		{
			NodeID: demoNodeID,
			ID:     "agent-ops",
			Name:   "Daily Brief",
			Avatar: &model.Avatar{Kind: "lucide", Value: "Bot", Color: "gradient-jade"},
			Profile: model.Profile{
				ProjectID:         "proj-lever",
				Description:       "Daily engineering digest, PR triage, and task summaries",
				Instructions:      "Summarize daily repository activity and highlight blockers.",
				Scope:             scope,
				Provider:          "gemini",
				Model:             "gemini-2.5-pro",
				Effort:            "medium",
				Permission:        "auto",
				Skills:            []string{"daily-digest"},
				Delegations:       []model.DelegationRule{},
				AcceptDelegations: boolPtr(true),
				MemoryEnabled:     boolPtr(true),
			},
			CreatedAt: ts(-48 * time.Hour),
			UpdatedAt: ts(-2 * time.Hour),
		},
	}

	chats := []model.Chat{
		{
			NodeID:    demoNodeID,
			ID:        "chat-dev",
			AgentID:   "agent-dev",
			Title:     "Build & Release",
			Source:    "user",
			CreatedAt: ts(-24 * time.Hour),
			UpdatedAt: ts(-3 * time.Minute),
		},
		{
			NodeID:    demoNodeID,
			ID:        "chat-design",
			AgentID:   "agent-design",
			Title:     "Product & Design",
			Source:    "user",
			CreatedAt: ts(-20 * time.Hour),
			UpdatedAt: ts(-14 * time.Minute),
		},
		{
			NodeID:    demoNodeID,
			ID:        "chat-ops",
			AgentID:   "agent-ops",
			Title:     "Daily Brief",
			Source:    "user",
			CreatedAt: ts(-16 * time.Hour),
			UpdatedAt: ts(-2 * time.Hour),
		},
	}

	sessions := []model.Session{
		{
			ID:        "sess-dev-main",
			ChatID:    "chat-dev",
			AgentID:   "agent-dev",
			Kind:      "main",
			Title:     tr("主对话", "Main Chat"),
			Scope:     scope,
			Selection: model.Selection{Provider: "codex", Model: "gpt-5.4", Effort: "high", Permission: "auto"},
			CreatedAt: ts(-24 * time.Hour),
		},
		{
			ID:        "topic-dev-release",
			ChatID:    "chat-dev",
			AgentID:   "agent-dev",
			Kind:      "topic",
			Title:     "TestFlight Release Preflight",
			Scope:     scope,
			Selection: model.Selection{Provider: "codex", Model: "gpt-5.4", Effort: "high", Permission: "auto"},
			Evidences: []model.SessionEvidence{
				{Key: "tests", Kind: "check", Label: "Unit Tests", Status: "passed", Summary: "42 passed", UpdatedAt: ts(-6 * time.Minute)},
				{Key: "archive", Kind: "check", Label: "Archive", Status: "pending", Summary: "Waiting approval", UpdatedAt: ts(-3 * time.Minute)},
			},
			CreatedAt: ts(-15 * time.Minute),
		},
		{
			ID:        "topic-dev-perf",
			ChatID:    "chat-dev",
			AgentID:   "agent-dev",
			Kind:      "topic",
			Title:     "Timeline 120fps Scroll Optimization",
			Scope:     scope,
			Selection: model.Selection{Provider: "codex", Model: "gpt-5.4", Effort: "medium", Permission: "auto"},
			CreatedAt: ts(-4 * time.Hour),
		},
		{
			ID:        "sess-design-main",
			ChatID:    "chat-design",
			AgentID:   "agent-design",
			Kind:      "main",
			Title:     tr("主对话", "Main Chat"),
			Scope:     scope,
			Selection: model.Selection{Provider: "claude", Model: "claude-sonnet-4-6", Effort: "medium", Permission: "auto"},
			CreatedAt: ts(-20 * time.Hour),
		},
		{
			ID:        "topic-design-onboarding",
			ChatID:    "chat-design",
			AgentID:   "agent-design",
			Kind:      "topic",
			Title:     "Mobile Feed Layout Choice",
			Scope:     scope,
			Selection: model.Selection{Provider: "claude", Model: "claude-sonnet-4-6", Effort: "medium", Permission: "auto"},
			CreatedAt: ts(-30 * time.Minute),
		},
		{
			ID:        "sess-ops-main",
			ChatID:    "chat-ops",
			AgentID:   "agent-ops",
			Kind:      "main",
			Title:     tr("主对话", "Main Chat"),
			Scope:     scope,
			Selection: model.Selection{Provider: "gemini", Model: "gemini-2.5-pro", Effort: "medium", Permission: "auto"},
			CreatedAt: ts(-16 * time.Hour),
		},
	}

	runs := []model.Run{
		{
			ID:             "run-dev-1",
			SessionID:      "sess-dev-main",
			ChatID:         "chat-dev",
			AgentID:        "agent-dev",
			Sequence:       101,
			UnreadSequence: 101,
			Input:          "Review the mobile sync layer and summarize the latest diff before TestFlight upload.",
			Selection:      model.Selection{Provider: "codex", Model: "gpt-5.4", Effort: "high", Permission: "auto"},
			Attachments:    []model.Attachment{},
			Status:         "completed",
			Items: []model.Item{
				{
					ID:     "item-dev-1-r",
					Kind:   "reasoning",
					Title:  "Inspecting sync pipeline",
					Text:   "Checked reconnect backoff and incremental pagination cursor invariants in SyncEngine.swift.",
					Status: "completed",
				},
				{
					ID:         "item-dev-1-t1",
					Kind:       "tool",
					Title:      "Read Sources/SyncEngine.swift",
					Text:       "func syncDelta(after cursor: Int64) async throws -> SyncPage {\n    let clamped = max(0, cursor)\n    return try await transport.fetch(after: clamped, limit: 40)\n}",
					Status:     "completed",
					ToolAction: model.ToolActionRead,
				},
				{
					ID:         "item-dev-1-t2",
					Kind:       "tool",
					Title:      "Run swift test --filter SyncEngineTests",
					Text:       "Test Suite 'SyncEngineTests' passed.\nExecuted 14 tests, with 0 failures in 0.42s.",
					Status:     "completed",
					ToolAction: model.ToolActionCommand,
					ExitCode:   intPtr(0),
				},
				{
					ID:     "item-dev-1-a",
					Kind:   "text",
					Phase:  model.ItemPhaseFinal,
					Status: "completed",
					Text: tr("已完成移动端同步层检查（`SyncEngine.swift` 与 `App.swift`）：\n\n"+
						"- **增量游标保护**：过滤非法负游标，避免切网重连后重复拉取全量历史。\n"+
						"- **单元测试全通过**：14/14 项同步与重连测试全部通过（耗时 0.42s）。\n"+
						"- **文件变更**：共修改 2 个文件（`+28 / -7`），可以点击右上角工作区图标查看完整代码与 Diff。\n\n"+
						"```swift\nlet clamped = max(0, cursor)\nreturn try await transport.fetch(after: clamped, limit: 40)\n```\n\n"+
						"你可以直接在下方输入框发送任意消息，或点开「TestFlight Release Preflight」话题体验移动端审批操作。",
						"Finished reviewing the mobile sync layer (`SyncEngine.swift` and `App.swift`):\n\n"+
							"- **Cursor guard**: Clamps invalid negative cursors so reconnecting never re-fetches full history.\n"+
							"- **Unit tests passing**: 14/14 sync and reconnect tests passed (0.42s).\n"+
							"- **File changes**: 2 files modified (`+28 / -7`). Tap the workspace button in the top right to inspect files and diffs.\n\n"+
							"```swift\nlet clamped = max(0, cursor)\nreturn try await transport.fetch(after: clamped, limit: 40)\n```\n\n"+
							"Send any message below, or open the **TestFlight Release Preflight** topic to try mobile approvals."),
				},
			},
			CreatedAt:  ts(-2 * time.Hour),
			StartedAt:  ts(-2 * time.Hour),
			FinishedAt: ts(-118 * time.Minute),
			Diff:       &model.RunDiffSummary{Files: 2, Additions: 28, Deletions: 7},
		},
		{
			ID:             "run-dev-perf-1",
			SessionID:      "topic-dev-perf",
			ChatID:         "chat-dev",
			AgentID:        "agent-dev",
			Sequence:       102,
			UnreadSequence: 102,
			Input:          "Why were long chat timelines dropping frames on rapid scrolling?",
			Selection:      model.Selection{Provider: "codex", Model: "gpt-5.4", Effort: "medium", Permission: "auto"},
			Attachments:    []model.Attachment{},
			Status:         "completed",
			Items: []model.Item{
				{
					ID:     "item-perf-a",
					Kind:   "text",
					Phase:  model.ItemPhaseFinal,
					Status: "completed",
					Text: tr("主要瓶颈是流式增量刷新时整条时间线重绘。改为按单条 `LiveItemTextBox` 精细观察并开启延迟折叠步骤（`steps=lazy`）后：\n\n"+
						"| 指标 | 优化前 | 优化后 |\n"+
						"| --- | --- | --- |\n"+
						"| 首屏打开耗时 | 420ms | 68ms |\n"+
						"| 快速滑动帧率 | 72 fps | 120 fps |\n"+
						"| 单页传输体积 | 1.8 MB | 64 KB |",
						"The bottleneck was full-timeline re-rendering on streaming deltas. Switching to per-item observation (`LiveItemTextBox`) with lazy step folding (`steps=lazy`) improved:\n\n"+
							"| Metric | Before | After |\n"+
							"| --- | --- | --- |\n"+
							"| Initial open time | 420ms | 68ms |\n"+
							"| Fast scroll FPS | 72 fps | 120 fps |\n"+
							"| Page payload size | 1.8 MB | 64 KB |"),
				},
			},
			CreatedAt:  ts(-4 * time.Hour),
			StartedAt:  ts(-4 * time.Hour),
			FinishedAt: ts(-238 * time.Minute),
		},
		{
			ID:             "run-dev-approval",
			SessionID:      "topic-dev-release",
			ChatID:         "chat-dev",
			AgentID:        "agent-dev",
			Sequence:       105,
			UnreadSequence: 105,
			Input:          "Run final iOS Release verification and prepare TestFlight upload notes.",
			Selection:      model.Selection{Provider: "codex", Model: "gpt-5.4", Effort: "high", Permission: "auto"},
			Attachments:    []model.Attachment{},
			Status:         "waiting_user",
			Items: []model.Item{
				{
					ID:     "item-dev-app-r",
					Kind:   "reasoning",
					Title:  "Checking signing & privacy manifest",
					Text:   "Verified PrivacyInfo.xcprivacy and bundle versions match across main app and extensions. Ready to execute release test command.",
					Status: "completed",
				},
				{
					ID:     "item-dev-app-c",
					Kind:   "text",
					Phase:  model.ItemPhaseCommentary,
					Status: "completed",
					Text:   tr("已完成 `PrivacyInfo.xcprivacy` 和版本号一致性校验，准备执行 Release 测试构建。请审批下方命令以继续（Approve to continue）：", "Verified `PrivacyInfo.xcprivacy` and bundle version consistency. Ready to run the Release test build. Approve the command below to continue:"),
				},
			},
			CreatedAt: ts(-12 * time.Minute),
			StartedAt: ts(-12 * time.Minute),
		},
		{
			ID:             "run-design-1",
			SessionID:      "sess-design-main",
			ChatID:         "chat-design",
			AgentID:        "agent-design",
			Sequence:       201,
			UnreadSequence: 201,
			Input:          "Summarize the mobile monochrome design principles and pairing flow.",
			Selection:      model.Selection{Provider: "claude", Model: "claude-sonnet-4-6", Effort: "medium", Permission: "auto"},
			Attachments:    []model.Attachment{},
			Status:         "completed",
			Items: []model.Item{
				{
					ID:     "item-design-a",
					Kind:   "text",
					Phase:  model.ItemPhaseFinal,
					Status: "completed",
					Text: tr("Lever 移动端遵循黑白灰阶主视觉，只用局部色彩标示状态与 Agent 头像：\n\n"+
						"- **黑白灰主基调**：Light / Dark 双主题自适应，阅读长回复不刺眼。\n"+
						"- **状态色点缀**：翡翠绿表示在线/运行中，琥珀黄提示待审批，红色标示未读与异常。\n"+
						"- **零配置体验**：登录 Lever Cloud 即可跨网端到端直连名下电脑，也支持局域网扫码直连与自建中继。\n\n"+
						"```mermaid\nflowchart LR\n  Phone[\"iPhone / Android\"] -->|Cloud / QR| Pair[\"E2EE Direct & Relay\"]\n  Pair --> Chat[\"Chats & Approvals\"]\n  Pair --> Works[\"Tasks & Notes\"]\n  Pair --> Auto[\"Automations\"]\n```",
						"Lever Mobile uses a neutral monochrome palette with selective color accents for status indicators and Agent avatars:\n\n"+
							"- **Neutral canvas**: Adaptive Light and Dark themes keep long conversations comfortable to read.\n"+
							"- **Status accents**: Emerald for online/running, amber for pending approvals, and red for unread or errors.\n"+
							"- **Zero-config access**: Sign in to Lever Cloud for cross-network E2EE access, or connect via LAN QR pairing and self-hosted relay.\n\n"+
							"```mermaid\nflowchart LR\n  Phone[\"iPhone / Android\"] -->|Cloud / QR| Pair[\"E2EE Direct & Relay\"]\n  Pair --> Chat[\"Chats & Approvals\"]\n  Pair --> Works[\"Tasks & Notes\"]\n  Pair --> Auto[\"Automations\"]\n```"),
				},
			},
			CreatedAt:  ts(-5 * time.Hour),
			StartedAt:  ts(-5 * time.Hour),
			FinishedAt: ts(-299 * time.Minute),
		},
		{
			ID:             "run-design-q",
			SessionID:      "topic-design-onboarding",
			ChatID:         "chat-design",
			AgentID:        "agent-design",
			Sequence:       204,
			UnreadSequence: 204,
			Input:          "Which default layout should we ship for the Agents feed on iPhone?",
			Selection:      model.Selection{Provider: "claude", Model: "claude-sonnet-4-6", Effort: "medium", Permission: "auto"},
			Attachments:    []model.Attachment{},
			Status:         "waiting_user",
			Items: []model.Item{
				{
					ID:     "item-design-q-c",
					Kind:   "text",
					Phase:  model.ItemPhaseCommentary,
					Status: "completed",
					Text:   tr("对比了两种首页话题呈现方式，请直接点选偏好方案（Select an option below）：", "Compared two default topic layouts for the mobile feed. Select your preferred option below:"),
				},
			},
			CreatedAt: ts(-18 * time.Minute),
			StartedAt: ts(-18 * time.Minute),
		},
		{
			ID:             "run-ops-1",
			SessionID:      "sess-ops-main",
			ChatID:         "chat-ops",
			AgentID:        "agent-ops",
			Sequence:       301,
			UnreadSequence: 301,
			Input:          "Generate today's engineering summary.",
			Selection:      model.Selection{Provider: "gemini", Model: "gemini-2.5-pro", Effort: "medium", Permission: "auto"},
			Attachments:    []model.Attachment{},
			Status:         "completed",
			Items: []model.Item{
				{
					ID:     "item-ops-a",
					Kind:   "text",
					Phase:  model.ItemPhaseFinal,
					Status: "completed",
					Text: tr("### 今日工程早报（Demo）\n\n"+
						"1. **构建状态**：主分支 CI 全部通过，Go Core 与 SwiftUI 测试耗时 1m 42s。\n"+
						"2. **待处理审批**：`Build & Release` 有 1 条发布构建命令等待你的确认。\n"+
						"3. **今日重点任务**：在底部「工作」标签页已为你整理好发布清单与离线笔记。",
						"### Daily Engineering Digest (Demo)\n\n"+
							"1. **Build status**: Main branch CI is green; Go Core & SwiftUI tests completed in 1m 42s.\n"+
							"2. **Pending approval**: `Build & Release` has 1 release test command awaiting your review.\n"+
							"3. **Today's tasks**: Your release checklist and offline notes are ready in the **Works** tab."),
				},
			},
			CreatedAt:  ts(-2 * time.Hour),
			StartedAt:  ts(-2 * time.Hour),
			FinishedAt: ts(-119 * time.Minute),
		},
	}

	requests := []model.Request{
		{
			ID:        "req-dev-approval",
			RunID:     "run-dev-approval",
			ChatID:    "chat-dev",
			SessionID: "topic-dev-release",
			Kind:      "approval",
			Title:     "Run release verification command",
			Detail:    "xcodebuild -scheme Lever -configuration Release test",
			Questions: []model.Question{},
			Options: []model.RequestOption{
				{ID: "allow_once", Name: tr("允许一次", "Allow Once"), Allow: true},
				{ID: "deny", Name: tr("拒绝", "Deny"), Allow: false},
			},
			AllowOnce: &model.Answer{Allow: true, OptionID: "allow_once"},
			Status:    "pending",
		},
		{
			ID:        "req-design-question",
			RunID:     "run-design-q",
			ChatID:    "chat-design",
			SessionID: "topic-design-onboarding",
			Kind:      "question",
			Title:     tr("确认首页默认话题密度", "Choose default feed topic density"),
			Detail:    tr("请选择移动端「对话」页默认采用的话题展开样式", "Choose how topics appear by default on the Chats tab"),
			Questions: []model.Question{
				{
					ID:     "layout",
					Header: "Feed Layout",
					Text:   tr("你偏好哪种默认话题展示方式？", "Which topic layout do you prefer by default?"),
					Options: []model.QuestionOption{
						{ID: "compact", Label: tr("紧凑展开列表（推荐）", "Compact expanded list (Recommended)"), Description: tr("同屏展示更多 Agent 与活跃话题", "Show more Agents and active topics at a glance"), Recommended: true},
						{ID: "collapsed", Label: tr("默认折叠话题", "Collapsed topics by default"), Description: tr("先看 Agent 摘要，按需点开话题", "Start with Agent summaries and expand topics on demand")},
					},
					AllowCustom: boolPtr(true),
					Required:    boolPtr(true),
				},
			},
			Status: "pending",
		},
	}

	tomorrow := now.Add(24 * time.Hour)
	issues := []model.Issue{
		{
			ID:              "issue-demo-1",
			SourceKind:      model.IssueSourceManual,
			Source:          "manual",
			Title:           tr("完成 TestFlight 外部测试审核说明与演示模式", "Finalize TestFlight review notes and Demo Mode"),
			Body:            tr("提供扫码即用的离线演示模式（leverdevice://pair?demo=1），确保审核员与新用户可零门槛体验完整功能。", "Provide an offline scan-to-try Demo Mode (leverdevice://pair?demo=1) so reviewers and new users can explore every feature."),
			Project:         "Lever Mobile",
			Status:          model.IssueStatusTodo,
			BoardStatus:     model.IssueBoardStatusTodo,
			Priority:        model.WorkItemPriorityHigh,
			AssigneeAgentID: "agent-dev",
			DueAt:           tomorrow.UnixMilli(),
			DueDate:         tomorrow.Format("2006-01-02"),
			Done:            false,
			CreatedAt:       ts(-6 * time.Hour),
			UpdatedAt:       ts(-25 * time.Minute),
		},
		{
			ID:              "issue-demo-2",
			SourceKind:      model.IssueSourceNote,
			Source:          "note",
			NoteID:          "note-demo-release",
			NoteTaskID:      "nt-1",
			Title:           tr("核对 Light / Dark 主题与平板横屏适配", "Verify Light / Dark themes and tablet landscape layout"),
			Body:            tr("检查对话流、工作看板与设置页在浅色与深色模式下的对比度与间距。", "Review contrast and spacing across Chats, Works, and Settings in both light and dark modes."),
			Project:         "Lever Mobile",
			Status:          model.IssueStatusTodo,
			BoardStatus:     model.IssueBoardStatusTodo,
			Priority:        model.WorkItemPriorityMedium,
			AssigneeAgentID: "agent-design",
			Done:            false,
			CreatedAt:       ts(-10 * time.Hour),
			UpdatedAt:       ts(-1 * time.Hour),
		},
		{
			ID:               "issue-demo-3",
			SourceKind:       model.IssueSourceManual,
			Source:           "agent",
			Title:            tr("验证弱网切换 Wi-Fi / 5G 时游标续传稳定性", "Verify cursor resume stability on Wi-Fi / 5G handoff"),
			Body:             tr("由 Build & Release Agent 提出：确认切换网络后不会丢弃未读进度或重复发送草稿。", "Proposed by Build & Release Agent: confirm network switching preserves unread cursors and avoids duplicate sends."),
			Project:          "Lever Core",
			Status:           model.IssueStatusTriage,
			BoardStatus:      model.IssueBoardStatusTriage,
			Priority:         model.WorkItemPriorityMedium,
			AssigneeAgentID:  "agent-dev",
			CreatedByAgentID: "agent-dev",
			Done:             false,
			CreatedAt:        ts(-3 * time.Hour),
			UpdatedAt:        ts(-40 * time.Minute),
		},
		{
			ID:              "issue-demo-4",
			SourceKind:      model.IssueSourceManual,
			Source:          "manual",
			Title:           tr("配置 PrivacyInfo.xcprivacy 与推送扩展版本号校验", "Verify PrivacyInfo.xcprivacy and extension version parity"),
			Body:            tr("已在 build-app.sh 中加入归档前自动校验，确保主 App 与扩展版本号一致。", "Added automatic pre-archive verification in build-app.sh to keep main app and extension versions in sync."),
			Project:         "Lever Mobile",
			Status:          model.IssueStatusDone,
			BoardStatus:     model.IssueBoardStatusDone,
			Priority:        model.WorkItemPriorityLow,
			AssigneeAgentID: "agent-ops",
			Done:            true,
			CreatedAt:       ts(-28 * time.Hour),
			UpdatedAt:       ts(-5 * time.Hour),
		},
	}

	notes := []model.TaskNote{
		{
			ID:      "note-demo-release",
			Title:   "v0.4.1 Mobile Release Checklist",
			Project: "Lever Mobile",
			State:   model.TaskNoteActive,
			Version: "v1",
			Path:    "release-checklist.md",
			Markdown: tr("# v0.4.1 Mobile Release Checklist\n\n"+
				"用于跟踪本次 iOS / Android 版本发布的最后几项确认：\n\n"+
				"- [x] Go Core XCFramework 编译与单元测试通过\n"+
				"- [x] `PrivacyInfo.xcprivacy` 与权限文案检查完成\n"+
				"- [ ] 核对 Light / Dark 主题与平板横屏适配\n"+
				"- [ ] 提交 TestFlight 外部测试演示二维码\n\n"+
				"你可以直接在下方编辑这条离线笔记，修改会即时保存在当前演示会话中。",
				"# v0.4.1 Mobile Release Checklist\n\n"+
					"Final checks for the iOS / Android release:\n\n"+
					"- [x] Go Core XCFramework build and unit tests passing\n"+
					"- [x] `PrivacyInfo.xcprivacy` and permission descriptions verified\n"+
					"- [ ] Verify Light / Dark themes and tablet landscape layout\n"+
					"- [ ] Submit TestFlight demo QR code\n\n"+
					"Feel free to edit this offline note directly; changes are saved in this demo session."),
		},
		{
			ID:      "note-demo-arch",
			Title:   tr("LAN 直连与加密中继切换设计备忘", "LAN Direct & Encrypted Relay Failover Notes"),
			Project: "Lever Core",
			State:   model.TaskNoteActive,
			Version: "v1",
			Path:    "sync-notes.md",
			Markdown: tr("# LAN 直连与加密中继切换设计备忘\n\n"+
				"1. **同 Wi-Fi 优先局域网直连**：基于 Bonjour 发现 + Ed25519 公钥钉扎，低延迟直连本机。\n"+
				"2. **外出自动切换加密中继**：离开局域网后通过 Lever Cloud 或自建 `lever-relay` 自动建立端到端加密通道，并保留离线缓存与推送通知。\n"+
				"3. **端到端密钥隔离**：中继节点只转发密文，聊天正文与审批命令仅保留在用户自己的设备上。",
				"# LAN Direct & Encrypted Relay Failover Notes\n\n"+
					"1. **LAN-first on the same Wi-Fi**: Bonjour discovery + Ed25519 key pinning for low-latency direct access.\n"+
					"2. **Seamless encrypted relay failover away from home**: Automatically routes through Lever Cloud or self-hosted `lever-relay` with offline cache and encrypted push alerts.\n"+
					"3. **End-to-end key isolation**: Relays only forward ciphertext; prompts and approvals stay strictly on your own devices."),
		},
	}

	views := []model.TaskView{
		{
			ID:       "view-demo-all",
			Name:     tr("全部任务", "All Tasks"),
			Group:    "status",
			Sort:     "priority",
			Filters:  model.TaskViewFilters{},
			Revision: 1,
		},
		{
			ID:       "view-demo-mobile",
			Name:     "Lever Mobile",
			Group:    "status",
			Filters:  model.TaskViewFilters{Project: []string{"Lever Mobile"}},
			Revision: 1,
		},
	}

	nextMorning := time.Date(now.Year(), now.Month(), now.Day(), 9, 0, 0, 0, time.UTC)
	if !nextMorning.After(now) {
		nextMorning = nextMorning.Add(24 * time.Hour)
	}
	autoRuns := []model.AutomationRun{
		{
			ID:           "arun-demo-1",
			AutomationID: "auto-demo-brief",
			AgentID:      "agent-ops",
			Name:         tr("每日工程早报", "Daily Engineering Digest"),
			Trigger:      "schedule",
			CreatedAt:    ts(-3 * time.Hour),
			FinishedAt:   ts(-179 * time.Minute),
			Status:       "completed",
			Done:         true,
			Summary:      tr("主分支 14 项单元测试通过；1 个发布审批待确认；无新增阻塞缺陷。", "14 main-branch unit tests passed; 1 release approval pending; no new blockers."),
			ReportItems: []string{
				tr("CI Pipeline: main 分支构建通过 (1m 42s)", "CI Pipeline: main branch passed (1m 42s)"),
				tr("Pending Approval: Build & Release 等待确认 release test 命令", "Pending Approval: Build & Release awaiting release test confirmation"),
				tr("Works: 2 项高优先级任务计划在明日发布前完成", "Works: 2 high-priority tasks scheduled before tomorrow's release"),
			},
			Execution: &model.TaskExecution{
				AutomationID: "auto-demo-brief",
				Title:        tr("每日工程早报", "Daily Engineering Digest"),
				TaskID:       "arun-demo-1",
				ChatID:       "chat-ops",
				AgentID:      "agent-ops",
				SessionID:    "sess-ops-main",
				RunID:        "run-ops-1",
				Status:       "completed",
				ActivityAt:   ts(-179 * time.Minute),
				Done:         true,
			},
		},
		{
			ID:           "arun-demo-2",
			AutomationID: "auto-demo-release",
			AgentID:      "agent-dev",
			Name:         tr("发布前构建巡检", "Release Preflight Check"),
			Trigger:      "manual",
			CreatedAt:    ts(-26 * time.Hour),
			FinishedAt:   ts(-1555 * time.Minute),
			Status:       "completed",
			Done:         true,
			Summary:      tr("检查 iOS 打包配置、核心库导出符号与增量同步回归用例，全部绿色。", "Checked iOS packaging config, exported Go Core symbols, and incremental sync regressions — all green."),
			PullRequests: []model.AutomationPullRequest{
				{Repository: "lever/mobile", Number: "#142", Label: "Sync cursor guard & demo mode"},
			},
			ChangeSummary: &model.AutomationChangeSummary{Files: 2, Additions: 28, Deletions: 7},
			ReportItems: []string{
				"Verified LeverCore.xcframework arm64 & simulator slices",
				"All 14 SyncEngineTests passed",
			},
		},
	}

	automations := []model.Automation{
		{
			AutomationInput: model.AutomationInput{
				Name:   tr("每日工程早报", "Daily Engineering Digest"),
				Prompt: tr("汇总过去 24 小时仓库提交、测试状态和待跟进任务，生成简明早报。", "Summarize repository commits, test status, and follow-up tasks from the past 24 hours into a concise brief."),
				Trigger: model.AutomationTrigger{
					Kind: "schedule",
					Schedule: &model.AutomationSchedule{
						Time:     "09:00",
						Timezone: "UTC",
						Weekdays: []int{1, 2, 3, 4, 5},
					},
				},
				Destination: model.AutomationDestination{
					Mode:    "chat",
					ChatID:  "chat-ops",
					AgentID: "agent-ops",
				},
				MemoryEnabled: boolPtr(true),
			},
			ID:          "auto-demo-brief",
			Enabled:     true,
			NextAt:      nextMorning.Unix(),
			BoundChatID: "chat-ops",
			RecentRuns: []model.AutomationRunSummary{
				{
					RunID:     "arun-demo-1",
					AgentID:   "agent-ops",
					Status:    "completed",
					Done:      true,
					CreatedAt: ts(-3 * time.Hour),
				},
			},
		},
		{
			AutomationInput: model.AutomationInput{
				Name:   tr("发布前构建巡检", "Release Preflight Check"),
				Prompt: tr("检查移动端版本号、隐私清单与 Go Core 测试，输出可发布报告。", "Check mobile bundle versions, privacy manifest, and Go Core tests, then output a release readiness report."),
				Trigger: model.AutomationTrigger{
					Kind: "manual",
				},
				Destination: model.AutomationDestination{
					Mode:    "topic",
					ChatID:  "chat-dev",
					AgentID: "agent-dev",
				},
				MemoryEnabled: boolPtr(true),
			},
			ID:          "auto-demo-release",
			Enabled:     true,
			BoundChatID: "chat-dev",
			RecentRuns: []model.AutomationRunSummary{
				{
					RunID:     "arun-demo-2",
					AgentID:   "agent-dev",
					Status:    "completed",
					Done:      true,
					CreatedAt: ts(-26 * time.Hour),
				},
			},
		},
	}

	files := map[string]*demoVirtualFile{
		"README.md": {
			Path:    "README.md",
			Version: "v1",
			Content: "# Lever Mobile Demo Workspace\n\n" +
				"This is a built-in interactive demo workspace showcasing Lever's mobile companion features:\n\n" +
				"- **Chats & Topics**: Follow AI coding agents, expand tool steps, and respond to approvals.\n" +
				"- **Workspace & Diffs**: Browse repository files and review unified diffs on mobile.\n" +
				"- **Works**: Manage tasks, deadlines, and Markdown notes offline or online.\n" +
				"- **Automations**: Inspect scheduled agent runs and trigger them on demand.\n",
		},
		"Sources/App.swift": {
			Path:    "Sources/App.swift",
			Version: "v1",
			Content: "import SwiftUI\n\n@main\nstruct DemoLeverApp: App {\n    @State private var syncEngine = SyncEngine()\n\n    var body: some Scene {\n        WindowGroup {\n            ContentView(engine: syncEngine)\n        }\n    }\n}\n",
		},
		"Sources/SyncEngine.swift": {
			Path:    "Sources/SyncEngine.swift",
			Version: "v1",
			Content: "import Foundation\n\nfinal class SyncEngine {\n    private(set) var cursor: Int64 = 0\n\n    func syncDelta(after cursor: Int64) async throws -> Int64 {\n        let clamped = max(0, cursor)\n        self.cursor = clamped + 1\n        return self.cursor\n    }\n}\n",
		},
		"Tests/SyncEngineTests.swift": {
			Path:    "Tests/SyncEngineTests.swift",
			Version: "v1",
			Content: "import XCTest\n\nfinal class SyncEngineTests: XCTestCase {\n    func testClampsNegativeCursor() async throws {\n        let engine = SyncEngine()\n        let next = try await engine.syncDelta(after: -10)\n        XCTAssertEqual(next, 1)\n    }\n}\n",
		},
	}

	diffFiles := []model.DiffFile{
		{Path: "Sources/SyncEngine.swift", Status: "modified", Additions: 19, Deletions: 5},
		{Path: "Tests/SyncEngineTests.swift", Status: "modified", Additions: 9, Deletions: 2},
	}
	diffPatch := `diff --git a/Sources/SyncEngine.swift b/Sources/SyncEngine.swift
index 2b8c101..9e4f212 100644
--- a/Sources/SyncEngine.swift
+++ b/Sources/SyncEngine.swift
@@ -3,7 +3,9 @@ import Foundation
 final class SyncEngine {
     private(set) var cursor: Int64 = 0
 
-    func syncDelta(after cursor: Int64) async throws -> Int64 {
-        self.cursor = cursor + 1
+    func syncDelta(after cursor: Int64) async throws -> Int64 {
+        let clamped = max(0, cursor)
+        self.cursor = clamped + 1
         return self.cursor
     }
 }
diff --git a/Tests/SyncEngineTests.swift b/Tests/SyncEngineTests.swift
index 4a9e331..71c8024 100644
--- a/Tests/SyncEngineTests.swift
+++ b/Tests/SyncEngineTests.swift
@@ -1,6 +1,11 @@
 import XCTest
 
 final class SyncEngineTests: XCTestCase {
-    func testSync() async throws {
+    func testClampsNegativeCursor() async throws {
+        let engine = SyncEngine()
+        let next = try await engine.syncDelta(after: -10)
+        XCTAssertEqual(next, 1)
     }
 }
`

	commits := []model.GitCommit{
		{Hash: "9e4f212c81b3d0a7f5e621c44b98d12a7f3108ab", Subject: "Guard incremental sync cursor on network switch", CommittedAt: ts(-2 * time.Hour)},
		{Hash: "3c11a8b94d2f0e61c3a579801d4f620a11b2c3d4", Subject: "Optimize lazy tool steps rendering for 120fps timelines", CommittedAt: ts(-6 * time.Hour)},
		{Hash: "7f88102e9a4c5b31d2e809f1c23456789abcdef0", Subject: "Add TestFlight privacy manifest and release checks", CommittedAt: ts(-24 * time.Hour)},
	}

	return &demoState{
		epoch:    demoEpoch,
		seq:      400,
		active:   true,
		stopCh:   make(chan struct{}),
		agents:   agents,
		archived: []model.Agent{},
		chats:    chats,
		sessions: sessions,
		runs:     runs,
		requests: requests,
		receipts: map[string]p.Receipt{},
		readSeq: map[string]int64{
			"sess-dev-main":    101,
			"topic-dev-perf":   102,
			"sess-design-main": 201,
			"sess-ops-main":    301,
		},
		clearedSeq: map[string]int64{},
		pinnedAt:   map[string]int64{},
		starred: map[string][]string{
			"codex":  {"gpt-5.4"},
			"claude": {"claude-sonnet-4-6"},
			"gemini": {"gemini-2.5-pro"},
		},
		delegation: model.DelegationSettings{
			DefaultPolicy: model.DelegationPolicyAll,
			MaxDepth:      2,
			MaxConcurrent: 5,
			Visibility:    model.DelegationVisibilityRunningOnly,
			ChatMode:      model.DelegationChatModeSingle,
			WaitMode:      model.DelegationWaitModeAsync,
		},
		permission: model.PermissionSettings{
			DefaultMode: model.DefaultPermissionAuto,
		},
		pushSettings: p.PushSettings{
			Available:                false,
			Enabled:                  false,
			SilenceWhenDesktopActive: true,
			NotifyRequests:           true,
			NotifyResults:            true,
			NotifyFailures:           true,
			LiveActivityMode:         "always",
			LiveActivitySilence:      false,
		},
		agentMemory: map[string]string{
			"agent-dev":    "- Always run Go Core unit tests before building TestFlight archives.\n- Keep iOS and extensions on matching versions.",
			"agent-design": "- Maintain crisp monochrome Light and Dark palettes.\n- Reserve accent colors for status dots and agent avatars.",
			"agent-ops":    "- Summarize CI checks and pending approvals in the morning digest.",
		},
		issues:       issues,
		notes:        notes,
		noteHandover: map[string]model.NoteHandover{},
		noteAssets:   map[string][]byte{},
		attachments:  map[string]demoAttachment{},
		avatars:      map[string][]byte{},
		views:        views,
		sources:      []model.TaskSource{},
		reminders: model.TaskReminderSettings{
			DefaultRemindOffsets: []int{30},
			AllDayReminderTime:   "09:00",
		},
		automations: automations,
		autoRuns:    autoRuns,
		autoMemory: map[string]string{
			"auto-demo-brief":   "- Group digest by CI, Pending Approvals, and Works tasks.",
			"auto-demo-release": "- Confirm PrivacyInfo.xcprivacy and build number increments.",
		},
		files:     files,
		diffPatch: diffPatch,
		diffFiles: diffFiles,
		commits:   commits,
	}
}

func (c *core) demoModeState() (bool, error) {
	if _, err := c.accounts(); err == nil {
		return false, nil
	} else if !errors.Is(err, errSecretNotFound) {
		return false, err
	}
	raw, err := c.secretGet(demoKey)
	if err != nil {
		if errors.Is(err, errSecretNotFound) {
			return false, nil
		}
		return false, err
	}
	return strings.TrimSpace(string(raw)) != "", nil
}

func (c *core) isDemoMode() bool {
	active, err := c.demoModeState()
	return err == nil && active
}

func (c *core) ensureDemo() *demoState {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.demo == nil {
		c.demo = newDemoState(c.isChinese())
	}
	return c.demo
}

func (c *core) enterDemoMode() error {
	c.accountMu.Lock()
	defer c.accountMu.Unlock()
	if _, err := c.accounts(); err == nil {
		return errors.New(c.tr("当前已配对真实设备，请先在设置中解除配对后再进入演示模式", "A real device is already paired. Unpair it in Settings before entering Demo Mode"))
	} else if !errors.Is(err, errSecretNotFound) {
		return err
	}
	if err := c.secretSet(demoKey, []byte("1")); err != nil {
		return err
	}
	c.mu.Lock()
	if c.demo != nil {
		c.demo.close()
	}
	c.demo = newDemoState(c.isChinese())
	c.mu.Unlock()
	return nil
}

func (c *core) clearDemoModeLocked() {
	_ = c.secretDelete(demoKey)
	c.mu.Lock()
	if c.demo != nil {
		c.demo.close()
		c.demo = nil
	}
	c.mu.Unlock()
}

func (c *core) exitDemoMode() error {
	c.accountMu.Lock()
	defer c.accountMu.Unlock()
	c.clearDemoModeLocked()
	return nil
}

func (d *demoState) close() {
	d.mu.Lock()
	if d.active {
		d.active = false
		close(d.stopCh)
	}
	d.mu.Unlock()
}

func (d *demoState) nextSeqLocked() int64 {
	d.seq++
	return d.seq
}

func demoFeatures() []string {
	return []string{
		p.FeaturePeer,
		p.FeatureFiles,
		p.FeatureHostFiles,
		p.FeatureWorkspaceAssets,
		p.FeatureManage,
		p.FeatureGit,
		p.FeaturePushNotices,
		p.FeatureChatControls,
		p.FeatureHealth,
		p.FeatureAgentSkills,
		p.FeatureWorks,
		p.FeatureAutomations,
		p.FeatureLiveRuns,
		p.FeatureUsage,
		p.FeatureModelRefresh,
		"demo_v1",
	}
}

func demoNodeDescriptor() p.NodeDescriptor {
	delegationEnabled := true
	return p.NodeDescriptor{
		NodeID:                demoNodeID,
		Name:                  demoHostName,
		Platform:              "darwin",
		LeverVersion:          "0.7.0",
		ProtocolVersion:       p.Version,
		MinCompatibleProtocol: p.Version,
		Features:              demoFeatures(),
		Online:                true,
		CanControl:            true,
		AccessLevel:           p.AccessAdmin,
		ReadOnlyFS:            false,
		DelegationEnabled:     &delegationEnabled,
		BrowseRoots:           []p.BrowseRootInfo{{ID: demoRootID, Name: "lever-app"}},
	}
}

func (d *demoState) demoStatusPayload() map[string]any {
	return map[string]any{
		"paired":        true,
		"demo":          true,
		"direct":        false,
		"directPeerIds": []string{},
		"hostName":      demoHostName,
		"hostPlatform":  "darwin",
		"origin":        "",
		"hubId":         demoNodeID,
		"spaceId":       demoSpaceID,
		"deviceId":      demoMobileID,
		"userId":        demoUserID,
		"pushEnabled":   false,
	}
}

func (d *demoState) buildOverviewLocked(withProgress bool) p.NodeOverview {
	convs := make([]model.Conversation, 0, len(d.sessions))
	for _, s := range d.sessions {
		var lastRun *model.Run
		for i := range d.runs {
			r := &d.runs[i]
			if r.SessionID == s.ID && !r.Superseded {
				if lastRun == nil || r.Sequence >= lastRun.Sequence {
					lastRun = r
				}
			}
		}
		preview := s.Title
		msgAt := s.CreatedAt
		finAt := ""
		var unreadSeq int64
		if lastRun != nil {
			msgAt = lastRun.CreatedAt
			finAt = lastRun.FinishedAt
			unreadSeq = lastRun.UnreadSequence
			if unreadSeq == 0 {
				unreadSeq = lastRun.Sequence
			}
			if txt := runPreviewText(*lastRun); txt != "" {
				preview = txt
			}
		}
		convs = append(convs, model.Conversation{
			NodeID:          demoNodeID,
			ID:              s.ID,
			ChatID:          s.ChatID,
			AgentID:         s.AgentID,
			Kind:            s.Kind,
			Title:           s.Title,
			Preview:         preview,
			CreatedAt:       s.CreatedAt,
			MessageAt:       msgAt,
			FinishedAt:      finAt,
			UnreadSequence:  unreadSeq,
			ReadSequence:    d.readSeq[s.ID],
			ClearedSequence: d.clearedSeq[s.ID],
			PinnedAt:        d.pinnedAt[s.ID],
			Evidences:       slices.Clone(s.Evidences),
		})
	}
	ov := p.NodeOverview{
		DelegationSettings: &d.delegation,
		PermissionSettings: &d.permission,
		Node:               demoNodeDescriptor(),
		Agents:             slices.Clone(d.agents),
		Chats:              slices.Clone(d.chats),
		Conversations:      convs,
		Cursor:             d.seq,
		SyncCursor:         &model.SyncCursor{Epoch: d.epoch, Sequence: d.seq},
	}
	if withProgress {
		activeRecs := []p.Record{}
		liveRuns := []model.Run{}
		pendingReqs := []model.Request{}
		pendingByRun := map[string]int{}
		for _, req := range d.requests {
			if req.Status == "pending" {
				pendingReqs = append(pendingReqs, req)
				pendingByRun[req.RunID]++
			}
		}
		for _, r := range d.runs {
			if r.Superseded {
				continue
			}
			if r.Status == "running" || r.Status == "waiting_user" || r.Status == "queued" || r.Status == "paused" || pendingByRun[r.ID] > 0 {
				liveRuns = append(liveRuns, r)
				activeRecs = append(activeRecs, p.Record{
					Kind:         "run",
					ID:           r.ID,
					AgentID:      r.AgentID,
					ChatID:       r.ChatID,
					SessionID:    r.SessionID,
					Status:       r.Status,
					PendingCount: pendingByRun[r.ID],
					Sequence:     r.Sequence,
					CreatedAt:    r.CreatedAt,
					StartedAt:    r.StartedAt,
				})
			}
		}
		ov.ActiveRuns = p.SlicePtr(activeRecs)
		ov.Runs = p.SlicePtr(liveRuns)
		ov.Requests = p.SlicePtr(pendingReqs)
	}
	ov.TagResources()
	return ov
}

func runPreviewText(r model.Run) string {
	for i := len(r.Items) - 1; i >= 0; i-- {
		it := r.Items[i]
		if it.Kind == "text" && strings.TrimSpace(it.Text) != "" {
			line := strings.TrimSpace(strings.Split(it.Text, "\n")[0])
			line = strings.TrimLeft(line, "#-* >")
			return strings.TrimSpace(line)
		}
	}
	return strings.TrimSpace(r.Input)
}

func projectLazyRun(r model.Run, lazy bool) model.Run {
	if !lazy || len(r.Items) == 0 {
		r.Items = slices.Clone(r.Items)
		return r
	}
	visible := make([]model.Item, 0, len(r.Items))
	hidden := 0
	for _, it := range r.Items {
		if it.Kind == "text" || it.Kind == "user" {
			visible = append(visible, it)
		} else {
			hidden++
		}
	}
	r.Items = visible
	r.StepCount = hidden
	return r
}

func (d *demoState) buildChatViewLocked(chatID string, lazy bool) (any, error) {
	var chat model.Chat
	found := false
	for _, ch := range d.chats {
		if ch.ID == chatID {
			chat = ch
			found = true
			break
		}
	}
	if !found {
		return nil, &p.HTTPError{Status: 404, Message: "chat not found"}
	}
	sessions := []model.Session{}
	sessionByID := map[string]model.Session{}
	for _, s := range d.sessions {
		if s.ChatID == chatID {
			sessions = append(sessions, s)
			sessionByID[s.ID] = s
		}
	}
	runs := []model.Run{}
	entries := []model.TimelineEntry{}
	topicSeen := map[string]bool{}
	topicReplyCounts := map[string]int{}
	topicPreviews := map[string][]model.Run{}
	windowIDs := []string{}
	var windowMin int64

	for _, r := range d.runs {
		if r.ChatID != chatID || r.Superseded {
			continue
		}
		s := sessionByID[r.SessionID]
		if s.Kind == "topic" {
			topicReplyCounts[s.ID]++
		}
	}
	for _, r := range d.runs {
		if r.ChatID != chatID || r.Superseded {
			continue
		}
		s := sessionByID[r.SessionID]
		projected := projectLazyRun(r, lazy)
		if s.Kind == "topic" {
			topicPreviews[s.ID] = append(topicPreviews[s.ID], projected)
			if topicSeen[s.ID] {
				continue
			}
			topicSeen[s.ID] = true
			entries = append(entries, model.TimelineEntry{
				SessionID:  s.ID,
				RunID:      r.ID,
				Kind:       "topic",
				Sequence:   r.Sequence,
				ReplyCount: max(0, topicReplyCounts[s.ID]-1),
			})
		} else {
			entries = append(entries, model.TimelineEntry{
				SessionID: s.ID,
				RunID:     r.ID,
				Kind:      "main",
				Sequence:  r.Sequence,
			})
		}
		runs = append(runs, projected)
		windowIDs = append(windowIDs, r.ID)
		if r.Sequence > 0 && (windowMin == 0 || r.Sequence < windowMin) {
			windowMin = r.Sequence
		}
	}
	reqs := []model.Request{}
	for _, q := range d.requests {
		if q.ChatID == chatID {
			reqs = append(reqs, q)
		}
	}
	view := model.ChatView{
		Chat:          chat,
		Sessions:      sessions,
		Entries:       entries,
		Runs:          runs,
		TopicPreviews: topicPreviews,
		Requests:      reqs,
		Cursor:        d.seq,
		SyncCursor:    &model.SyncCursor{Epoch: d.epoch, Sequence: d.seq},
		HasMore:       false,
	}
	return struct {
		model.ChatView
		QueuedRuns        []model.Run            `json:"queuedRuns,omitempty"`
		Delegations       *model.ChatDelegations `json:"delegations,omitempty"`
		WindowRunIDs      []string               `json:"windowRunIds,omitempty"`
		WindowMinSequence int64                  `json:"windowMinSequence,omitempty"`
	}{
		ChatView:          view,
		QueuedRuns:        []model.Run{},
		WindowRunIDs:      windowIDs,
		WindowMinSequence: windowMin,
	}, nil
}

func (d *demoState) buildSessionRunsLocked(sessionID string, lazy bool) (any, error) {
	var sess *model.Session
	for i := range d.sessions {
		if d.sessions[i].ID == sessionID {
			cp := d.sessions[i]
			sess = &cp
			break
		}
	}
	if sess == nil {
		return nil, &p.HTTPError{Status: 404, Message: "session not found"}
	}
	if sess.Kind == "main" && strings.TrimSpace(sess.Title) == "" {
		for _, ch := range d.chats {
			if ch.ID == sess.ChatID {
				sess.Title = ch.Title
				break
			}
		}
	}
	runs := []model.Run{}
	windowIDs := []string{}
	var windowMin int64
	for _, r := range d.runs {
		if r.SessionID != sessionID || r.Superseded {
			continue
		}
		runs = append(runs, projectLazyRun(r, lazy))
		windowIDs = append(windowIDs, r.ID)
		if r.Sequence > 0 && (windowMin == 0 || r.Sequence < windowMin) {
			windowMin = r.Sequence
		}
	}
	reqs := []model.Request{}
	for _, q := range d.requests {
		if q.SessionID == sessionID {
			reqs = append(reqs, q)
		}
	}
	page := model.SessionRuns{
		Runs:       runs,
		Requests:   reqs,
		Cursor:     d.seq,
		SyncCursor: &model.SyncCursor{Epoch: d.epoch, Sequence: d.seq},
	}
	return struct {
		model.SessionRuns
		Session           *model.Session         `json:"session,omitempty"`
		QueuedRuns        []model.Run            `json:"queuedRuns,omitempty"`
		Delegations       *model.ChatDelegations `json:"delegations,omitempty"`
		WindowRunIDs      []string               `json:"windowRunIds,omitempty"`
		WindowMinSequence int64                  `json:"windowMinSequence,omitempty"`
	}{
		SessionRuns:       page,
		Session:           sess,
		QueuedRuns:        []model.Run{},
		WindowRunIDs:      windowIDs,
		WindowMinSequence: windowMin,
	}, nil
}

func (d *demoState) buildAgentTopicsLocked(agentID string, includeMain, lazy bool) model.AgentTopicsView {
	chats := []model.Chat{}
	chatSet := map[string]bool{}
	sessions := []model.Session{}
	entries := []model.TimelineEntry{}
	runs := []model.Run{}
	topicPreviews := map[string][]model.Run{}
	reqs := []model.Request{}
	sessSet := map[string]bool{}

	for _, s := range d.sessions {
		if s.AgentID != agentID {
			continue
		}
		if s.Kind != "topic" && !includeMain {
			continue
		}
		var sessRuns []model.Run
		for _, r := range d.runs {
			if r.SessionID == s.ID && !r.Superseded {
				sessRuns = append(sessRuns, projectLazyRun(r, lazy))
			}
		}
		if len(sessRuns) == 0 {
			continue
		}
		if !chatSet[s.ChatID] {
			chatSet[s.ChatID] = true
			for _, ch := range d.chats {
				if ch.ID == s.ChatID {
					chats = append(chats, ch)
					if s.Kind == "main" && strings.TrimSpace(s.Title) == "" {
						s.Title = ch.Title
					}
					break
				}
			}
		} else if s.Kind == "main" && strings.TrimSpace(s.Title) == "" {
			for _, ch := range d.chats {
				if ch.ID == s.ChatID {
					s.Title = ch.Title
					break
				}
			}
		}
		sessions = append(sessions, s)
		sessSet[s.ID] = true
		first := sessRuns[0]
		runs = append(runs, first)
		topicPreviews[s.ID] = sessRuns
		entries = append(entries, model.TimelineEntry{
			SessionID:  s.ID,
			RunID:      first.ID,
			Kind:       s.Kind,
			Sequence:   first.Sequence,
			ReplyCount: max(0, len(sessRuns)-1),
		})
	}
	for _, q := range d.requests {
		if sessSet[q.SessionID] {
			reqs = append(reqs, q)
		}
	}
	return model.AgentTopicsView{
		AgentID:       agentID,
		Chats:         chats,
		Sessions:      sessions,
		Entries:       entries,
		Runs:          runs,
		TopicPreviews: topicPreviews,
		Requests:      reqs,
		Cursor:        d.seq,
		SyncCursor:    &model.SyncCursor{Epoch: d.epoch, Sequence: d.seq},
		HasMore:       false,
	}
}

func demoProviders() []p.ProviderCatalog {
	caps := &p.ProviderCapabilities{Steering: true, Images: true, Files: true, MCP: true, Skills: true, Resume: true}
	perms := []p.PermissionOption{
		{ID: "auto", Name: "Auto", Description: "Ask before risky actions", Mode: "auto"},
		{ID: "ask", Name: "Ask", Description: "Always ask for confirmation", Mode: "ask"},
		{ID: "full_access", Name: "Full Access", Description: "Run tools without prompting", Mode: "full_access"},
	}
	return []p.ProviderCatalog{
		{
			ID:                "codex",
			Name:              "Codex",
			Type:              "codex",
			Capabilities:      caps,
			Permissions:       perms,
			DefaultPermission: "auto",
			Models: []p.ModelOption{
				{ID: "gpt-5.4", Name: "GPT-5.4", Efforts: []string{"low", "medium", "high"}, DefaultEffort: "high", Speeds: []string{"fast"}},
				{ID: "gpt-5.4-mini", Name: "GPT-5.4 Mini", Efforts: []string{"low", "medium", "high"}, DefaultEffort: "medium", Fast: true},
			},
		},
		{
			ID:                "claude",
			Name:              "Claude Code",
			Type:              "claude",
			Capabilities:      caps,
			Permissions:       perms,
			DefaultPermission: "auto",
			Models: []p.ModelOption{
				{ID: "claude-sonnet-4-6", Name: "Claude Sonnet 4.6", Efforts: []string{"low", "medium", "high"}, DefaultEffort: "medium"},
				{ID: "claude-opus-4-6", Name: "Claude Opus 4.6", Efforts: []string{"medium", "high"}, DefaultEffort: "high"},
			},
		},
		{
			ID:                "gemini",
			Name:              "Gemini CLI",
			Type:              "gemini",
			Capabilities:      caps,
			Permissions:       perms,
			DefaultPermission: "auto",
			Models: []p.ModelOption{
				{ID: "gemini-2.5-pro", Name: "Gemini 2.5 Pro", Efforts: []string{"low", "medium", "high"}, DefaultEffort: "medium"},
				{ID: "gemini-2.5-flash", Name: "Gemini 2.5 Flash", Fast: true},
			},
		},
	}
}

func demoUsageOverview() map[string]any {
	now := time.Now().UTC()
	return map[string]any{
		"subscriptions": []map[string]any{
			{
				"providerId": "codex",
				"name":       "Codex",
				"type":       "codex",
				"sampledAt":  now.Format(time.RFC3339),
				"windows": []model.UsageWindow{
					{ID: "5h", Group: "codex", Minutes: 300, UsedPercent: 24, ResetsAt: now.Add(3*time.Hour + 20*time.Minute).Format(time.RFC3339)},
					{ID: "7d", Group: "codex", Minutes: 10080, UsedPercent: 38, ResetsAt: now.Add(4 * 24 * time.Hour).Format(time.RFC3339)},
				},
			},
			{
				"providerId": "claude",
				"name":       "Claude Code",
				"type":       "claude",
				"sampledAt":  now.Format(time.RFC3339),
				"windows": []model.UsageWindow{
					{ID: "5h", Group: "claude", Minutes: 300, UsedPercent: 16, ResetsAt: now.Add(2*time.Hour + 45*time.Minute).Format(time.RFC3339)},
					{ID: "7d", Group: "claude", Minutes: 10080, UsedPercent: 29, ResetsAt: now.Add(5 * 24 * time.Hour).Format(time.RFC3339)},
				},
			},
		},
		"local": model.LocalStatsQuickSummary{
			Today: model.LocalStatsQuickPeriod{
				Tokens:       148200,
				CostUsd:      0.42,
				CacheHitRate: 0.74,
				Sessions:     4,
				Runs:         12,
			},
			Last7d: model.LocalStatsQuickPeriod{
				Tokens:       1124800,
				CostUsd:      3.18,
				CacheHitRate: 0.71,
				Sessions:     19,
				Runs:         68,
			},
			ReadAt: now.Format(time.RFC3339),
		},
		"fetchedAt": now.Format(time.RFC3339),
	}
}

func (d *demoState) buildWorksSnapshotLocked() model.WorksSnapshot {
	summaries := make([]model.TaskNoteSummary, 0, len(d.notes))
	nowSec := time.Now().Unix()
	for i, n := range d.notes {
		total, done := countMarkdownCheckboxes(n.Markdown)
		var stats *model.NoteTaskStats
		if total > 0 {
			stats = &model.NoteTaskStats{Total: total, Done: done}
		}
		summaries = append(summaries, model.TaskNoteSummary{
			ID:        n.ID,
			Title:     n.Title,
			Project:   n.Project,
			Version:   n.Version,
			UpdatedAt: nowSec - int64(i*1800),
			State:     n.State,
			Directory: n.Directory,
			TaskStats: stats,
		})
	}
	nowISO := time.Now().UTC().Format(time.RFC3339)
	return model.WorksSnapshot{
		Projects: []model.Project{{
			ID:        "proj-lever",
			Name:      "lever-app (Demo)",
			Scope:     model.Scope{Roots: []model.Root{{ID: demoRootID, Path: demoRootPath}}, PrimaryRootID: demoRootID},
			CreatedAt: nowISO,
			UpdatedAt: nowISO,
		}},
		Issues:           slices.Clone(d.issues),
		Notes:            summaries,
		Views:            slices.Clone(d.views),
		Sources:          slices.Clone(d.sources),
		ReminderSettings: d.reminders,
		BookmarkNoteID:   d.bookmarkNote,
		DraftNoteID:      d.draftNote,
		Organization:     d.worksOrg,
	}
}

func countMarkdownCheckboxes(md string) (total, done int) {
	for _, line := range strings.Split(md, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "- [ ] ") || strings.HasPrefix(trimmed, "* [ ] ") {
			total++
		} else if strings.HasPrefix(trimmed, "- [x] ") || strings.HasPrefix(trimmed, "- [X] ") ||
			strings.HasPrefix(trimmed, "* [x] ") || strings.HasPrefix(trimmed, "* [X] ") {
			total++
			done++
		}
	}
	return total, done
}

func containsCJK(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Han, r) {
			return true
		}
	}
	return false
}

func demoAutoReplyText(agentName, prompt string) string {
	trimmed := strings.TrimSpace(prompt)
	if containsCJK(trimmed) {
		return fmt.Sprintf("已在演示模式收到你的指令：「%s」\n\n"+
			"- **当前 Agent**：%s（本地离线演示环境）\n"+
			"- **可继续体验**：你可以切换模型、打开右上角工作区查看文件与 Diff，或在底部「工作」「自动化」标签页新建任务、编辑笔记与触发自动化。\n"+
			"- **连接真实电脑**：在「我 → 登录 Lever Cloud」跨网连接名下电脑，或退出演示模式后扫描电脑端 Lever 二维码开始真实协作。", trimmed, agentName)
	}
	return fmt.Sprintf("Received your message in Demo Mode: \"%s\"\n\n"+
		"- **Active Agent**: %s (Offline Demo Workspace)\n"+
		"- **What you can explore**: Approve pending requests, browse workspace files & diffs from the top-right folder button, edit tasks/notes in **Works**, or run a plan in **Automations**.\n"+
		"- **Connect a real computer**: Sign in to **Lever Cloud** in **Me**, or exit Demo Mode and scan your desktop Lever QR code anytime.", trimmed, agentName)
}

func (c *core) emitDemoEvents(nodeEvent map[string]any, chatID string, chatEvent map[string]any) {
	if nodeEvent != nil {
		if b, err := json.Marshal(nodeEvent); err == nil {
			c.emit("node_event", string(b))
		}
	}
	if chatID != "" && chatEvent != nil {
		env := map[string]any{
			"nodeId": demoNodeID,
			"chatId": chatID,
			"event":  chatEvent,
		}
		if b, err := json.Marshal(env); err == nil {
			c.emit("chat_event", string(b))
		}
	}
}

func (c *core) scheduleDemoRunCompletion(d *demoState, runID, agentName, replyText string) {
	stopCh := d.stopCh
	go func() {
		select {
		case <-stopCh:
			return
		case <-time.After(350 * time.Millisecond):
		}

		// Step 1: intermediate streaming update
		d.mu.Lock()
		var chatID, sessionID string
		var runningCopy *model.Run
		for i := range d.runs {
			if d.runs[i].ID == runID && d.runs[i].Status == "running" {
				d.runs[i].Items = append(d.runs[i].Items, model.Item{
					ID:     runID + "-r1",
					Kind:   "reasoning",
					Title:  "Analyzing request",
					Text:   "Preparing a response in the local demo workspace.",
					Status: "completed",
				})
				chatID = d.runs[i].ChatID
				sessionID = d.runs[i].SessionID
				cp := d.runs[i]
				runningCopy = &cp
				break
			}
		}
		seq := d.nextSeqLocked()
		d.mu.Unlock()

		if runningCopy != nil {
			c.emitDemoEvents(
				map[string]any{"type": "run-updated", "epoch": d.epoch, "nodeId": demoNodeID, "chatId": chatID, "sessionId": sessionID, "runId": runID, "runStatus": "running", "sequence": seq},
				chatID,
				map[string]any{"type": "run-updated", "epoch": d.epoch, "chatId": chatID, "sessionId": sessionID, "runId": runID, "sequence": seq, "run": runningCopy},
			)
		}

		select {
		case <-stopCh:
			return
		case <-time.After(550 * time.Millisecond):
		}

		// Step 2: complete with final answer
		nowISO := time.Now().UTC().Format(time.RFC3339)
		d.mu.Lock()
		var doneCopy *model.Run
		for i := range d.runs {
			if d.runs[i].ID == runID && d.runs[i].Status == "running" {
				seq = d.nextSeqLocked()
				d.runs[i].Status = "completed"
				d.runs[i].FinishedAt = nowISO
				d.runs[i].UnreadSequence = seq
				d.runs[i].Items = append(d.runs[i].Items, model.Item{
					ID:     runID + "-final",
					Kind:   "text",
					Phase:  model.ItemPhaseFinal,
					Status: "completed",
					Text:   replyText,
				})
				chatID = d.runs[i].ChatID
				sessionID = d.runs[i].SessionID
				cp := d.runs[i]
				doneCopy = &cp
				break
			}
		}
		d.mu.Unlock()

		if doneCopy != nil {
			c.emitDemoEvents(
				map[string]any{"type": "run-completed", "epoch": d.epoch, "nodeId": demoNodeID, "chatId": chatID, "sessionId": sessionID, "runId": runID, "runStatus": "completed", "sequence": seq},
				chatID,
				map[string]any{"type": "run-completed", "epoch": d.epoch, "chatId": chatID, "sessionId": sessionID, "runId": runID, "sequence": seq, "run": doneCopy},
			)
		}
	}()
}

func (c *core) demoRequest(method, rawPath, body string) (json.RawMessage, string, error) {
	d := c.ensureDemo()
	u, err := url.ParseRequestURI(rawPath)
	if err != nil {
		return nil, "", errors.New("invalid path")
	}
	reqPath := u.Path
	q := u.Query()
	spacePrefix := "/api/spaces/" + demoSpaceID

	marshal := func(v any) (json.RawMessage, string, error) {
		b, err := json.Marshal(v)
		return b, "", err
	}

	// Native & space-level endpoints
	switch {
	case method == http.MethodGet && reqPath == "/api/me":
		return marshal(map[string]any{
			"hub":      p.Identity{ID: demoNodeID},
			"userId":   demoUserID,
			"spaces":   []p.Space{{ID: demoSpaceID, Kind: "personal", Name: "Demo Workspace"}},
			"deviceId": demoMobileID,
			"origin":   "",
		})
	case method == http.MethodGet && reqPath == spacePrefix+"/devices":
		nowSec := time.Now().Unix()
		node := demoNodeDescriptor()
		hostDev := p.Device{
			Node:          &node,
			Identity:      p.Identity{ID: demoNodeID},
			SpaceID:       demoSpaceID,
			Name:          demoHostName,
			Role:          p.Workstation,
			Platform:      "darwin",
			Online:        true,
			DesktopActive: true,
			LastSeen:      nowSec,
		}
		selfDev := p.Device{
			Identity: p.Identity{ID: demoMobileID},
			SpaceID:  demoSpaceID,
			Name:     c.clientDefaultName(),
			Role:     p.Controller,
			Platform: c.clientPlatform(),
			Online:   true,
			LastSeen: nowSec,
		}
		return marshal([]p.Device{hostDev, selfDev})
	case method == http.MethodGet && reqPath == spacePrefix+"/read":
		d.mu.Lock()
		cp := map[string]int64{}
		for k, v := range d.readSeq {
			cp[k] = v
		}
		d.mu.Unlock()
		return marshal(map[string]map[string]int64{demoNodeID: cp})
	case method == http.MethodPost && reqPath == spacePrefix+"/read":
		var in p.ReadSync
		_ = json.Unmarshal([]byte(body), &in)
		d.mu.Lock()
		for _, item := range in.Items {
			if item.Sequence > d.readSeq[item.SessionID] {
				d.readSeq[item.SessionID] = item.Sequence
			}
		}
		d.mu.Unlock()
		return json.RawMessage("true"), "", nil
	case method == http.MethodGet && reqPath == spacePrefix+"/cleared":
		d.mu.Lock()
		cp := map[string]int64{}
		for k, v := range d.clearedSeq {
			cp[k] = v
		}
		d.mu.Unlock()
		return marshal(map[string]map[string]int64{demoNodeID: cp})
	case method == http.MethodPost && reqPath == spacePrefix+"/cleared":
		var in p.ClearSync
		_ = json.Unmarshal([]byte(body), &in)
		d.mu.Lock()
		for _, item := range in.Items {
			if item.Sequence > d.clearedSeq[item.SessionID] {
				d.clearedSeq[item.SessionID] = item.Sequence
			}
		}
		d.mu.Unlock()
		return json.RawMessage("true"), "", nil
	case method == http.MethodGet && reqPath == spacePrefix+"/tasks":
		return json.RawMessage("[]"), "", nil
	case strings.HasPrefix(reqPath, spacePrefix+"/outbox/"):
		if method == http.MethodGet {
			return json.RawMessage("[]"), "", nil
		}
		return json.RawMessage("true"), "", nil
	case method == http.MethodGet && reqPath == spacePrefix+"/composer-meta/"+demoNodeID:
		d.mu.Lock()
		st := cloneStringSliceMap(d.starred)
		d.mu.Unlock()
		return marshal(p.ComposerMeta{
			Providers:     demoProviders(),
			StarredModels: st,
			Skills:        demoSkillsRefs(),
		})
	case method == http.MethodPut && reqPath == spacePrefix+"/starred-models/"+demoNodeID:
		var m map[string][]string
		if err := json.Unmarshal([]byte(body), &m); err != nil {
			return nil, "", err
		}
		d.mu.Lock()
		d.starred = cloneStringSliceMap(m)
		d.mu.Unlock()
		return marshal(m)
	case method == http.MethodGet && reqPath == "/native/direct-peers":
		return json.RawMessage("[]"), "", nil
	case method == http.MethodDelete && strings.HasPrefix(reqPath, "/native/direct-peers/"):
		return json.RawMessage("true"), "", c.exitDemoMode()
	case method == http.MethodGet && reqPath == "/native/push/targets":
		return marshal(map[string]any{"cloud": false, "directHostIds": []string{}})
	case method == http.MethodGet && (reqPath == "/native/push" || reqPath == spacePrefix+"/push"):
		d.mu.Lock()
		ps := d.pushSettings
		d.mu.Unlock()
		return marshal(ps)
	case method == http.MethodPatch && (reqPath == "/native/push" || reqPath == spacePrefix+"/push"):
		var in p.PushPreferences
		_ = json.Unmarshal([]byte(body), &in)
		d.mu.Lock()
		if in.SilenceWhenDesktopActive != nil {
			d.pushSettings.SilenceWhenDesktopActive = *in.SilenceWhenDesktopActive
		}
		if in.NotifyRequests != nil {
			d.pushSettings.NotifyRequests = *in.NotifyRequests
		}
		if in.NotifyResults != nil {
			d.pushSettings.NotifyResults = *in.NotifyResults
		}
		if in.NotifyFailures != nil {
			d.pushSettings.NotifyFailures = *in.NotifyFailures
		}
		if in.LiveActivityMode != nil {
			d.pushSettings.LiveActivityMode = *in.LiveActivityMode
		}
		if in.LiveActivitySilence != nil {
			d.pushSettings.LiveActivitySilence = *in.LiveActivitySilence
		}
		ps := d.pushSettings
		d.mu.Unlock()
		return marshal(ps)
	case method == http.MethodPost && reqPath == spacePrefix+"/attachments/"+demoNodeID:
		return c.demoUploadAttachment(d, "", body)
	case method == http.MethodGet && strings.HasPrefix(reqPath, spacePrefix+"/runs/"+demoNodeID+"/") && strings.HasSuffix(reqPath, "/steps"):
		runID := strings.TrimSuffix(strings.TrimPrefix(reqPath, spacePrefix+"/runs/"+demoNodeID+"/"), "/steps")
		d.mu.Lock()
		defer d.mu.Unlock()
		for _, r := range d.runs {
			if r.ID == runID {
				return marshal(r.Items)
			}
		}
		return json.RawMessage("[]"), "", nil
	case (method == http.MethodPut || method == http.MethodPost) && (reqPath == "/native/push" || reqPath == "/native/push/test" || reqPath == spacePrefix+"/push" || reqPath == spacePrefix+"/push/test"):
		return nil, "", errors.New(c.tr("演示模式暂不支持系统远程推送，登录 Lever Cloud 或配对真实电脑后可用", "Remote push notifications are unavailable in Demo Mode. Sign in to Lever Cloud or pair a real computer to enable them"))
	case strings.HasPrefix(reqPath, "/native/push/live-activity") || strings.HasPrefix(reqPath, spacePrefix+"/push/live-activity"):
		return json.RawMessage("true"), "", nil
	case method == http.MethodPost && reqPath == "/native/terminal/close":
		return json.RawMessage("true"), "", nil
	case method == http.MethodPost && reqPath == "/native/terminal":
		return nil, "", errors.New(c.tr("演示模式暂不支持远程终端，配对真实电脑后可用", "Remote terminal is unavailable in Demo Mode. Pair a real computer to use it"))
	case reqPath == "/native/ports/forward" && method == http.MethodGet:
		return json.RawMessage("[]"), "", nil
	case strings.HasPrefix(reqPath, "/native/ports/forward"):
		return nil, "", errors.New(c.tr("演示模式暂不支持端口转发，配对真实电脑后可用", "Port forwarding is unavailable in Demo Mode. Pair a real computer to use it"))
	case method == http.MethodPost && (reqPath == "/native/attachments/upload" || reqPath == "/native/attachments/download"):
		return nil, "", errors.New(c.tr("演示模式暂不支持大文件传输，配对真实电脑后可用", "Large file transfers are unavailable in Demo Mode. Pair a real computer to use them"))
	}

	// Normalize node-scoped peer paths:
	// - /api/spaces/demo-space/nodes/demo-macbook/<sub...>
	// - /api/nodes/demo-macbook/<sub...>
	sub, ok := extractDemoNodeSubPath(reqPath)
	if !ok {
		return nil, "", &p.HTTPError{Status: 404, Message: c.tr("演示模式暂不支持该操作，连接真实电脑后可用", "This action is unavailable in Demo Mode. Connect a real computer to use it.")}
	}
	return c.demoNodeRequest(d, method, sub, q, body)
}

func extractDemoNodeSubPath(reqPath string) (string, bool) {
	for _, prefix := range []string{
		"/api/spaces/" + demoSpaceID + "/nodes/" + demoNodeID,
		"/api/nodes/" + demoNodeID,
	} {
		if reqPath == prefix {
			return "/", true
		}
		if strings.HasPrefix(reqPath, prefix+"/") {
			return strings.TrimPrefix(reqPath, prefix), true
		}
	}
	return "", false
}

func (c *core) demoNodeRequest(d *demoState, method, sub string, q url.Values, body string) (json.RawMessage, string, error) {
	marshal := func(v any) (json.RawMessage, string, error) {
		b, err := json.Marshal(v)
		return b, "", err
	}

	// Works & Automations routes
	if strings.HasPrefix(sub, "/tasks/") || sub == "/settings/task-reminders" || sub == "/settings/task-dispatch" {
		return c.demoWorksRequest(d, method, sub, q, body)
	}

	switch {
	case method == http.MethodGet && sub == "/health":
		return json.RawMessage("true"), "", nil

	case method == http.MethodGet && sub == "/overview":
		d.mu.Lock()
		ov := d.buildOverviewLocked(q.Get("progress") == "1" || q.Get("progress") == "true")
		d.mu.Unlock()
		return marshal(ov)

	case method == http.MethodGet && sub == "/usage/overview":
		return marshal(demoUsageOverview())

	case method == http.MethodGet && sub == "/settings/delegation":
		d.mu.Lock()
		v := d.delegation
		d.mu.Unlock()
		return marshal(v)

	case method == http.MethodPut && sub == "/settings/delegation":
		var in model.DelegationSettings
		if err := json.Unmarshal([]byte(body), &in); err != nil {
			return nil, "", err
		}
		d.mu.Lock()
		d.delegation = in
		d.mu.Unlock()
		return marshal(in)

	case method == http.MethodGet && sub == "/settings/permissions":
		d.mu.Lock()
		v := d.permission
		d.mu.Unlock()
		return marshal(v)

	case method == http.MethodPut && sub == "/settings/permissions":
		var in model.PermissionSettings
		if err := json.Unmarshal([]byte(body), &in); err != nil {
			return nil, "", err
		}
		if !in.DefaultMode.Valid() {
			in.DefaultMode = model.DefaultPermissionAuto
		}
		d.mu.Lock()
		d.permission = in
		d.mu.Unlock()
		return marshal(in)

	case method == http.MethodPut && sub == "/settings/starred-models":
		var m map[string][]string
		if err := json.Unmarshal([]byte(body), &m); err != nil {
			return nil, "", err
		}
		d.mu.Lock()
		d.starred = cloneStringSliceMap(m)
		d.mu.Unlock()
		return marshal(m)

	case method == http.MethodGet && (sub == "/delegation-targets" || sub == "/delegation/remote-targets"):
		return json.RawMessage("[]"), "", nil

	case method == http.MethodGet && sub == "/providers":
		return marshal(demoProviderInfos())

	case method == http.MethodGet && strings.HasPrefix(sub, "/providers/") && strings.HasSuffix(sub, "/models"):
		pid := strings.TrimSuffix(strings.TrimPrefix(sub, "/providers/"), "/models")
		for _, pc := range demoProviders() {
			if pc.ID == pid {
				return marshal(pc.Models)
			}
		}
		return json.RawMessage("[]"), "", nil

	case method == http.MethodGet && sub == "/projects":
		nowISO := time.Now().UTC().Format(time.RFC3339)
		return marshal([]model.Project{{
			ID:        "proj-lever",
			Name:      "lever-app (Demo)",
			Scope:     model.Scope{Roots: []model.Root{{ID: demoRootID, Path: demoRootPath}}, PrimaryRootID: demoRootID},
			CreatedAt: nowISO,
			UpdatedAt: nowISO,
		}})

	case method == http.MethodPost && sub == "/projects":
		var in struct {
			Name          string       `json:"name"`
			Roots         []model.Root `json:"roots"`
			PrimaryRootID string       `json:"primaryRootId"`
		}
		if err := json.Unmarshal([]byte(body), &in); err != nil {
			return nil, "", err
		}
		nowISO := time.Now().UTC().Format(time.RFC3339)
		roots := in.Roots
		if len(roots) == 0 {
			roots = []model.Root{{ID: demoRootID, Path: demoRootPath}}
		}
		primary := in.PrimaryRootID
		if primary == "" {
			primary = roots[0].ID
		}
		return marshal(model.Project{
			ID:        fmt.Sprintf("proj-demo-%d", time.Now().UnixMilli()),
			Name:      strings.TrimSpace(in.Name),
			Scope:     model.Scope{Roots: roots, PrimaryRootID: primary},
			CreatedAt: nowISO,
			UpdatedAt: nowISO,
		})

	case method == http.MethodGet && sub == "/skills":
		return marshal(demoSkillsList())

	case method == http.MethodGet && sub == "/mcp-servers":
		return json.RawMessage("[]"), "", nil

	case method == http.MethodGet && sub == "/fs/browse":
		return marshal(map[string]any{
			"path": demoRootPath,
			"entries": []map[string]any{
				{"name": "Sources", "path": demoRootPath + "/Sources", "directory": true},
				{"name": "Tests", "path": demoRootPath + "/Tests", "directory": true},
			},
		})

	case method == http.MethodGet && sub == "/agents/archived":
		d.mu.Lock()
		list := slices.Clone(d.archived)
		d.mu.Unlock()
		return marshal(list)

	case method == http.MethodPost && sub == "/agents":
		return c.demoSaveAgent(d, "", body)

	case (method == http.MethodPut || method == http.MethodPatch) && strings.HasPrefix(sub, "/agents/") && !strings.Contains(strings.TrimPrefix(sub, "/agents/"), "/"):
		agentID := strings.TrimPrefix(sub, "/agents/")
		return c.demoSaveAgent(d, agentID, body)

	case method == http.MethodGet && strings.HasPrefix(sub, "/agents/") && strings.HasSuffix(sub, "/composer"):
		d.mu.Lock()
		st := cloneStringSliceMap(d.starred)
		d.mu.Unlock()
		return marshal(p.ComposerMeta{
			Providers:     demoProviders(),
			StarredModels: st,
			Skills:        demoSkillsRefs(),
		})

	case method == http.MethodPut && strings.HasPrefix(sub, "/agents/") && strings.HasSuffix(sub, "/selection"):
		agentID := strings.TrimSuffix(strings.TrimPrefix(sub, "/agents/"), "/selection")
		var sel model.Selection
		if err := json.Unmarshal([]byte(body), &sel); err != nil {
			return nil, "", err
		}
		d.mu.Lock()
		defer d.mu.Unlock()
		for i := range d.agents {
			if d.agents[i].ID == agentID {
				if sel.Provider != "" {
					d.agents[i].Profile.Provider = sel.Provider
				}
				if sel.Model != "" {
					d.agents[i].Profile.Model = sel.Model
				}
				d.agents[i].Profile.Effort = sel.Effort
				d.agents[i].Profile.Fast = sel.Fast
				d.agents[i].Profile.Speed = sel.Speed
				if sel.Permission != "" {
					d.agents[i].Profile.Permission = model.AgentPermissionPolicy(sel.Permission)
				}
				d.agents[i].UpdatedAt = time.Now().UTC().Format(time.RFC3339)
				return marshal(d.agents[i])
			}
		}
		return nil, "", &p.HTTPError{Status: 404, Message: "agent not found"}

	case method == http.MethodGet && strings.HasPrefix(sub, "/agents/") && strings.HasSuffix(sub, "/topics"):
		agentID := strings.TrimSuffix(strings.TrimPrefix(sub, "/agents/"), "/topics")
		lazy := q.Get("steps") == "lazy" || q.Get("steps") == "collapsed"
		includeMain := q.Get("includeMain") == "1"
		d.mu.Lock()
		page := d.buildAgentTopicsLocked(agentID, includeMain, lazy)
		d.mu.Unlock()
		return marshal(page)

	case strings.HasPrefix(sub, "/agents/") && strings.HasSuffix(sub, "/memory"):
		agentID := strings.TrimSuffix(strings.TrimPrefix(sub, "/agents/"), "/memory")
		if method == http.MethodGet {
			d.mu.Lock()
			content := d.agentMemory[agentID]
			d.mu.Unlock()
			return marshal(model.AgentMemory{
				Content:  content,
				Bytes:    len(content),
				MaxBytes: model.MaxAgentMemoryBytes,
			})
		}
		if method == http.MethodPut {
			var in model.AgentMemoryUpdate
			if err := json.Unmarshal([]byte(body), &in); err != nil {
				return nil, "", err
			}
			d.mu.Lock()
			d.agentMemory[agentID] = in.Content
			d.mu.Unlock()
			return marshal(model.AgentMemory{
				Content:  in.Content,
				Bytes:    len(in.Content),
				MaxBytes: model.MaxAgentMemoryBytes,
			})
		}

	case method == http.MethodGet && strings.HasPrefix(sub, "/agents/") && strings.HasSuffix(sub, "/terminals"):
		return json.RawMessage("[]"), "", nil

	case method == http.MethodGet && strings.HasPrefix(sub, "/agents/") && strings.Contains(sub, "/terminals/") && strings.HasSuffix(sub, "/snapshot"):
		return nil, "", &p.HTTPError{Status: 404, Message: "Terminal session not found"}

	case method == http.MethodPost && sub == "/avatars":
		return c.demoUploadAvatar(d, body)

	case method == http.MethodPost && strings.HasPrefix(sub, "/chats/") && strings.HasSuffix(sub, "/attachments"):
		chatID := strings.TrimSuffix(strings.TrimPrefix(sub, "/chats/"), "/attachments")
		return c.demoUploadAttachment(d, chatID, body)

	case method == http.MethodPost && strings.HasPrefix(sub, "/agents/") && strings.HasSuffix(sub, "/attachments"):
		return c.demoUploadAttachment(d, "", body)

	case method == http.MethodDelete && strings.HasPrefix(sub, "/attachments/"):
		attID := strings.TrimPrefix(sub, "/attachments/")
		d.mu.Lock()
		delete(d.attachments, attID)
		d.mu.Unlock()
		return marshal(map[string]bool{"deleted": true})

	case method == http.MethodPost && strings.HasPrefix(sub, "/sessions/") && strings.HasSuffix(sub, "/fork"):
		sessionID := strings.TrimSuffix(strings.TrimPrefix(sub, "/sessions/"), "/fork")
		return c.demoForkSession(d, sessionID, body)

	case method == http.MethodGet && strings.HasPrefix(sub, "/sessions/") && strings.HasSuffix(sub, "/inherited-runs"):
		sessionID := strings.TrimSuffix(strings.TrimPrefix(sub, "/sessions/"), "/inherited-runs")
		return c.demoInheritedRuns(d, sessionID)

	case method == http.MethodPost && (strings.HasPrefix(sub, "/delegations/") || (strings.HasPrefix(sub, "/sessions/") && strings.HasSuffix(sub, "/delegations/stop"))):
		return marshal(map[string]bool{"ok": true})

	case method == http.MethodPost && strings.HasPrefix(sub, "/script/decisions/"):
		return marshal(map[string]bool{"ok": true})

	case sub == "/comparisons" || strings.HasPrefix(sub, "/comparisons/"):
		return nil, "", errors.New(c.tr("演示模式暂不支持多模型对比，连接真实电脑后可用", "Multi-model comparison is unavailable in Demo Mode. Connect a real computer to use it."))

	case method == http.MethodGet && sub == "/ports":
		return json.RawMessage("[]"), "", nil

	case method == http.MethodGet && strings.HasPrefix(sub, "/chats/") && strings.HasSuffix(sub, "/delegations"):
		return marshal(model.ChatDelegations{})

	case method == http.MethodGet && strings.HasPrefix(sub, "/chats/") && strings.HasSuffix(sub, "/topics/page"):
		chatID := strings.TrimSuffix(strings.TrimPrefix(sub, "/chats/"), "/topics/page")
		d.mu.Lock()
		topics := []model.TopicSummary{}
		for _, s := range d.sessions {
			if s.ChatID == chatID && s.Kind == "topic" {
				topics = append(topics, model.TopicSummary{ID: s.ID, Title: s.Title, CreatedAt: s.CreatedAt})
			}
		}
		d.mu.Unlock()
		return marshal(model.ChatTopicsPage{Topics: topics})

	case method == http.MethodGet && strings.HasPrefix(sub, "/chats/") && !strings.Contains(strings.TrimPrefix(sub, "/chats/"), "/"):
		chatID := strings.TrimPrefix(sub, "/chats/")
		lazy := q.Get("steps") == "lazy" || q.Get("steps") == "collapsed"
		d.mu.Lock()
		view, err := d.buildChatViewLocked(chatID, lazy)
		d.mu.Unlock()
		if err != nil {
			return nil, "", err
		}
		return marshal(view)

	case method == http.MethodPut && strings.HasPrefix(sub, "/chats/") && strings.HasSuffix(sub, "/title"):
		chatID := strings.TrimSuffix(strings.TrimPrefix(sub, "/chats/"), "/title")
		var in struct {
			Title   string `json:"title"`
			TopicID string `json:"topicId"`
		}
		_ = json.Unmarshal([]byte(body), &in)
		title := strings.TrimSpace(in.Title)
		if title == "" {
			return nil, "", &p.HTTPError{Status: 400, Message: "title is required"}
		}
		d.mu.Lock()
		if in.TopicID != "" {
			var renamedMain bool
			for i := range d.sessions {
				if d.sessions[i].ID == in.TopicID && d.sessions[i].ChatID == chatID {
					d.sessions[i].Title = title
					if d.sessions[i].Kind == "main" {
						renamedMain = true
					}
				}
			}
			if renamedMain {
				for i := range d.chats {
					if d.chats[i].ID == chatID {
						d.chats[i].Title = title
					}
				}
			}
		} else {
			for i := range d.chats {
				if d.chats[i].ID == chatID {
					d.chats[i].Title = title
				}
			}
			for i := range d.sessions {
				if d.sessions[i].ChatID == chatID && d.sessions[i].Kind == "main" {
					d.sessions[i].Title = title
				}
			}
		}
		d.mu.Unlock()
		return json.RawMessage("true"), "", nil

	case method == http.MethodGet && strings.HasPrefix(sub, "/sessions/") && strings.HasSuffix(sub, "/runs"):
		sessionID := strings.TrimSuffix(strings.TrimPrefix(sub, "/sessions/"), "/runs")
		lazy := q.Get("steps") == "lazy" || q.Get("steps") == "collapsed"
		d.mu.Lock()
		view, err := d.buildSessionRunsLocked(sessionID, lazy)
		d.mu.Unlock()
		if err != nil {
			return nil, "", err
		}
		return marshal(view)

	case (method == http.MethodPut || method == http.MethodDelete) && strings.HasPrefix(sub, "/sessions/") && strings.HasSuffix(sub, "/evidences"):
		sessionID := strings.TrimSuffix(strings.TrimPrefix(sub, "/sessions/"), "/evidences")
		d.mu.Lock()
		defer d.mu.Unlock()
		for i := range d.sessions {
			if d.sessions[i].ID == sessionID {
				if method == http.MethodPut {
					var ev model.SessionEvidence
					if err := json.Unmarshal([]byte(body), &ev); err == nil && ev.Key != "" {
						ev.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
						replaced := false
						for j := range d.sessions[i].Evidences {
							if d.sessions[i].Evidences[j].Key == ev.Key {
								d.sessions[i].Evidences[j] = ev
								replaced = true
								break
							}
						}
						if !replaced {
							d.sessions[i].Evidences = append(d.sessions[i].Evidences, ev)
						}
					}
				} else {
					key := q.Get("key")
					d.sessions[i].Evidences = slices.DeleteFunc(d.sessions[i].Evidences, func(e model.SessionEvidence) bool {
						return e.Key == key
					})
				}
				return marshal(d.sessions[i].Evidences)
			}
		}
		return json.RawMessage("[]"), "", nil

	case method == http.MethodGet && strings.HasPrefix(sub, "/runs/") && strings.HasSuffix(sub, "/requests"):
		runID := strings.TrimSuffix(strings.TrimPrefix(sub, "/runs/"), "/requests")
		d.mu.Lock()
		reqs := []model.Request{}
		for _, req := range d.requests {
			if req.RunID == runID {
				reqs = append(reqs, req)
			}
		}
		d.mu.Unlock()
		return marshal(reqs)

	case method == http.MethodGet && strings.HasPrefix(sub, "/runs/") && strings.Contains(sub, "/details/"):
		rest := strings.TrimPrefix(sub, "/runs/")
		runID, entryEnc, _ := strings.Cut(rest, "/details/")
		entryID, _ := url.PathUnescape(entryEnc)
		d.mu.Lock()
		defer d.mu.Unlock()
		for _, r := range d.runs {
			if r.ID == runID {
				for _, it := range r.Items {
					if it.ID == entryID {
						return marshal(it.Text)
					}
				}
			}
		}
		return nil, "", &p.HTTPError{Status: 404, Message: "detail not found"}

	case method == http.MethodGet && strings.HasPrefix(sub, "/runs/") && !strings.Contains(strings.TrimPrefix(sub, "/runs/"), "/"):
		runID := strings.TrimPrefix(sub, "/runs/")
		d.mu.Lock()
		defer d.mu.Unlock()
		for _, r := range d.runs {
			if r.ID == runID {
				return marshal(r)
			}
		}
		return nil, "", &p.HTTPError{Status: 404, Message: "run not found"}

	case method == http.MethodGet && strings.HasPrefix(sub, "/commands/"):
		cmdID := strings.TrimPrefix(sub, "/commands/")
		d.mu.Lock()
		rc, ok := d.receipts[cmdID]
		d.mu.Unlock()
		if !ok {
			return nil, "", &p.HTTPError{Status: 404, Message: "command not found"}
		}
		return marshal(rc)

	case method == http.MethodPost && sub == "/messages":
		return c.demoSendMessage(d, body)

	case method == http.MethodPost && strings.HasPrefix(sub, "/requests/") && strings.HasSuffix(sub, "/answer"):
		reqID := strings.TrimSuffix(strings.TrimPrefix(sub, "/requests/"), "/answer")
		return c.demoAnswerRequest(d, reqID, body)

	case method == http.MethodPost && strings.HasPrefix(sub, "/requests/") && strings.HasSuffix(sub, "/cancel-timeout"):
		var in struct {
			CommandID string `json:"commandId"`
		}
		_ = json.Unmarshal([]byte(body), &in)
		return marshal(p.Receipt{ID: in.CommandID, Status: "applied"})

	case method == http.MethodPost && strings.HasPrefix(sub, "/requests/") && strings.HasSuffix(sub, "/clarify"):
		reqID := strings.TrimSuffix(strings.TrimPrefix(sub, "/requests/"), "/clarify")
		var in struct {
			Question string `json:"question"`
		}
		_ = json.Unmarshal([]byte(body), &in)
		d.mu.Lock()
		defer d.mu.Unlock()
		for i := range d.requests {
			if d.requests[i].ID == reqID {
				nowISO := time.Now().UTC().Format(time.RFC3339)
				d.requests[i].Clarifications = append(d.requests[i].Clarifications, model.RequestClarification{
					ID:         "clarify-" + fmt.Sprintf("%d", len(d.requests[i].Clarifications)+1),
					Question:   strings.TrimSpace(in.Question),
					Answer:     "Demo mode: this request only touches files inside the demo workspace.",
					Status:     "answered",
					CreatedAt:  nowISO,
					AnsweredAt: nowISO,
				})
				return marshal(d.requests[i])
			}
		}
		return nil, "", &p.HTTPError{Status: 404, Message: "request not found"}

	case method == http.MethodGet && sub == "/script/decisions":
		return json.RawMessage("[]"), "", nil

	case method == http.MethodPost && strings.HasPrefix(sub, "/runs/"):
		rest := strings.TrimPrefix(sub, "/runs/")
		runID, action, _ := strings.Cut(rest, "/")
		return c.demoRunAction(d, runID, action, body)

	case method == http.MethodPost && strings.HasPrefix(sub, "/sessions/") && strings.HasSuffix(sub, "/queue/resume"):
		var in struct {
			CommandID string `json:"commandId"`
		}
		_ = json.Unmarshal([]byte(body), &in)
		return marshal(p.Receipt{ID: in.CommandID, Status: "applied"})

	case method == http.MethodPost && sub == "/sessions/read":
		var in struct {
			Items []model.ReadMark `json:"items"`
		}
		_ = json.Unmarshal([]byte(body), &in)
		d.mu.Lock()
		for _, item := range in.Items {
			if item.Sequence > d.readSeq[item.SessionID] {
				d.readSeq[item.SessionID] = item.Sequence
			}
		}
		d.mu.Unlock()
		return json.RawMessage("true"), "", nil

	case method == http.MethodPost && sub == "/sessions/cleared":
		var in struct {
			Items []model.ClearMark `json:"items"`
		}
		_ = json.Unmarshal([]byte(body), &in)
		d.mu.Lock()
		for _, item := range in.Items {
			if item.Sequence > d.clearedSeq[item.SessionID] {
				d.clearedSeq[item.SessionID] = item.Sequence
			}
		}
		d.mu.Unlock()
		return json.RawMessage("true"), "", nil

	case method == http.MethodPost && sub == "/sessions/pinned":
		var in struct {
			Items []struct {
				SessionID string `json:"sessionId"`
				PinnedAt  int64  `json:"pinnedAt"`
			} `json:"items"`
		}
		_ = json.Unmarshal([]byte(body), &in)
		d.mu.Lock()
		for _, item := range in.Items {
			if item.PinnedAt > 0 {
				d.pinnedAt[item.SessionID] = item.PinnedAt
			} else {
				delete(d.pinnedAt, item.SessionID)
			}
		}
		d.mu.Unlock()
		return json.RawMessage("true"), "", nil

	case method == http.MethodPost && sub == "/sync/mutations":
		var in model.SyncMutationsRequest
		_ = json.Unmarshal([]byte(body), &in)
		results := make([]model.SyncMutationResult, 0, len(in.Mutations))
		var lastID int64
		d.mu.Lock()
		for _, m := range in.Mutations {
			if m.ID > lastID {
				lastID = m.ID
			}
			switch m.Kind {
			case "read":
				if m.Sequence > d.readSeq[m.SessionID] {
					d.readSeq[m.SessionID] = m.Sequence
				}
			case "clear":
				seq := max(m.Sequence, int64(1))
				if seq > d.clearedSeq[m.SessionID] {
					d.clearedSeq[m.SessionID] = seq
				}
				if seq > d.readSeq[m.SessionID] {
					d.readSeq[m.SessionID] = seq
				}
			case "restore":
				delete(d.clearedSeq, m.SessionID)
			case "pin":
				if m.PinnedAt > 0 {
					d.pinnedAt[m.SessionID] = m.PinnedAt
				} else {
					delete(d.pinnedAt, m.SessionID)
				}
			}
			results = append(results, model.SyncMutationResult{
				ID:        m.ID,
				Status:    "applied",
				SessionID: m.SessionID,
			})
		}
		d.mu.Unlock()
		return marshal(model.SyncMutationsResponse{
			LastMutationID: lastID,
			Results:        results,
		})

	case method == http.MethodGet && sub == "/search/messages":
		rawQuery := strings.TrimSpace(q.Get("query"))
		if rawQuery == "" {
			rawQuery = strings.TrimSpace(q.Get("q"))
		}
		terms := strings.Fields(strings.ToLower(rawQuery))
		matches := []model.MessageMatch{}
		if len(terms) > 0 {
			d.mu.Lock()
			for _, r := range d.runs {
				haystack := r.Input
				for _, it := range r.Items {
					if it.Kind == "text" {
						haystack += "\n" + it.Text
					}
				}
				lower := strings.ToLower(haystack)
				matched := true
				for _, term := range terms {
					if !strings.Contains(lower, term) {
						matched = false
						break
					}
				}
				if matched {
					matches = append(matches, model.MessageMatch{
						NodeID:    demoNodeID,
						NodeName:  demoHostName,
						AgentID:   r.AgentID,
						ChatID:    r.ChatID,
						RunID:     r.ID,
						CreatedAt: r.CreatedAt,
						Text:      runPreviewText(r),
					})
				}
			}
			d.mu.Unlock()
			model.SortMessageMatchesNewestFirst(matches)
		}
		return marshal(matches)

	// Workspace & Git endpoints
	case strings.HasPrefix(sub, "/agents/") && (strings.HasSuffix(sub, "/git-roots") ||
		strings.HasSuffix(sub, "/git-summary") ||
		strings.HasSuffix(sub, "/diff") ||
		strings.HasSuffix(sub, "/branches") ||
		strings.HasSuffix(sub, "/commits") ||
		strings.HasSuffix(sub, "/changes") ||
		strings.HasSuffix(sub, "/files") ||
		strings.HasSuffix(sub, "/files/search") ||
		strings.HasSuffix(sub, "/files/operation") ||
		strings.HasSuffix(sub, "/file")):
		return c.demoWorkspaceRequest(d, method, sub, q, body)

	case sub == "/host-files" || sub == "/host-file":
		return c.demoHostFilesRequest(d, method, sub, q)
	}

	return nil, "", &p.HTTPError{Status: 404, Message: c.tr("演示模式暂不支持该操作，连接真实电脑后可用", "This action is unavailable in Demo Mode. Connect a real computer to use it.")}
}

func (c *core) demoUploadAttachment(d *demoState, chatID, body string) (json.RawMessage, string, error) {
	var in struct {
		ChatID string `json:"chatId"`
		Name   string `json:"name"`
		Data   string `json:"data"`
	}
	if err := json.Unmarshal([]byte(body), &in); err != nil {
		return nil, "", err
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(in.Data))
	if err != nil {
		return nil, "", errors.New(c.tr("无效的附件数据", "Invalid attachment payload"))
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = "attachment.bin"
	}
	if chatID == "" {
		chatID = strings.TrimSpace(in.ChatID)
	}
	mediaType := http.DetectContentType(raw)
	switch strings.ToLower(path.Ext(name)) {
	case ".png":
		mediaType = "image/png"
	case ".jpg", ".jpeg":
		mediaType = "image/jpeg"
	case ".gif":
		mediaType = "image/gif"
	case ".webp":
		mediaType = "image/webp"
	case ".pdf":
		mediaType = "application/pdf"
	case ".md":
		mediaType = "text/markdown"
	case ".txt", ".log", ".json", ".swift", ".go", ".ts", ".tsx":
		mediaType = "text/plain"
	}
	d.mu.Lock()
	attID := fmt.Sprintf("att-demo-%d", d.nextSeqLocked())
	meta := model.Attachment{
		ID:        attID,
		ChatID:    chatID,
		Name:      name,
		MediaType: mediaType,
		Size:      int64(len(raw)),
	}
	d.attachments[attID] = demoAttachment{Meta: meta, Data: raw}
	d.mu.Unlock()
	b, err := json.Marshal(meta)
	return b, "", err
}

func (c *core) demoUploadAvatar(d *demoState, body string) (json.RawMessage, string, error) {
	var in struct {
		Data string `json:"data"`
	}
	if err := json.Unmarshal([]byte(body), &in); err != nil {
		return nil, "", err
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(in.Data))
	if err != nil || len(raw) == 0 {
		return nil, "", errors.New(c.tr("无效的头像图片数据", "Invalid avatar image data"))
	}
	sum := sha256.Sum256(raw)
	hash := hex.EncodeToString(sum[:12])
	d.mu.Lock()
	d.avatars[hash] = raw
	d.mu.Unlock()
	b, err := json.Marshal(model.Avatar{Kind: "image", Value: hash})
	return b, "", err
}

func (c *core) demoForkSession(d *demoState, sourceSessionID, body string) (json.RawMessage, string, error) {
	var in model.ForkSessionInput
	if strings.TrimSpace(body) != "" {
		_ = json.Unmarshal([]byte(body), &in)
	}
	nowISO := time.Now().UTC().Format(time.RFC3339)

	d.mu.Lock()
	var src *model.Session
	for i := range d.sessions {
		if d.sessions[i].ID == sourceSessionID {
			cp := d.sessions[i]
			src = &cp
			break
		}
	}
	if src == nil {
		d.mu.Unlock()
		return nil, "", &p.HTTPError{Status: 404, Message: c.tr("未找到源话题", "Source topic not found")}
	}

	var upToSeq int64
	upToRunID := strings.TrimSpace(in.UpToRunID)
	turnCount := 0
	for _, r := range d.runs {
		if r.SessionID != src.ID {
			continue
		}
		if upToRunID != "" {
			turnCount++
			upToSeq = r.Sequence
			if r.ID == upToRunID {
				break
			}
		} else {
			turnCount++
			if r.Sequence > upToSeq {
				upToSeq = r.Sequence
				upToRunID = r.ID
			}
		}
	}

	seq := d.nextSeqLocked()
	newID := fmt.Sprintf("topic-demo-fork-%d", seq)
	baseTitle := strings.TrimSpace(src.Title)
	if baseTitle == "" {
		baseTitle = c.tr("对话", "Chat")
	}
	newSess := model.Session{
		ID:        newID,
		ChatID:    src.ChatID,
		AgentID:   src.AgentID,
		Kind:      "topic",
		Title:     baseTitle + c.tr("（分支）", " (Fork)"),
		Scope:     src.Scope,
		Selection: src.Selection,
		HandoffFrom: &model.SessionHandoff{
			SessionID:    src.ID,
			Kind:         src.Kind,
			UpToSequence: upToSeq,
			UpToRunID:    upToRunID,
			Mode:         "handoff",
			TurnCount:    turnCount,
		},
		CreatedAt: nowISO,
	}
	d.sessions = append(d.sessions, newSess)
	d.mu.Unlock()

	c.emitDemoEvents(
		map[string]any{"type": "topic-created", "epoch": d.epoch, "nodeId": demoNodeID, "chatId": newSess.ChatID, "sessionId": newSess.ID, "sequence": seq},
		newSess.ChatID,
		map[string]any{"type": "topic-created", "epoch": d.epoch, "chatId": newSess.ChatID, "sessionId": newSess.ID, "sequence": seq, "conversation": newSess},
	)

	b, err := json.Marshal(struct {
		Session model.Session `json:"session"`
	}{Session: newSess})
	return b, "", err
}

func (c *core) demoInheritedRuns(d *demoState, sessionID string) (json.RawMessage, string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	var target *model.Session
	for i := range d.sessions {
		if d.sessions[i].ID == sessionID {
			cp := d.sessions[i]
			target = &cp
			break
		}
	}
	if target == nil || target.HandoffFrom == nil {
		b, err := json.Marshal(model.InheritedRuns{Runs: []model.Run{}, Total: 0})
		return b, "", err
	}
	srcID := target.HandoffFrom.SessionID
	upToSeq := target.HandoffFrom.UpToSequence
	inherited := []model.Run{}
	for _, r := range d.runs {
		if r.SessionID == srcID && (upToSeq == 0 || r.Sequence <= upToSeq) {
			inherited = append(inherited, r)
		}
	}
	b, err := json.Marshal(model.InheritedRuns{Runs: inherited, Total: len(inherited)})
	return b, "", err
}

func (c *core) demoSaveAgent(d *demoState, agentID, body string) (json.RawMessage, string, error) {
	var in struct {
		Name     *string        `json:"name"`
		Avatar   *model.Avatar  `json:"avatar"`
		Profile  *model.Profile `json:"profile"`
		Archived *bool          `json:"archived"`
	}
	if err := json.Unmarshal([]byte(body), &in); err != nil {
		return nil, "", err
	}
	nowISO := time.Now().UTC().Format(time.RFC3339)
	d.mu.Lock()
	defer d.mu.Unlock()
	if agentID == "" {
		id := fmt.Sprintf("agent-demo-%d", d.nextSeqLocked())
		name := "Demo Agent"
		if in.Name != nil && strings.TrimSpace(*in.Name) != "" {
			name = strings.TrimSpace(*in.Name)
		}
		prof := model.Profile{
			Provider:   "codex",
			Model:      "gpt-5.4",
			Permission: "auto",
			Scope:      model.Scope{Roots: []model.Root{{ID: demoRootID, Path: demoRootPath}}, PrimaryRootID: demoRootID},
		}
		if in.Profile != nil {
			prof = *in.Profile
			if len(prof.Roots) == 0 {
				prof.Roots = []model.Root{{ID: demoRootID, Path: demoRootPath}}
				prof.PrimaryRootID = demoRootID
			}
		}
		av := in.Avatar
		if av == nil {
			av = &model.Avatar{Kind: "lucide", Value: "Sparkles", Color: "gradient-iris"}
		}
		ag := model.Agent{
			NodeID:    demoNodeID,
			ID:        id,
			Name:      name,
			Avatar:    av,
			Profile:   prof,
			CreatedAt: nowISO,
			UpdatedAt: nowISO,
		}
		d.agents = append(d.agents, ag)
		chatID := "chat-" + id
		d.chats = append(d.chats, model.Chat{
			NodeID:    demoNodeID,
			ID:        chatID,
			AgentID:   id,
			Title:     name,
			Source:    "user",
			CreatedAt: nowISO,
			UpdatedAt: nowISO,
		})
		d.sessions = append(d.sessions, model.Session{
			ID:        "sess-" + id + "-main",
			ChatID:    chatID,
			AgentID:   id,
			Kind:      "main",
			Title:     c.tr("主对话", "Main Chat"),
			Scope:     prof.Scope,
			Selection: model.Selection{Provider: prof.Provider, Model: prof.Model, Effort: prof.Effort, Permission: string(prof.Permission)},
			CreatedAt: nowISO,
		})
		b, err := json.Marshal(ag)
		return b, "", err
	}
	for i := range d.agents {
		if d.agents[i].ID == agentID {
			if in.Name != nil && strings.TrimSpace(*in.Name) != "" {
				d.agents[i].Name = strings.TrimSpace(*in.Name)
			}
			if in.Avatar != nil {
				d.agents[i].Avatar = in.Avatar
			}
			if in.Profile != nil {
				d.agents[i].Profile = *in.Profile
			}
			if in.Archived != nil && *in.Archived {
				d.agents[i].Archived = true
				ag := d.agents[i]
				d.archived = append(d.archived, ag)
				d.agents = append(d.agents[:i], d.agents[i+1:]...)
				b, err := json.Marshal(ag)
				return b, "", err
			}
			d.agents[i].UpdatedAt = nowISO
			b, err := json.Marshal(d.agents[i])
			return b, "", err
		}
	}
	for i := range d.archived {
		if d.archived[i].ID == agentID && in.Archived != nil && !*in.Archived {
			d.archived[i].Archived = false
			d.archived[i].UpdatedAt = nowISO
			ag := d.archived[i]
			d.agents = append(d.agents, ag)
			d.archived = append(d.archived[:i], d.archived[i+1:]...)
			b, err := json.Marshal(ag)
			return b, "", err
		}
	}
	return nil, "", &p.HTTPError{Status: 404, Message: "agent not found"}
}

func (c *core) demoSendMessage(d *demoState, body string) (json.RawMessage, string, error) {
	var in model.SendInput
	if err := json.Unmarshal([]byte(body), &in); err != nil {
		return nil, "", err
	}
	nowISO := time.Now().UTC().Format(time.RFC3339)

	d.mu.Lock()
	if in.CommandID != "" {
		if existing, ok := d.receipts[in.CommandID]; ok {
			d.mu.Unlock()
			b, err := json.Marshal(existing)
			return b, "", err
		}
	}

	chatID := strings.TrimSpace(in.ChatID)
	agentID := strings.TrimSpace(in.AgentID)
	if chatID == "" && agentID != "" {
		for _, ch := range d.chats {
			if ch.AgentID == agentID {
				chatID = ch.ID
				break
			}
		}
		if chatID == "" {
			chatID = "chat-" + p.NewID()
			d.chats = append(d.chats, model.Chat{
				ID:        chatID,
				AgentID:   agentID,
				Title:     "New chat",
				Source:    "user",
				CreatedAt: nowISO,
				UpdatedAt: nowISO,
			})
		}
	}
	if chatID == "" && len(d.chats) > 0 {
		chatID = d.chats[0].ID
	}
	if agentID == "" {
		for _, ch := range d.chats {
			if ch.ID == chatID {
				agentID = ch.AgentID
				break
			}
		}
	}
	agentName := "Demo Agent"
	var agentSelection model.Selection
	for _, ag := range d.agents {
		if ag.ID == agentID {
			agentName = ag.Name
			agentSelection = model.Selection{
				Provider:   ag.Profile.Provider,
				Model:      ag.Profile.Model,
				Effort:     ag.Profile.Effort,
				Speed:      ag.Profile.Speed,
				Fast:       ag.Profile.Fast,
				Permission: string(ag.Profile.Permission),
			}
			break
		}
	}
	if in.Selection != nil {
		if in.Selection.Provider != "" {
			agentSelection.Provider = in.Selection.Provider
		}
		if in.Selection.Model != "" {
			agentSelection.Model = in.Selection.Model
		}
		if in.Selection.Effort != "" {
			agentSelection.Effort = in.Selection.Effort
		}
		if in.Selection.Permission != "" {
			agentSelection.Permission = in.Selection.Permission
		}
	}

	sessionID := strings.TrimSpace(in.SessionID)
	createdTopic := false
	var newSess model.Session
	if in.Operation == "topic" || (sessionID == "" && in.Operation == "create_topic") {
		seq := d.nextSeqLocked()
		sessionID = fmt.Sprintf("topic-demo-%d", seq)
		title := strings.TrimSpace(in.Text)
		if title == "" {
			title = c.tr("新话题", "New Topic")
		}
		if rs := []rune(title); len(rs) > 28 {
			title = string(rs[:28]) + "…"
		}
		newSess = model.Session{
			ID:        sessionID,
			ChatID:    chatID,
			AgentID:   agentID,
			Kind:      "topic",
			Title:     title,
			Scope:     model.Scope{Roots: []model.Root{{ID: demoRootID, Path: demoRootPath}}, PrimaryRootID: demoRootID},
			Selection: agentSelection,
			CreatedAt: nowISO,
		}
		d.sessions = append(d.sessions, newSess)
		createdTopic = true
	} else if sessionID == "" {
		for _, s := range d.sessions {
			if s.ChatID == chatID && s.Kind == "main" {
				sessionID = s.ID
				break
			}
		}
	}

	seq := d.nextSeqLocked()
	runID := fmt.Sprintf("run-demo-%d", seq)
	runAtts := []model.Attachment{}
	for _, attID := range in.AttachmentIDs {
		if att, ok := d.attachments[attID]; ok {
			runAtts = append(runAtts, att.Meta)
		}
	}
	run := model.Run{
		ID:             runID,
		SessionID:      sessionID,
		ChatID:         chatID,
		AgentID:        agentID,
		Sequence:       seq,
		UnreadSequence: seq,
		Input:          in.Text,
		Selection:      agentSelection,
		Attachments:    runAtts,
		References:     in.References,
		Quote:          in.Quote,
		Status:         "running",
		Items:          []model.Item{},
		CreatedAt:      nowISO,
		StartedAt:      nowISO,
		CanPause:       true,
	}
	d.runs = append(d.runs, run)
	d.readSeq[sessionID] = seq
	rc := p.Receipt{
		ID:        in.CommandID,
		Status:    "accepted",
		ChatID:    chatID,
		SessionID: sessionID,
		RunID:     runID,
	}
	if in.CommandID != "" {
		d.receipts[in.CommandID] = rc
	}
	reply := demoAutoReplyText(agentName, in.Text)
	d.mu.Unlock()

	if createdTopic {
		c.emitDemoEvents(
			map[string]any{"type": "topic-created", "epoch": d.epoch, "nodeId": demoNodeID, "chatId": chatID, "sessionId": sessionID, "sequence": seq},
			chatID,
			map[string]any{"type": "topic-created", "epoch": d.epoch, "chatId": chatID, "sessionId": sessionID, "sequence": seq, "conversation": newSess},
		)
	}
	c.emitDemoEvents(
		map[string]any{"type": "run-created", "epoch": d.epoch, "nodeId": demoNodeID, "chatId": chatID, "sessionId": sessionID, "runId": runID, "runStatus": "running", "sequence": seq},
		chatID,
		map[string]any{"type": "run-created", "epoch": d.epoch, "chatId": chatID, "sessionId": sessionID, "runId": runID, "sequence": seq, "run": run},
	)
	c.scheduleDemoRunCompletion(d, runID, agentName, reply)

	b, err := json.Marshal(rc)
	return b, "", err
}

func (c *core) demoAnswerRequest(d *demoState, reqID, body string) (json.RawMessage, string, error) {
	var payload struct {
		CommandID string              `json:"commandId"`
		Allow     bool                `json:"allow"`
		OptionID  string              `json:"optionId"`
		Answers   map[string][]string `json:"answers"`
	}
	if err := json.Unmarshal([]byte(body), &payload); err != nil {
		return nil, "", err
	}

	d.mu.Lock()
	var updatedReq *model.Request
	var chatID, sessionID, runID string
	for i := range d.requests {
		if d.requests[i].ID == reqID {
			d.requests[i].Status = "resolved"
			d.requests[i].AnsweredByUserID = demoUserID
			d.requests[i].Answer = &model.Answer{
				Allow:    payload.Allow,
				OptionID: payload.OptionID,
				Answers:  payload.Answers,
			}
			cp := d.requests[i]
			updatedReq = &cp
			chatID = cp.ChatID
			sessionID = cp.SessionID
			runID = cp.RunID
			break
		}
	}
	if updatedReq == nil {
		d.mu.Unlock()
		return nil, "", &p.HTTPError{Status: 404, Message: "request not found"}
	}

	seq := d.nextSeqLocked()
	var updatedRun *model.Run
	for i := range d.runs {
		if d.runs[i].ID == runID {
			d.runs[i].Status = "running"
			cp := d.runs[i]
			updatedRun = &cp
			break
		}
	}
	rc := p.Receipt{ID: payload.CommandID, Status: "applied", ChatID: chatID, SessionID: sessionID, RunID: runID}
	if payload.CommandID != "" {
		d.receipts[payload.CommandID] = rc
	}
	d.mu.Unlock()

	c.emitDemoEvents(
		map[string]any{"type": "request-resolved", "epoch": d.epoch, "nodeId": demoNodeID, "chatId": chatID, "sessionId": sessionID, "runId": runID, "requestId": reqID, "runStatus": "running", "sequence": seq},
		chatID,
		map[string]any{"type": "request-resolved", "epoch": d.epoch, "chatId": chatID, "sessionId": sessionID, "runId": runID, "requestId": reqID, "sequence": seq, "request": updatedReq, "run": updatedRun},
	)

	var followUp string
	if updatedReq.Kind == "approval" {
		if payload.Allow {
			followUp = c.tr("审批已通过（Approved）。已在演示环境执行 Release 校验：\n\n"+
				"- `Lever.app` 与扩展版本号一致 ✅\n"+
				"- `PrivacyInfo.xcprivacy` 校验通过 ✅\n"+
				"- 全部 42 项测试通过，可上传 TestFlight ✅",
				"Approved. Completed Release verification in Demo Mode:\n\n"+
					"- `Lever.app` and extension bundle versions match ✅\n"+
					"- `PrivacyInfo.xcprivacy` validated ✅\n"+
					"- All 42 tests passed, ready for TestFlight upload ✅")
			d.mu.Lock()
			for i := range d.sessions {
				if d.sessions[i].ID == sessionID {
					for j := range d.sessions[i].Evidences {
						if d.sessions[i].Evidences[j].Key == "archive" {
							d.sessions[i].Evidences[j].Status = "passed"
							d.sessions[i].Evidences[j].Summary = "Ready for upload"
						}
					}
				}
			}
			d.mu.Unlock()
		} else {
			followUp = c.tr("已收到你的拒绝指令（Denied）。未执行该命令，保持当前工作区不变。", "Denied. The command was not run and the workspace remains unchanged.")
		}
	} else {
		chosen := c.tr("已记录你的选择", "your selection")
		for _, vals := range payload.Answers {
			if len(vals) > 0 {
				chosen = strings.Join(vals, ", ")
				break
			}
		}
		followUp = fmt.Sprintf(c.tr("已确认你的方案偏好：**%s**。\n\n后续设计稿与移动端交互将按该方案同步更新。", "Confirmed your preferred option: **%s**.\n\nDesign specs and mobile interactions will follow this layout."), chosen)
	}
	c.scheduleDemoRunCompletion(d, runID, "Demo Agent", followUp)

	b, err := json.Marshal(rc)
	return b, "", err
}

func (c *core) demoRunAction(d *demoState, runID, action, body string) (json.RawMessage, string, error) {
	var in struct {
		CommandID string `json:"commandId"`
	}
	_ = json.Unmarshal([]byte(body), &in)
	nowISO := time.Now().UTC().Format(time.RFC3339)

	d.mu.Lock()
	var chatID, sessionID string
	var runCopy *model.Run
	for i := range d.runs {
		if d.runs[i].ID == runID {
			switch action {
			case "stop", "cancel-retry":
				d.runs[i].Status = "interrupted"
				d.runs[i].FinishedAt = nowISO
			case "pause":
				d.runs[i].Status = "paused"
			case "resume", "retry":
				d.runs[i].Status = "running"
			}
			chatID = d.runs[i].ChatID
			sessionID = d.runs[i].SessionID
			cp := d.runs[i]
			runCopy = &cp
			break
		}
	}
	seq := d.nextSeqLocked()
	rc := p.Receipt{ID: in.CommandID, Status: "applied", ChatID: chatID, SessionID: sessionID, RunID: runID}
	if in.CommandID != "" {
		d.receipts[in.CommandID] = rc
	}
	d.mu.Unlock()

	if runCopy != nil {
		c.emitDemoEvents(
			map[string]any{"type": "run-updated", "epoch": d.epoch, "nodeId": demoNodeID, "chatId": chatID, "sessionId": sessionID, "runId": runID, "runStatus": runCopy.Status, "sequence": seq},
			chatID,
			map[string]any{"type": "run-updated", "epoch": d.epoch, "chatId": chatID, "sessionId": sessionID, "runId": runID, "sequence": seq, "run": runCopy},
		)
		if action == "resume" || action == "retry" {
			c.scheduleDemoRunCompletion(d, runID, "Demo Agent", c.tr("已恢复执行并完成本轮演示回复。", "Resumed and completed this turn in Demo Mode."))
		}
	}
	b, err := json.Marshal(rc)
	return b, "", err
}

func (c *core) demoWorksRequest(d *demoState, method, sub string, q url.Values, body string) (json.RawMessage, string, error) {
	marshal := func(v any) (json.RawMessage, string, error) {
		b, err := json.Marshal(v)
		return b, "", err
	}
	nowISO := time.Now().UTC().Format(time.RFC3339)

	switch {
	case method == http.MethodGet && sub == "/tasks/snapshot":
		d.mu.Lock()
		snap := d.buildWorksSnapshotLocked()
		d.mu.Unlock()
		return marshal(snap)

	case method == http.MethodGet && sub == "/tasks/automation-snapshot":
		d.mu.Lock()
		snap := model.AutomationSnapshot{
			Automations: slices.Clone(d.automations),
			Runs:        slices.Clone(d.autoRuns),
			EventTypes:  []model.AutomationEventType{},
		}
		d.mu.Unlock()
		return marshal(snap)

	case method == http.MethodGet && sub == "/tasks/automations":
		d.mu.Lock()
		plans := slices.Clone(d.automations)
		d.mu.Unlock()
		return marshal(plans)

	case method == http.MethodGet && sub == "/tasks/triage/capabilities":
		return json.RawMessage("[]"), "", nil

	case method == http.MethodGet && sub == "/tasks/triage/latest":
		return json.RawMessage("null"), "", nil

	case method == http.MethodGet && sub == "/settings/task-reminders":
		d.mu.Lock()
		r := d.reminders
		d.mu.Unlock()
		return marshal(r)

	case method == http.MethodPut && sub == "/settings/task-reminders":
		var in model.TaskReminderSettings
		if err := json.Unmarshal([]byte(body), &in); err != nil {
			return nil, "", err
		}
		d.mu.Lock()
		d.reminders = in
		d.mu.Unlock()
		return marshal(in)

	case method == http.MethodGet && sub == "/tasks/notes/bookmark":
		d.mu.Lock()
		res := model.BookmarkNoteSettings{NoteID: d.bookmarkNote}
		d.mu.Unlock()
		return marshal(res)

	case method == http.MethodPut && sub == "/tasks/notes/bookmark":
		var in model.BookmarkNoteSettings
		if err := json.Unmarshal([]byte(body), &in); err != nil {
			return nil, "", err
		}
		d.mu.Lock()
		d.bookmarkNote = strings.TrimSpace(in.NoteID)
		res := model.BookmarkNoteSettings{NoteID: d.bookmarkNote}
		d.mu.Unlock()
		return marshal(res)

	case method == http.MethodGet && sub == "/tasks/notes/draft":
		d.mu.Lock()
		res := model.DraftNoteSettings{NoteID: d.draftNote}
		d.mu.Unlock()
		return marshal(res)

	case method == http.MethodPut && sub == "/tasks/notes/draft":
		var in model.DraftNoteSettings
		if err := json.Unmarshal([]byte(body), &in); err != nil {
			return nil, "", err
		}
		d.mu.Lock()
		d.draftNote = strings.TrimSpace(in.NoteID)
		res := model.DraftNoteSettings{NoteID: d.draftNote}
		d.mu.Unlock()
		return marshal(res)

	case method == http.MethodGet && sub == "/tasks/organization":
		d.mu.Lock()
		res := d.worksOrg
		d.mu.Unlock()
		return marshal(res)

	case method == http.MethodPut && sub == "/tasks/organization":
		var in model.WorksOrganizationSettings
		if err := json.Unmarshal([]byte(body), &in); err != nil {
			return nil, "", err
		}
		d.mu.Lock()
		d.worksOrg = in
		d.mu.Unlock()
		return marshal(in)

	case method == http.MethodPost && sub == "/tasks/issues":
		var in model.IssueCreate
		if err := json.Unmarshal([]byte(body), &in); err != nil {
			return nil, "", err
		}
		d.mu.Lock()
		id := in.ID
		if id == "" {
			id = fmt.Sprintf("issue-demo-%d", d.nextSeqLocked())
		}
		status := in.Status
		if status == "" {
			status = model.IssueStatusTodo
		}
		srcKind := in.SourceKind
		if srcKind == "" {
			srcKind = model.IssueSourceManual
		}
		issue := model.Issue{
			ID:              id,
			SourceKind:      srcKind,
			Source:          string(srcKind),
			NoteID:          in.NoteID,
			NoteTaskID:      in.NoteTaskID,
			Title:           strings.TrimSpace(in.Title),
			Body:            in.Body,
			LocalNote:       in.LocalNote,
			Project:         in.Project,
			Status:          status,
			BoardStatus:     model.IssueBoardStatus(status),
			Priority:        in.Priority,
			AssigneeAgentID: in.AssigneeAgentID,
			Done:            status == model.IssueStatusDone,
			CreatedAt:       nowISO,
			UpdatedAt:       nowISO,
		}
		if in.Deadline != nil {
			issue.DueAt = in.Deadline.DueAt
			issue.DueDate = in.Deadline.DueDate
			if in.Deadline.RemindOffsets != nil {
				cp := slices.Clone(*in.Deadline.RemindOffsets)
				issue.RemindOffsets = &cp
			}
		}
		d.issues = append([]model.Issue{issue}, d.issues...)
		d.mu.Unlock()
		return marshal(issue)

	case method == http.MethodPost && sub == "/tasks/issues/batch":
		var in model.IssueBatchUpdate
		if err := json.Unmarshal([]byte(body), &in); err != nil {
			return nil, "", err
		}
		d.mu.Lock()
		updated := 0
		idSet := map[string]bool{}
		for _, id := range in.IDs {
			idSet[id] = true
		}
		if in.Action == "delete" {
			before := len(d.issues)
			d.issues = slices.DeleteFunc(d.issues, func(it model.Issue) bool { return idSet[it.ID] })
			updated = before - len(d.issues)
		} else {
			for i := range d.issues {
				if !idSet[d.issues[i].ID] {
					continue
				}
				switch in.Action {
				case "done":
					d.issues[i].Done = true
					d.issues[i].Status = model.IssueStatusDone
					d.issues[i].BoardStatus = model.IssueBoardStatusDone
				case "reopen", "todo", "accept", "return_to_todo":
					d.issues[i].Done = false
					d.issues[i].Status = model.IssueStatusTodo
					d.issues[i].BoardStatus = model.IssueBoardStatusTodo
				case "archive":
					d.issues[i].Archived = true
					d.issues[i].BoardStatus = model.IssueBoardStatusArchived
				case "unarchive":
					d.issues[i].Archived = false
				case "assign":
					d.issues[i].AssigneeAgentID = in.AssigneeAgentID
				case "priority":
					if in.Priority != nil {
						d.issues[i].Priority = *in.Priority
					}
				}
				d.issues[i].UpdatedAt = nowISO
				updated++
			}
		}
		d.mu.Unlock()
		return marshal(model.IssueBatchResult{Updated: updated})

	case method == http.MethodPost && strings.HasPrefix(sub, "/tasks/issues/") && strings.HasSuffix(sub, "/dispatch"):
		issueID := strings.TrimSuffix(strings.TrimPrefix(sub, "/tasks/issues/"), "/dispatch")
		var in model.IssueDispatchInput
		_ = json.Unmarshal([]byte(body), &in)
		d.mu.Lock()
		var target *model.Issue
		for i := range d.issues {
			if d.issues[i].ID == issueID {
				target = &d.issues[i]
				break
			}
		}
		if target == nil {
			d.mu.Unlock()
			return nil, "", &p.HTTPError{Status: 404, Message: "issue not found"}
		}
		agentID := in.AgentID
		if agentID == "" {
			agentID = target.AssigneeAgentID
		}
		if agentID == "" {
			agentID = "agent-dev"
		}
		chatID := "chat-dev"
		for _, ch := range d.chats {
			if ch.AgentID == agentID {
				chatID = ch.ID
				break
			}
		}
		seq := d.nextSeqLocked()
		topicID := fmt.Sprintf("topic-task-%d", seq)
		runID := fmt.Sprintf("run-task-%d", seq)
		d.sessions = append(d.sessions, model.Session{
			ID:        topicID,
			ChatID:    chatID,
			AgentID:   agentID,
			Kind:      "topic",
			Title:     target.Title,
			TaskID:    target.ID,
			Scope:     model.Scope{Roots: []model.Root{{ID: demoRootID, Path: demoRootPath}}, PrimaryRootID: demoRootID},
			Selection: model.Selection{Provider: "codex", Model: "gpt-5.4", Permission: "auto"},
			CreatedAt: nowISO,
		})
		run := model.Run{
			ID:             runID,
			SessionID:      topicID,
			ChatID:         chatID,
			AgentID:        agentID,
			Sequence:       seq,
			UnreadSequence: seq,
			Input:          target.Title,
			Status:         "running",
			Items:          []model.Item{},
			CreatedAt:      nowISO,
			StartedAt:      nowISO,
		}
		d.runs = append(d.runs, run)
		target.AssigneeAgentID = agentID
		target.Status = model.IssueStatusInProgress
		target.BoardStatus = model.IssueBoardStatusRunning
		target.Execution = &model.TaskExecution{
			Title:      target.Title,
			Topic:      true,
			TaskID:     target.ID,
			ChatID:     chatID,
			AgentID:    agentID,
			SessionID:  topicID,
			RunID:      runID,
			Status:     "running",
			ActivityAt: nowISO,
		}
		target.UpdatedAt = nowISO
		issueCopy := *target
		d.mu.Unlock()
		c.scheduleDemoRunCompletion(d, runID, "Build & Release", c.tr("已在演示模式派发并执行任务「"+issueCopy.Title+"」。你可以在对话中继续追问或回到「工作」页标记完成。", "Dispatched and ran task \""+issueCopy.Title+"\" in Demo Mode. You can follow up here or mark it done in Works."))
		return marshal(model.IssueDispatchResult{Issue: issueCopy, Run: &run})

	case method == http.MethodPatch && strings.HasPrefix(sub, "/tasks/issues/"):
		issueID := strings.TrimPrefix(sub, "/tasks/issues/")
		var in model.IssueUpdate
		if err := json.Unmarshal([]byte(body), &in); err != nil {
			return nil, "", err
		}
		d.mu.Lock()
		defer d.mu.Unlock()
		for i := range d.issues {
			if d.issues[i].ID != issueID {
				continue
			}
			it := &d.issues[i]
			if in.Title != nil {
				it.Title = strings.TrimSpace(*in.Title)
			}
			if in.Body != nil {
				it.Body = *in.Body
			}
			if in.LocalNote != nil {
				it.LocalNote = *in.LocalNote
			}
			if in.Project != nil {
				it.Project = *in.Project
			}
			if in.Priority != nil {
				it.Priority = *in.Priority
			}
			if in.AssigneeAgentID != nil {
				it.AssigneeAgentID = *in.AssigneeAgentID
			}
			if in.Done != nil {
				it.Done = *in.Done
				if it.Done {
					it.Status = model.IssueStatusDone
					it.BoardStatus = model.IssueBoardStatusDone
				} else if it.Status == model.IssueStatusDone {
					it.Status = model.IssueStatusTodo
					it.BoardStatus = model.IssueBoardStatusTodo
				}
			}
			if in.Status != nil {
				it.Status = *in.Status
				it.Done = *in.Status == model.IssueStatusDone
				it.BoardStatus = model.IssueBoardStatus(*in.Status)
			}
			if in.Archived != nil {
				it.Archived = *in.Archived
			}
			if in.SnoozedUntil != nil {
				it.SnoozedUntil = *in.SnoozedUntil
			}
			if in.ClearDeadline {
				it.DueAt = 0
				it.DueDate = ""
			} else if in.Deadline != nil {
				it.DueAt = in.Deadline.DueAt
				it.DueDate = in.Deadline.DueDate
				if in.Deadline.RemindOffsets != nil {
					cp := slices.Clone(*in.Deadline.RemindOffsets)
					it.RemindOffsets = &cp
				}
			}
			switch in.Action {
			case "accept", "return_to_todo":
				it.Status = model.IssueStatusTodo
				it.BoardStatus = model.IssueBoardStatusTodo
				it.Done = false
			case "unaccept":
				it.Status = model.IssueStatusTriage
				it.BoardStatus = model.IssueBoardStatusTriage
			}
			it.UpdatedAt = nowISO
			return marshal(*it)
		}
		return nil, "", &p.HTTPError{Status: 404, Message: "issue not found"}

	case method == http.MethodDelete && strings.HasPrefix(sub, "/tasks/issues/"):
		issueID := strings.TrimPrefix(sub, "/tasks/issues/")
		d.mu.Lock()
		d.issues = slices.DeleteFunc(d.issues, func(it model.Issue) bool { return it.ID == issueID })
		d.mu.Unlock()
		return json.RawMessage("true"), "", nil

	case method == http.MethodPost && sub == "/tasks/notes":
		var in struct {
			ID       string `json:"id"`
			Title    string `json:"title"`
			Project  string `json:"project"`
			Markdown string `json:"markdown"`
		}
		if err := json.Unmarshal([]byte(body), &in); err != nil {
			return nil, "", err
		}
		d.mu.Lock()
		id := strings.TrimSpace(in.ID)
		if id == "" {
			id = fmt.Sprintf("note-demo-%d", d.nextSeqLocked())
		}
		title := strings.TrimSpace(in.Title)
		if title == "" {
			title = c.tr("新建笔记", "Untitled Note")
		}
		note := model.TaskNote{
			ID:       id,
			Title:    title,
			Project:  in.Project,
			State:    model.TaskNoteActive,
			Version:  "v1",
			Path:     id + ".md",
			Markdown: in.Markdown,
		}
		d.notes = append([]model.TaskNote{note}, d.notes...)
		d.mu.Unlock()
		return marshal(note)

	case strings.HasPrefix(sub, "/tasks/notes/") && strings.HasSuffix(sub, "/handover"):
		noteID := strings.TrimSuffix(strings.TrimPrefix(sub, "/tasks/notes/"), "/handover")
		if method == http.MethodGet {
			d.mu.Lock()
			h := d.noteHandover[noteID]
			d.mu.Unlock()
			return marshal(h)
		}
		var in model.NoteHandover
		_ = json.Unmarshal([]byte(body), &in)
		d.mu.Lock()
		d.noteHandover[noteID] = in
		d.mu.Unlock()
		return marshal(in)

	case method == http.MethodGet && strings.HasPrefix(sub, "/tasks/notes/"):
		noteID := strings.TrimPrefix(sub, "/tasks/notes/")
		d.mu.Lock()
		defer d.mu.Unlock()
		for _, n := range d.notes {
			if n.ID == noteID {
				return marshal(n)
			}
		}
		return nil, "", &p.HTTPError{Status: 404, Message: "note not found"}

	case method == http.MethodPatch && strings.HasPrefix(sub, "/tasks/notes/"):
		noteID := strings.TrimPrefix(sub, "/tasks/notes/")
		var in struct {
			Title    *string              `json:"title"`
			Project  *string              `json:"project"`
			Markdown *string              `json:"markdown"`
			State    *model.TaskNoteState `json:"state"`
		}
		if err := json.Unmarshal([]byte(body), &in); err != nil {
			return nil, "", err
		}
		d.mu.Lock()
		defer d.mu.Unlock()
		for i := range d.notes {
			if d.notes[i].ID == noteID {
				if in.Title != nil {
					d.notes[i].Title = *in.Title
				}
				if in.Project != nil {
					d.notes[i].Project = *in.Project
				}
				if in.Markdown != nil {
					d.notes[i].Markdown = *in.Markdown
				}
				if in.State != nil {
					d.notes[i].State = *in.State
				}
				d.notes[i].Version = fmt.Sprintf("v%d", d.nextSeqLocked())
				return marshal(d.notes[i])
			}
		}
		return nil, "", &p.HTTPError{Status: 404, Message: "note not found"}

	case method == http.MethodPost && sub == "/tasks/note-assets":
		var in struct {
			Hash string `json:"hash"`
			Data string `json:"data"`
		}
		if err := json.Unmarshal([]byte(body), &in); err == nil && in.Data != "" {
			if raw, err := base64.StdEncoding.DecodeString(in.Data); err == nil {
				sum := sha256.Sum256(raw)
				h := in.Hash
				if h == "" {
					h = hex.EncodeToString(sum[:])
				}
				d.mu.Lock()
				d.noteAssets[h] = raw
				d.mu.Unlock()
			}
		}
		return json.RawMessage("true"), "", nil

	case strings.HasPrefix(sub, "/tasks/views/"):
		viewID := strings.TrimPrefix(sub, "/tasks/views/")
		d.mu.Lock()
		defer d.mu.Unlock()
		if method == http.MethodDelete {
			d.views = slices.DeleteFunc(d.views, func(v model.TaskView) bool { return v.ID == viewID })
			return json.RawMessage("true"), "", nil
		}
		var in model.TaskView
		if err := json.Unmarshal([]byte(body), &in); err != nil {
			return nil, "", err
		}
		in.ID = viewID
		in.Revision++
		replaced := false
		for i := range d.views {
			if d.views[i].ID == viewID {
				d.views[i] = in
				replaced = true
				break
			}
		}
		if !replaced {
			d.views = append(d.views, in)
		}
		return marshal(in)

	case strings.HasPrefix(sub, "/tasks/sources/"):
		return json.RawMessage("true"), "", nil

	case method == http.MethodPost && sub == "/tasks/automations":
		var in model.AutomationInput
		if err := json.Unmarshal([]byte(body), &in); err != nil {
			return nil, "", err
		}
		d.mu.Lock()
		id := fmt.Sprintf("auto-demo-%d", d.nextSeqLocked())
		plan := model.Automation{
			AutomationInput: in,
			ID:              id,
			Enabled:         true,
			RecentRuns:      []model.AutomationRunSummary{},
		}
		d.automations = append([]model.Automation{plan}, d.automations...)
		d.mu.Unlock()
		return marshal(plan)

	case strings.HasPrefix(sub, "/tasks/automations/") && strings.HasSuffix(sub, "/memory"):
		planID := strings.TrimSuffix(strings.TrimPrefix(sub, "/tasks/automations/"), "/memory")
		if method == http.MethodGet {
			d.mu.Lock()
			content := d.autoMemory[planID]
			d.mu.Unlock()
			return marshal(model.AutomationMemory{
				Content:  content,
				Bytes:    len(content),
				MaxBytes: model.MaxAutomationMemoryBytes,
			})
		}
		var in model.AutomationMemoryUpdate
		if err := json.Unmarshal([]byte(body), &in); err != nil {
			return nil, "", err
		}
		d.mu.Lock()
		d.autoMemory[planID] = in.Content
		d.mu.Unlock()
		return marshal(model.AutomationMemory{
			Content:  in.Content,
			Bytes:    len(in.Content),
			MaxBytes: model.MaxAutomationMemoryBytes,
		})

	case method == http.MethodGet && strings.HasPrefix(sub, "/tasks/automations/") && strings.HasSuffix(sub, "/history"):
		planID := strings.TrimSuffix(strings.TrimPrefix(sub, "/tasks/automations/"), "/history")
		d.mu.Lock()
		out := []model.AutomationRun{}
		for _, r := range d.autoRuns {
			if r.AutomationID == planID {
				out = append(out, r)
			}
		}
		d.mu.Unlock()
		return marshal(out)

	case method == http.MethodPost && strings.HasPrefix(sub, "/tasks/automations/") && strings.HasSuffix(sub, "/run"):
		planID := strings.TrimSuffix(strings.TrimPrefix(sub, "/tasks/automations/"), "/run")
		d.mu.Lock()
		var plan *model.Automation
		for i := range d.automations {
			if d.automations[i].ID == planID {
				plan = &d.automations[i]
				break
			}
		}
		if plan == nil {
			d.mu.Unlock()
			return nil, "", &p.HTTPError{Status: 404, Message: "automation not found"}
		}
		seq := d.nextSeqLocked()
		runID := fmt.Sprintf("arun-demo-%d", seq)
		agentID := plan.Destination.AgentID
		if agentID == "" {
			agentID = "agent-ops"
		}
		run := model.AutomationRun{
			ID:           runID,
			AutomationID: plan.ID,
			AgentID:      agentID,
			Name:         plan.Name,
			Trigger:      "manual",
			CreatedAt:    nowISO,
			FinishedAt:   nowISO,
			Status:       "completed",
			Done:         false,
			Summary:      c.tr("已在演示模式完成手动触发执行。所有检查项正常。", "Manual demo run completed. All checks passed."),
			ReportItems: []string{
				"Triggered manually from mobile Demo Mode",
				"All repository checks passed with 0 errors",
			},
		}
		d.autoRuns = append([]model.AutomationRun{run}, d.autoRuns...)
		plan.RecentRuns = append([]model.AutomationRunSummary{{
			RunID:     runID,
			AgentID:   agentID,
			Status:    "completed",
			Done:      false,
			CreatedAt: nowISO,
		}}, plan.RecentRuns...)
		d.mu.Unlock()
		c.emitDemoEvents(map[string]any{"type": "works-changed", "epoch": d.epoch, "nodeId": demoNodeID, "sequence": seq}, "", nil)
		return marshal(run)

	case (method == http.MethodPost) && strings.HasPrefix(sub, "/tasks/automations/") && (strings.HasSuffix(sub, "/enable") || strings.HasSuffix(sub, "/disable")):
		enable := strings.HasSuffix(sub, "/enable")
		planID := strings.TrimPrefix(sub, "/tasks/automations/")
		planID = strings.TrimSuffix(strings.TrimSuffix(planID, "/enable"), "/disable")
		d.mu.Lock()
		defer d.mu.Unlock()
		for i := range d.automations {
			if d.automations[i].ID == planID {
				d.automations[i].Enabled = enable
				return marshal(d.automations[i])
			}
		}
		return nil, "", &p.HTTPError{Status: 404, Message: "automation not found"}

	case method == http.MethodPost && sub == "/tasks/automation-runs/batch":
		var in model.AutomationRunBatchUpdate
		_ = json.Unmarshal([]byte(body), &in)
		idSet := make(map[string]bool, len(in.IDs))
		for _, id := range in.IDs {
			idSet[id] = true
		}
		d.mu.Lock()
		defer d.mu.Unlock()
		updated := 0
		for i := range d.autoRuns {
			if idSet[d.autoRuns[i].ID] {
				d.autoRuns[i].Done = in.Done
				if d.autoRuns[i].Execution != nil {
					d.autoRuns[i].Execution.Done = in.Done
				}
				updated++
			}
		}
		return marshal(model.AutomationRunBatchResult{Updated: updated, Skipped: len(in.IDs) - updated})

	case method == http.MethodPatch && (strings.HasPrefix(sub, "/tasks/automation-runs/") || strings.HasPrefix(sub, "/tasks/automations/runs/")):
		runID := strings.TrimPrefix(sub, "/tasks/automation-runs/")
		runID = strings.TrimPrefix(runID, "/tasks/automations/runs/")
		var in struct {
			Done *bool `json:"done"`
		}
		_ = json.Unmarshal([]byte(body), &in)
		d.mu.Lock()
		defer d.mu.Unlock()
		for i := range d.autoRuns {
			if d.autoRuns[i].ID == runID {
				if in.Done != nil {
					d.autoRuns[i].Done = *in.Done
				}
				return marshal(d.autoRuns[i])
			}
		}
		return json.RawMessage("true"), "", nil

	case strings.HasPrefix(sub, "/tasks/automations/"):
		planID := strings.TrimPrefix(sub, "/tasks/automations/")
		d.mu.Lock()
		defer d.mu.Unlock()
		if method == http.MethodDelete {
			d.automations = slices.DeleteFunc(d.automations, func(a model.Automation) bool { return a.ID == planID })
			return json.RawMessage("true"), "", nil
		}
		for i := range d.automations {
			if d.automations[i].ID != planID {
				continue
			}
			if method == http.MethodPut {
				var in model.AutomationInput
				if err := json.Unmarshal([]byte(body), &in); err != nil {
					return nil, "", err
				}
				d.automations[i].AutomationInput = in
				return marshal(d.automations[i])
			}
			var patch struct {
				Enabled       *bool `json:"enabled"`
				MemoryEnabled *bool `json:"memoryEnabled"`
			}
			_ = json.Unmarshal([]byte(body), &patch)
			if patch.Enabled != nil {
				d.automations[i].Enabled = *patch.Enabled
			}
			if patch.MemoryEnabled != nil {
				d.automations[i].MemoryEnabled = patch.MemoryEnabled
			}
			return marshal(d.automations[i])
		}
		return nil, "", &p.HTTPError{Status: 404, Message: "automation not found"}
	}

	return json.RawMessage("true"), "", nil
}

func (c *core) demoWorkspaceRequest(d *demoState, method, sub string, q url.Values, body string) (json.RawMessage, string, error) {
	marshal := func(v any) (json.RawMessage, string, error) {
		b, err := json.Marshal(v)
		return b, "", err
	}
	root := model.Root{ID: demoRootID, Path: demoRootPath}

	switch {
	case method == http.MethodGet && strings.HasSuffix(sub, "/git-roots"):
		return marshal([]model.Root{root})

	case method == http.MethodGet && strings.HasSuffix(sub, "/git-summary"):
		d.mu.Lock()
		add, del := 0, 0
		for _, f := range d.diffFiles {
			add += f.Additions
			del += f.Deletions
		}
		count := len(d.diffFiles)
		head := "9e4f212"
		if len(d.commits) > 0 && len(d.commits[0].Hash) >= 7 {
			head = d.commits[0].Hash[:7]
		}
		d.mu.Unlock()
		return marshal([]model.GitRootSummary{{
			Root:      root,
			Branch:    "main",
			Head:      head,
			Upstream:  "origin/main",
			Ahead:     1,
			Files:     count,
			Additions: add,
			Deletions: del,
		}})

	case method == http.MethodGet && strings.HasSuffix(sub, "/branches"):
		return marshal(model.GitBranches{
			Branches: []model.GitBranch{
				{Name: "main", Ref: "refs/heads/main"},
				{Name: "release/0.4.1", Ref: "refs/heads/release/0.4.1"},
			},
			Current:     "main",
			DefaultBase: "main",
		})

	case method == http.MethodGet && strings.HasSuffix(sub, "/commits"):
		d.mu.Lock()
		cs := slices.Clone(d.commits)
		d.mu.Unlock()
		return marshal(cs)

	case method == http.MethodGet && strings.HasSuffix(sub, "/changes"):
		d.mu.Lock()
		files := slices.Clone(d.diffFiles)
		d.mu.Unlock()
		return marshal(model.TurnReview{
			RunID: q.Get("run"),
			Changes: []model.RunChanges{
				{Root: model.Root{ID: demoRootID, Path: demoRootPath}, Available: true, Files: files},
			},
		})

	case method == http.MethodGet && strings.HasSuffix(sub, "/diff"):
		targetPath := strings.TrimSpace(q.Get("path"))
		d.mu.Lock()
		patch := d.diffPatch
		files := slices.Clone(d.diffFiles)
		d.mu.Unlock()
		single := false
		if targetPath != "" {
			single = true
			patch = filterPatchForFile(patch, targetPath)
			files = slices.DeleteFunc(files, func(f model.DiffFile) bool { return f.Path != targetPath })
		}
		return marshal(model.DiffResult{
			Repository: "lever-app",
			Patch:      patch,
			Untracked:  []string{},
			Files:      files,
			SingleFile: single,
		})

	case method == http.MethodGet && strings.HasSuffix(sub, "/files/search"):
		query := strings.ToLower(strings.TrimSpace(q.Get("q")))
		matches := []model.FileMatch{}
		if query != "" {
			d.mu.Lock()
			for _, f := range d.files {
				for idx, line := range strings.Split(f.Content, "\n") {
					col := strings.Index(strings.ToLower(line), query)
					if col >= 0 {
						matches = append(matches, model.FileMatch{
							RootID:    demoRootID,
							Path:      f.Path,
							Line:      idx + 1,
							Column:    col + 1,
							EndColumn: col + 1 + len(query),
							Text:      strings.TrimSpace(line),
						})
					}
				}
			}
			d.mu.Unlock()
		}
		return marshal(model.FileSearch{Matches: matches})

	case method == http.MethodGet && strings.HasSuffix(sub, "/files"):
		dir := strings.Trim(strings.TrimSpace(q.Get("path")), "/")
		d.mu.Lock()
		entries := d.listDirLocked(dir)
		d.mu.Unlock()
		return marshal(entries)

	case method == http.MethodGet && strings.HasSuffix(sub, "/file"):
		fp := strings.Trim(strings.TrimSpace(q.Get("path")), "/")
		d.mu.Lock()
		f, ok := d.files[fp]
		d.mu.Unlock()
		if !ok {
			return nil, "", &p.HTTPError{Status: 404, Message: "file not found"}
		}
		return marshal(model.FileContent{
			Path:    f.Path,
			Content: f.Content,
			Version: f.Version,
		})

	case method == http.MethodPut && strings.HasSuffix(sub, "/file"):
		fp := strings.Trim(strings.TrimSpace(q.Get("path")), "/")
		var in model.FileWrite
		if err := json.Unmarshal([]byte(body), &in); err != nil {
			return nil, "", err
		}
		d.mu.Lock()
		ver := fmt.Sprintf("v%d", d.nextSeqLocked())
		d.files[fp] = &demoVirtualFile{Path: fp, Content: in.Content, Version: ver}
		d.mu.Unlock()
		return marshal(model.FileContent{Path: fp, Content: in.Content, Version: ver})

	case method == http.MethodPost && strings.HasSuffix(sub, "/files"):
		fp := strings.Trim(strings.TrimSpace(q.Get("path")), "/")
		if fp != "" {
			d.mu.Lock()
			if _, exists := d.files[fp]; !exists {
				d.files[fp] = &demoVirtualFile{Path: fp, Content: "", Version: fmt.Sprintf("v%d", d.nextSeqLocked())}
			}
			d.mu.Unlock()
		}
		return json.RawMessage("true"), "", nil

	case method == http.MethodPost && strings.HasSuffix(sub, "/files/operation"):
		fp := strings.Trim(strings.TrimSpace(q.Get("path")), "/")
		var in struct {
			Operation   string `json:"operation"`
			Destination string `json:"destination"`
		}
		_ = json.Unmarshal([]byte(body), &in)
		d.mu.Lock()
		if in.Operation == "delete" {
			delete(d.files, fp)
		} else if in.Operation == "rename" && in.Destination != "" {
			dest := strings.Trim(strings.TrimSpace(in.Destination), "/")
			if f, ok := d.files[fp]; ok {
				f.Path = dest
				d.files[dest] = f
				delete(d.files, fp)
			}
		}
		d.mu.Unlock()
		return json.RawMessage("true"), "", nil
	}

	return nil, "", &p.HTTPError{Status: 404, Message: "demo workspace endpoint not found"}
}

func (c *core) demoHostFilesRequest(d *demoState, method, sub string, q url.Values) (json.RawMessage, string, error) {
	marshal := func(v any) (json.RawMessage, string, error) {
		b, err := json.Marshal(v)
		return b, "", err
	}
	raw := strings.TrimPrefix(strings.TrimSpace(q.Get("path")), demoRootPath)
	rel := strings.Trim(raw, "/")
	if sub == "/host-files" {
		d.mu.Lock()
		entries := d.listDirLocked(rel)
		d.mu.Unlock()
		return marshal(entries)
	}
	d.mu.Lock()
	f, ok := d.files[rel]
	d.mu.Unlock()
	if !ok {
		return nil, "", &p.HTTPError{Status: 404, Message: "file not found"}
	}
	return marshal(model.FileContent{Path: f.Path, Content: f.Content, Version: f.Version})
}

func (d *demoState) listDirLocked(dir string) []model.FileEntry {
	seenDirs := map[string]bool{}
	entries := []model.FileEntry{}
	prefix := ""
	if dir != "" {
		prefix = dir + "/"
	}
	for _, f := range d.files {
		if prefix != "" && !strings.HasPrefix(f.Path, prefix) {
			continue
		}
		rest := strings.TrimPrefix(f.Path, prefix)
		if rest == "" {
			continue
		}
		if slash := strings.IndexByte(rest, '/'); slash >= 0 {
			subDir := rest[:slash]
			fullDir := path.Join(dir, subDir)
			if !seenDirs[fullDir] {
				seenDirs[fullDir] = true
				entries = append(entries, model.FileEntry{
					Name:      subDir,
					Path:      fullDir,
					Directory: true,
				})
			}
		} else {
			entries = append(entries, model.FileEntry{
				Name:      rest,
				Path:      f.Path,
				Directory: false,
				Size:      int64(len(f.Content)),
			})
		}
	}
	slices.SortFunc(entries, func(a, b model.FileEntry) int {
		if a.Directory != b.Directory {
			if a.Directory {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Name, b.Name)
	})
	return entries
}

func filterPatchForFile(patch, targetPath string) string {
	marker := "diff --git a/" + targetPath + " "
	idx := strings.Index(patch, marker)
	if idx < 0 {
		return patch
	}
	rest := patch[idx:]
	if next := strings.Index(rest[len(marker):], "\ndiff --git "); next >= 0 {
		return rest[:len(marker)+next+1]
	}
	return rest
}

func (c *core) demoMedia(rawPath string) ([]byte, string, error) {
	d := c.ensureDemo()
	u, err := url.ParseRequestURI(rawPath)
	if err != nil {
		return nil, "", errors.New(c.tr("无效的媒体路径", "Invalid media path"))
	}
	spaceAvatarPrefix := "/api/spaces/" + demoSpaceID + "/avatars/" + demoNodeID + "/"
	if strings.HasPrefix(u.Path, spaceAvatarPrefix) {
		hash := strings.TrimPrefix(u.Path, spaceAvatarPrefix)
		d.mu.Lock()
		data, exists := d.avatars[hash]
		d.mu.Unlock()
		if exists {
			return data, http.DetectContentType(data), nil
		}
	}
	sub, ok := extractDemoNodeSubPath(u.Path)
	if !ok {
		return nil, "", errors.New(c.tr("演示资源不可用", "Demo resource unavailable"))
	}
	if strings.HasPrefix(sub, "/attachments/") {
		attID := strings.TrimPrefix(sub, "/attachments/")
		d.mu.Lock()
		att, exists := d.attachments[attID]
		d.mu.Unlock()
		if exists {
			ct := att.Meta.MediaType
			if ct == "" {
				ct = http.DetectContentType(att.Data)
			}
			return att.Data, ct, nil
		}
	}
	if strings.HasPrefix(sub, "/avatars/") {
		hash := strings.TrimPrefix(sub, "/avatars/")
		d.mu.Lock()
		data, exists := d.avatars[hash]
		d.mu.Unlock()
		if exists {
			return data, http.DetectContentType(data), nil
		}
	}
	if strings.HasPrefix(sub, "/tasks/note-assets/") {
		hash := strings.TrimPrefix(sub, "/tasks/note-assets/")
		d.mu.Lock()
		data, exists := d.noteAssets[hash]
		d.mu.Unlock()
		if exists {
			return data, http.DetectContentType(data), nil
		}
	}
	if strings.HasSuffix(sub, "/file") || sub == "/host-file" {
		fp := strings.Trim(strings.TrimPrefix(strings.TrimSpace(u.Query().Get("path")), demoRootPath), "/")
		d.mu.Lock()
		f, exists := d.files[fp]
		d.mu.Unlock()
		if exists {
			ct := "text/plain; charset=utf-8"
			if strings.HasSuffix(strings.ToLower(fp), ".md") {
				ct = "text/markdown; charset=utf-8"
			}
			return []byte(f.Content), ct, nil
		}
	}
	return nil, "", &p.HTTPError{Status: 404, Message: c.tr("演示资源不可用", "Demo resource unavailable")}
}

func demoSkillsRefs() []p.Reference {
	return []p.Reference{
		{Kind: "skill", Name: "release-check", Description: "Verify version numbers, privacy manifest, and tests"},
		{Kind: "skill", Name: "ui-review", Description: "Review monochrome Light/Dark layout contrast"},
		{Kind: "skill", Name: "daily-digest", Description: "Summarize daily PRs, builds, and pending tasks"},
	}
}

func demoSkillsList() []model.Skill {
	return []model.Skill{
		{ID: "release-check", Name: "release-check", Title: "Release Check", Description: "Verify version numbers, privacy manifest, and tests", Available: true, AgentIDs: []string{"agent-dev"}},
		{ID: "ios-build", Name: "ios-build", Title: "iOS Build", Description: "Build Go Core XCFramework and TestFlight archive", Available: true, AgentIDs: []string{"agent-dev"}},
		{ID: "ui-review", Name: "ui-review", Title: "UI Review", Description: "Review monochrome Light/Dark layout contrast", Available: true, AgentIDs: []string{"agent-design"}},
		{ID: "daily-digest", Name: "daily-digest", Title: "Daily Digest", Description: "Summarize daily PRs, builds, and pending tasks", Available: true, AgentIDs: []string{"agent-ops"}},
	}
}

func demoProviderInfos() []model.ProviderInfo {
	cats := demoProviders()
	out := make([]model.ProviderInfo, 0, len(cats))
	for _, cat := range cats {
		out = append(out, model.ProviderInfo{
			Available:    true,
			Installed:    true,
			ReportsUsage: true,
			LoginStatus:  "signedIn",
			Provider: model.Provider{
				ID:      cat.ID,
				Name:    cat.Name,
				Type:    cat.Type,
				Enabled: true,
			},
			Version: "demo",
			Auth:    "demo",
			Capabilities: model.ProviderCapabilities{
				Steering: true,
				Images:   true,
				Files:    true,
				MCP:      true,
				Skills:   true,
				Resume:   true,
			},
		})
	}
	return out
}

func cloneStringSliceMap(in map[string][]string) map[string][]string {
	out := make(map[string][]string, len(in))
	for k, v := range in {
		out[k] = slices.Clone(v)
	}
	return out
}

var _ = strconv.Itoa

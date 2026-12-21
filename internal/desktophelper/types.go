package desktophelper

import (
	"fmt"
	"strings"
	"time"

	"lever/internal/store"
)

const (
	TrayStatusTextIcon   = "icon"
	TrayStatusTextCounts = "counts"
	TrayStatusTextQuota  = "quota"
	TrayStatusTextToday  = "today"
)

// NotificationTarget identifies a workbench destination opened from a desktop notification or tray item.
type NotificationTarget struct {
	Kind             string `json:"kind,omitempty"`
	ChatID           string `json:"chatId,omitempty"`
	TopicID          string `json:"topicId,omitempty"`
	RunID            string `json:"runId,omitempty"`
	RequestID        string `json:"requestId,omitempty"`
	NodeID           string `json:"nodeId,omitempty"`
	TaskID           string `json:"taskId,omitempty"`
	Section          string `json:"section,omitempty"`
	Domain           string `json:"domain,omitempty"`
	ItemID           string `json:"itemId,omitempty"`
	ScriptDecisionID string `json:"scriptDecisionId,omitempty"`
	AutomationID     string `json:"automationId,omitempty"`
	PRAlertID        string `json:"prAlertId,omitempty"`
}

// TrayStatusSummary captures the glanceable background state rendered on the status bar item.
type TrayStatusSummary struct {
	PendingCount       int     `json:"pendingCount"`
	RunningCount       int     `json:"runningCount"`
	UnreadCount        int     `json:"unreadCount"`
	OfflineHostCount   int     `json:"offlineHostCount,omitempty"`
	LowestQuotaPercent int     `json:"lowestQuotaPercent"`
	TodayCostUSD       float64 `json:"todayCostUsd"`
	TodayTokens        int64   `json:"todayTokens"`
	UpdateStatus       string  `json:"updateStatus,omitempty"`
	UpdateVersion      string  `json:"updateVersion,omitempty"`
	KeepAwakeMode      string  `json:"keepAwakeMode,omitempty"`
	KeepAwakeActive    bool    `json:"keepAwakeActive,omitempty"`
	KeepAwakeReason    string  `json:"keepAwakeReason,omitempty"`
}

// TrayNotice represents a background Agent event eligible for OS notification delivery.
type TrayNotice struct {
	ID        string             `json:"id"`
	Kind      string             `json:"kind"` // "approval" | "input" | "completed" | "failed" | "unknown"
	AgentName string             `json:"agentName"`
	Target    NotificationTarget `json:"target"`
}

func DefaultTraySummary() TrayStatusSummary {
	return TrayStatusSummary{
		LowestQuotaPercent: -1,
	}
}

func TrayPairToken(pairURL string) string {
	const marker = "#token="
	idx := strings.Index(pairURL, marker)
	if idx < 0 {
		return ""
	}
	token := pairURL[idx+len(marker):]
	if amp := strings.IndexByte(token, '&'); amp >= 0 {
		token = token[:amp]
	}
	return strings.TrimSpace(token)
}

// FormatRestartBlocker renders an active run preventing a clean desktop backend restart.
func FormatRestartBlocker(b store.DesktopRestartBlocker, now time.Time) string {
	label := strings.TrimSpace(b.AgentName)
	if label == "" {
		label = b.RunID
	}
	var parts []string
	parts = append(parts, fmt.Sprintf("  - [%s] %s", b.Status, label))
	if b.StartedAt != "" {
		if ts, err := time.Parse(time.RFC3339Nano, b.StartedAt); err == nil {
			elapsed := max(now.Sub(ts).Truncate(time.Second), 0)
			parts = append(parts, fmt.Sprintf("(%s)", elapsed))
		}
	}
	if summary := strings.Join(strings.Fields(b.Input), " "); summary != "" {
		runes := []rune(summary)
		if len(runes) > 60 {
			summary = string(runes[:60]) + "…"
		}
		parts = append(parts, summary)
	}
	return strings.Join(parts, " ")
}

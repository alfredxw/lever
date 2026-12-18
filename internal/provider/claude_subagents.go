package provider

import (
	"cmp"
	"os"
	"regexp"
	"strings"
	"time"
)

type claudeSubagents struct {
	pinnedModel string
	calls       map[string]*subagent
	tasks       map[string]*subagent
	tools       map[string]*subagent
	reports     map[*subagent]string
}

var (
	claudeToolsUsedTagRe = regexp.MustCompile(`(?s)<tools-used-before-summary>.*?</tools-used-before-summary>\s*`)
	claudeUsageTagRe     = regexp.MustCompile(`(?s)\s*<usage>.*?</usage>\s*$`)
)

func cleanClaudeSubagentReport(text string) string {
	text = claudeToolsUsedTagRe.ReplaceAllString(text, "")
	if rest, ok := strings.CutPrefix(strings.TrimSpace(text), "[Subagent hand-back]"); ok {
		lines := strings.Split(strings.TrimPrefix(rest, "\n"), "\n")
		for i, line := range lines {
			lines[i] = strings.TrimPrefix(line, "  ")
		}
		text = strings.Join(lines, "\n")
	}
	text = claudeUsageTagRe.ReplaceAllString(text, "")
	if at := strings.LastIndex(text, "\nagentId: "); at >= 0 && strings.Contains(text[at:], " to continue this agent)") {
		text = text[:at]
	}
	return strings.TrimSpace(text)
}

func (s *claudeSubagents) recordHandback(origin object, sink Sink) error {
	if origin == nil || str(origin["kind"]) != "peer" || origin["handback"] != true {
		return nil
	}
	report := cleanClaudeSubagentReport(str(origin["handbackReportText"]))
	if report == "" {
		return nil
	}
	taskID := cmp.Or(str(origin["senderTaskId"]), str(origin["from"]))
	agent := s.tasks[taskID]
	if agent == nil {
		return nil
	}
	if s.reports == nil {
		s.reports = map[*subagent]string{}
	}
	s.reports[agent] = report
	if agent.item.Status == "running" {
		agent.detail.Progress = clip(report)
	} else if agent.item.Text == "" {
		agent.item.Text = clip(report)
	}
	return agent.publish(sink)
}

func (s claudeSubagents) hasRunning() bool {
	for _, agent := range s.calls {
		if agent != nil && agent.item.Status == "running" {
			return true
		}
	}
	for _, agent := range s.tasks {
		if agent != nil && agent.item.Status == "running" {
			return true
		}
	}
	return false
}

func isClaudeAgentTool(block object) bool {
	name := str(block["name"])
	return str(block["type"]) == "tool_use" && (name == "Agent" || name == "Task")
}

func (s claudeSubagents) approvalSource(frame object) string {
	request := obj(frame["request"])
	call := cmp.Or(str(frame["parent_tool_use_id"]), str(request["parent_tool_use_id"]))
	for _, match := range []*subagent{s.calls[call], s.tasks[str(request["agent_id"])], s.tools[str(request["tool_use_id"])]} {
		if match != nil {
			return match.item.ID
		}
	}
	if call != "" {
		return "subagent:" + call
	}
	return ""
}

func (s claudeSubagents) launch(block object, sink Sink) error {
	call := str(block["id"])
	if call == "" {
		return nil
	}
	agent := s.calls[call]
	if agent == nil {
		agent = newSubagent(call)
		agent.detail.Model = s.pinnedModel
		s.calls[call] = agent
	}
	input := obj(block["input"])
	agent.task(str(input["description"]), str(input["prompt"]))
	return agent.publish(sink)
}

func (s *claudeSubagents) frame(frame object, sink Sink) error {
	parent := s.calls[str(frame["parent_tool_use_id"])]
	content := arr(obj(frame["message"])["content"])
	switch str(frame["type"]) {
	case "system":
		return s.lifecycle(frame, sink)
	case "attachment":
		att := obj(frame["attachment"])
		if str(att["type"]) == "queued_command" {
			return s.recordHandback(obj(att["origin"]), sink)
		}
	case "stream_event":
		event := obj(frame["event"])
		block := obj(event["content_block"])
		if str(event["type"]) == "content_block_start" && parent != nil && str(block["type"]) == "tool_use" {
			s.tools[str(block["id"])] = parent
		}
	case "assistant":
		for _, value := range content {
			block := obj(value)
			if isClaudeAgentTool(block) {
				if err := s.launch(block, sink); err != nil {
					return err
				}
			}
			if parent != nil && str(block["type"]) == "tool_use" {
				s.tools[str(block["id"])] = parent
			}
		}
		if parent != nil {
			name := str(obj(frame["message"])["model"])
			modelChanged := name != "" && name != parent.detail.Model
			if modelChanged {
				parent.detail.Model = name
			}
			if text := contentText(content); text != "" && parent.item.Status == "running" {
				parent.detail.Progress = clip(text)
				return parent.publish(sink)
			}
			if modelChanged {
				return parent.publish(sink)
			}
		}
	case "user":
		if err := s.recordHandback(obj(frame["origin"]), sink); err != nil {
			return err
		}
		for _, value := range content {
			block := obj(value)
			if agent := s.calls[str(block["tool_use_id"])]; str(block["type"]) == "tool_result" && agent != nil {
				var receipt object
				if len(content) == 1 {
					receipt = obj(frame["tool_use_result"])
				}
				if err := s.result(agent, block, receipt, sink); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func (s claudeSubagents) lifecycle(frame object, sink Sink) error {
	call, task := str(frame["tool_use_id"]), str(frame["task_id"])
	known := cmp.Or(s.calls[call], s.tasks[task])
	switch str(frame["subtype"]) {
	case "task_started":
		taskType := str(frame["task_type"])
		if taskType != "local_agent" && taskType != "in_process_teammate" && known == nil {
			return nil
		}
		// A resumed task gets a new tool call but its child messages can still
		// carry the original call ID. Both references point to the same activity.
		agent := known
		if agent == nil {
			id := cmp.Or(call, task)
			if id == "" {
				return nil
			}
			agent = newSubagent(id)
		} else if call != "" && s.calls[call] == nil && agent.item.Status != "running" {
			agent.restart()
		}
		if call != "" {
			s.calls[call] = agent
		}
		if task != "" {
			s.tasks[task] = agent
		}
		agent.detail.Model = cmp.Or(str(frame["model"]), agent.detail.Model, s.pinnedModel)
		agent.task(str(frame["description"]), str(frame["prompt"]))
		return agent.publish(sink)
	case "task_progress":
		if known != nil && known.item.Status == "running" {
			known.detail.Progress = clip(cmp.Or(str(frame["description"]), str(frame["last_tool_name"])))
			return known.publish(sink)
		}
	case "task_notification":
		if status := subagentTerminalStatus(str(frame["status"])); known != nil && status != "" && known.item.Status == "running" {
			summary := cleanClaudeSubagentReport(str(frame["summary"]))
			if summary == known.item.Title {
				summary = ""
			}
			if report := s.reports[known]; report != "" {
				summary = report
			}
			known.finish(status, summary)
			return known.publish(sink)
		}
	}
	return nil
}

func (s claudeSubagents) result(agent *subagent, block, receipt object, sink Sink) error {
	id := str(receipt["agentId"])
	if id != "" {
		s.tasks[id] = agent
	}
	text := cmp.Or(contentText(receipt["content"]), contentText(block["content"]))
	status := subagentTerminalStatus(str(receipt["status"]))
	if block["is_error"] == true {
		status = "failed"
	} else if receipt["isAsync"] == true || str(receipt["status"]) == "async_launched" || strings.HasPrefix(text, "Async agent launched successfully.") {
		return nil
	}
	if status == "" {
		status = agent.item.Status
		if status == "running" {
			status = "completed"
		}
	}
	text = cleanClaudeSubagentReport(text)
	if report := s.reports[agent]; report != "" && text == "" {
		text = report
	}
	agent.finish(status, text)
	return agent.publish(sink)
}

const (
	defaultClaudeSubagentHoldTimeout = 30 * time.Minute
	defaultClaudeSubagentWakeGrace   = 5 * time.Second
)

func claudeSubagentHoldTimeout() time.Duration {
	if raw := strings.TrimSpace(os.Getenv("LEVER_CLAUDE_SUBAGENT_HOLD_TIMEOUT")); raw != "" {
		if d, err := time.ParseDuration(raw); err == nil && d > 0 {
			return d
		}
	}
	return defaultClaudeSubagentHoldTimeout
}

func claudeSubagentWakeGrace() time.Duration {
	if raw := strings.TrimSpace(os.Getenv("LEVER_CLAUDE_SUBAGENT_WAKE_GRACE")); raw != "" {
		if d, err := time.ParseDuration(raw); err == nil && d > 0 {
			return d
		}
	}
	return defaultClaudeSubagentWakeGrace
}

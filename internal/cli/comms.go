package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"lever/internal/app"
	"lever/internal/model"
)

func runChat(args []string, dataDir string, in io.Reader, out, errOut io.Writer) error {
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" {
		fmt.Fprintln(out, "Usage: lever chat list [--agent <id>] [--limit <n>] [flags]")
		fmt.Fprintln(out, "       lever chat create --agent <id> [--title <title>] [flags]")
		fmt.Fprintln(out, "       lever chat send (--agent <id> | --chat <id>) [--operation <main|topic|reply>] [--session <id>] [--text <text|->] [--file <path>] [--ref <kind:id>] [--quote <run>] [--wait] [--check] [--timeout <dur>] [flags]")
		return nil
	}
	token := strings.TrimSpace(os.Getenv(executionTokenEnv))
	switch args[0] {
	case "list":
		flags := flag.NewFlagSet("lever chat list", flag.ContinueOnError)
		flags.SetOutput(errOut)
		flags.StringVar(&dataDir, "data-dir", dataDir, "Lever data directory (or LEVER_DATA_DIR)")
		var agentID string
		var limit int
		before := flags.String("before", "", "Last Chat ID from the previous page")
		flags.StringVar(&agentID, "agent", "", "Filter chats by Agent ID")
		flags.IntVar(&limit, "limit", 20, "Maximum number of chats to return (1-100)")
		if err := parseFlags(flags, args[1:]); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil
			}
			return err
		}
		query := url.Values{}
		if *before != "" {
			query.Set("before", *before)
		}
		if agentID = strings.TrimSpace(agentID); agentID != "" {
			query.Set("agent", agentID)
		}
		if limit != 20 {
			query.Set("limit", strconv.Itoa(limit))
		}
		path := "/chats"
		if encoded := query.Encode(); encoded != "" {
			path += "?" + encoded
		}
		return request(dataDir, http.MethodGet, path, token, nil, out)
	case "create":
		flags := flag.NewFlagSet("lever chat create", flag.ContinueOnError)
		flags.SetOutput(errOut)
		flags.StringVar(&dataDir, "data-dir", dataDir, "Lever data directory (or LEVER_DATA_DIR)")
		var agentID, title string
		flags.StringVar(&agentID, "agent", "", "Agent ID (required)")
		flags.StringVar(&title, "title", "", "Optional chat title")
		if err := parseFlags(flags, args[1:]); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil
			}
			return err
		}
		agentID = strings.TrimSpace(agentID)
		if agentID == "" {
			return errors.New("--agent is required")
		}
		return request(dataDir, http.MethodPost, "/chats", token, map[string]string{
			"agentId": agentID,
			"title":   title,
		}, out)
	case "send":
		flags := flag.NewFlagSet("lever chat send", flag.ContinueOnError)
		flags.SetOutput(errOut)
		flags.StringVar(&dataDir, "data-dir", dataDir, "Lever data directory (or LEVER_DATA_DIR)")
		var agentID, chatID, sessionID, operation, text, delivery, workingCopyID, commandID, steerRunID string
		var afterRuns stringList
		var wait, check bool
		var files, refs, attachments stringList
		var quote, role, editID string
		var timeout time.Duration
		var sel selectionFlags
		flags.StringVar(&agentID, "agent", "", "Agent ID (targets the Agent's main Chat)")
		flags.StringVar(&chatID, "chat", "", "Existing Chat ID")
		flags.StringVar(&operation, "operation", "main", "Operation: main, topic, or reply")
		flags.StringVar(&sessionID, "session", "", "Topic session ID (required when --operation reply)")
		flags.StringVar(&text, "text", "", "Message text, or '-' / piped stdin")
		flags.StringVar(&editID, "edit-run", "", "Edit this queued run")
		flags.StringVar(&delivery, "delivery", "", "Delivery mode when busy: queue or steer")
		flags.StringVar(&steerRunID, "steer-run", "", "Specific active run ID to steer")
		flags.StringVar(&workingCopyID, "working-copy", "", "Optional working copy ID")
		flags.StringVar(&commandID, "command-id", "", "Optional idempotency command ID")
		flags.Var(&afterRuns, "after", "Wait for upstream run ID before starting (repeatable)")
		flags.BoolVar(&check, "check", false, "Wait and exit nonzero unless completed")
		flags.Var(&files, "file", "Upload local file (repeatable)")
		flags.Var(&attachments, "attachment", "Existing attachment ID (repeatable)")
		flags.Var(&refs, "ref", "Reference kind:id or JSON object (repeatable)")
		flags.StringVar(&quote, "quote", "", "Quoted run ID")
		flags.StringVar(&role, "quote-role", "assistant", "user or assistant")
		flags.BoolVar(&wait, "wait", false, "Wait until the run reaches a terminal or waiting_user state")
		flags.DurationVar(&timeout, "timeout", 10*time.Minute, "Maximum wait time when --wait is set (0 = no timeout)")
		sel.register(flags)
		if err := parseFlags(flags, args[1:]); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil
			}
			return err
		}
		agentID = strings.TrimSpace(agentID)
		chatID = strings.TrimSpace(chatID)
		if (agentID == "" && chatID == "") || (agentID != "" && chatID != "") {
			return errors.New("pass exactly one of --agent or --chat")
		}
		bodyText, err := readTextArg(text, in, 1<<20)
		if err != nil {
			return err
		}
		if timeout < 0 {
			return errors.New("--timeout cannot be negative")
		}
		if strings.TrimSpace(bodyText) == "" && len(files)+len(attachments)+len(refs) == 0 && quote == "" {
			return errors.New("message text is required via --text or stdin")
		}
		if strings.TrimSpace(commandID) == "" {
			commandID = app.ID()
		}
		input := model.SendInput{
			CommandID:     strings.TrimSpace(commandID),
			AgentID:       agentID,
			ChatID:        chatID,
			Operation:     strings.TrimSpace(operation),
			SessionID:     strings.TrimSpace(sessionID),
			Text:          bodyText,
			Selection:     sel.toSelection(),
			Delivery:      strings.TrimSpace(delivery),
			SteerRunID:    strings.TrimSpace(steerRunID),
			WorkingCopyID: strings.TrimSpace(workingCopyID),
			AfterRunIDs:   []string(afterRuns),
		}
		input.EditRunID = editID
		input.AttachmentIDs = attachments
		if quote != "" {
			input.Quote = &model.MessageQuote{RunID: quote, Role: role}
		}
		for _, value := range refs {
			var ref model.Reference
			if strings.HasPrefix(value, "{") {
				if err := json.Unmarshal([]byte(value), &ref); err != nil {
					return err
				}
			} else {
				kind, id, ok := strings.Cut(value, ":")
				if !ok || id == "" {
					return errors.New("--ref requires kind:id or a JSON reference")
				}
				ref = model.Reference{Kind: kind, ID: id, Name: id}
			}
			input.References = append(input.References, ref)
		}
		var payload any = input
		if len(files) > 0 {
			upload, err := newMessageUpload(input, files)
			if err != nil {
				return err
			}
			defer upload.Close()
			payload = upload
		}
		if !wait && !check {
			return requestWithTimeout(dataDir, http.MethodPost, "/messages", token, nil, payload, sendTimeout(files), out)
		}
		var started model.Run
		if err := requestDecode(context.Background(), dataDir, http.MethodPost, "/messages", token, nil, payload, sendTimeout(files), &started); err != nil {
			return err
		}
		fmt.Fprintln(errOut, "run", started.ID)
		return waitForRun(dataDir, started.ID, token, timeout, check, out)
	default:
		return fmt.Errorf("unknown chat command %q", args[0])
	}
}

func waitForRun(dataDir, runID, token string, timeout time.Duration, check bool, out io.Writer) error {
	query := url.Values{}
	if timeout > 0 {
		query.Set("timeout", timeout.String())
	}
	path := "/runs/" + url.PathEscape(runID) + "/wait"
	if encoded := query.Encode(); encoded != "" {
		path += "?" + encoded
	}
	ctx := context.Background()
	var cancel context.CancelFunc
	if timeout > 0 {
		ctx, cancel = context.WithTimeout(ctx, timeout+5*time.Second)
		defer cancel()
	}
	raw, err := requestRaw(ctx, dataDir, http.MethodGet, path, token, nil, nil, 0)
	if err != nil {
		if check {
			if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, errWaitTimeout) {
				return &ExitError{Code: 3, Err: err}
			}
			if isUnreachableIPC(err) {
				return &ExitError{Code: 4, Err: err}
			}
		}
		return err
	}
	if err := json.NewEncoder(out).Encode(raw); err != nil {
		return err
	}
	if !check {
		return nil
	}
	var result struct{ Status string }
	if err := json.Unmarshal(raw, &result); err != nil {
		return err
	}
	code := 1
	switch result.Status {
	case "completed":
		return nil
	case "waiting_user":
		code = 5
	case "paused":
		code = 6
	case "interrupted", "cancelled":
		code = 7
	}
	return &ExitError{Code: code, Err: fmt.Errorf("run %s ended wait with status %s", runID, result.Status)}
}

func runRun(args []string, dataDir string, in io.Reader, out, errOut io.Writer) error {
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" {
		fmt.Fprintln(out, "Usage: lever run get --id <run-id> [flags]")
		fmt.Fprintln(out, "       lever run wait --id <run-id> [--check] [--timeout <dur>] [flags]")
		fmt.Fprintln(out, "       lever run stop --id <run-id> [flags]")
		fmt.Fprintln(out, "       lever run pause --id <run-id> [flags]")
		fmt.Fprintln(out, "       lever run resume --id <run-id> [--native-turn <id>] [flags]")
		fmt.Fprintln(out, "       lever run answer --request <req-id> [--allow=true|false] [--option <id>] [--answers <json>] [flags]")
		fmt.Fprintln(out, "       lever run notify [--title <title>] [--body <body>] [--inline] [--badge <tag>] [--meta <item>]... [--payload <text>] [--payload-label <label>] [--payload-readonly] [--action <[style:]label[=reply]>]... [--actions-json <json>] [--key <key>] [--follow list|open|wait|resolve] [--revision <revision>] [--evidence <message-id>] [--resource <id>] [--check-at <unix-seconds>] [--error] [flags]")
		fmt.Fprintln(out, "       lever run silence [flags]")
		return nil
	}
	token := strings.TrimSpace(os.Getenv(executionTokenEnv))
	switch args[0] {
	case "get":
		flags := flag.NewFlagSet("lever run get", flag.ContinueOnError)
		flags.SetOutput(errOut)
		flags.StringVar(&dataDir, "data-dir", dataDir, "Lever data directory (or LEVER_DATA_DIR)")
		var id string
		flags.StringVar(&id, "id", "", "Run ID (required)")
		if err := parseFlags(flags, args[1:]); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil
			}
			return err
		}
		if id = strings.TrimSpace(id); id == "" {
			return errors.New("--id is required")
		}
		return request(dataDir, http.MethodGet, "/runs/"+url.PathEscape(id), token, nil, out)
	case "wait":
		flags := flag.NewFlagSet("lever run wait", flag.ContinueOnError)
		flags.SetOutput(errOut)
		flags.StringVar(&dataDir, "data-dir", dataDir, "Lever data directory (or LEVER_DATA_DIR)")
		var id string
		var timeout time.Duration
		flags.StringVar(&id, "id", "", "Run ID (required)")
		check := flags.Bool("check", false, "Exit nonzero unless completed")
		flags.DurationVar(&timeout, "timeout", 10*time.Minute, "Maximum wait time (0 = no timeout)")
		if err := parseFlags(flags, args[1:]); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil
			}
			return err
		}
		if id = strings.TrimSpace(id); id == "" {
			return errors.New("--id is required")
		}
		if timeout < 0 {
			return errors.New("--timeout cannot be negative")
		}
		return waitForRun(dataDir, id, token, timeout, *check, out)
	case "stop":
		flags := flag.NewFlagSet("lever run stop", flag.ContinueOnError)
		flags.SetOutput(errOut)
		flags.StringVar(&dataDir, "data-dir", dataDir, "Lever data directory (or LEVER_DATA_DIR)")
		var id string
		flags.StringVar(&id, "id", "", "Run ID (required)")
		if err := parseFlags(flags, args[1:]); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil
			}
			return err
		}
		if id = strings.TrimSpace(id); id == "" {
			return errors.New("--id is required")
		}
		return request(dataDir, http.MethodPost, "/runs/"+url.PathEscape(id)+"/stop", token, nil, out)
	case "pause":
		flags := flag.NewFlagSet("lever run pause", flag.ContinueOnError)
		flags.SetOutput(errOut)
		flags.StringVar(&dataDir, "data-dir", dataDir, "Lever data directory (or LEVER_DATA_DIR)")
		var id string
		flags.StringVar(&id, "id", "", "Run ID (required)")
		if err := parseFlags(flags, args[1:]); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil
			}
			return err
		}
		if id = strings.TrimSpace(id); id == "" {
			return errors.New("--id is required")
		}
		return request(dataDir, http.MethodPost, "/runs/"+url.PathEscape(id)+"/pause", token, nil, out)
	case "resume":
		flags := flag.NewFlagSet("lever run resume", flag.ContinueOnError)
		flags.SetOutput(errOut)
		flags.StringVar(&dataDir, "data-dir", dataDir, "Lever data directory (or LEVER_DATA_DIR)")
		var id, nativeTurnID string
		flags.StringVar(&id, "id", "", "Run ID (required)")
		flags.StringVar(&nativeTurnID, "native-turn", "", "Optional native turn ID")
		if err := parseFlags(flags, args[1:]); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil
			}
			return err
		}
		if id = strings.TrimSpace(id); id == "" {
			return errors.New("--id is required")
		}
		return request(dataDir, http.MethodPost, "/runs/"+url.PathEscape(id)+"/resume", token, map[string]string{
			"nativeTurnId": strings.TrimSpace(nativeTurnID),
		}, out)
	case "answer":
		return runRequest(args, dataDir, in, out, errOut)
	case "notify":
		flags := flag.NewFlagSet("lever run notify", flag.ContinueOnError)
		flags.SetOutput(errOut)
		flags.StringVar(&dataDir, "data-dir", dataDir, "Lever data directory (or LEVER_DATA_DIR)")
		var input app.RunNotifyInput
		var metaFlags stringList
		var actionFlags stringList
		var actionsJSON string
		var payloadText string
		var payloadLabel string
		var payloadReadOnly bool
		flags.StringVar(&input.Title, "title", "", "Optional immediate notification title (for mid-run alerts)")
		flags.BoolVar(&input.Inline, "inline", false, "Show the Markdown body, payload and actions together as part of the chat reply")
		flags.StringVar(&input.Body, "body", "", "Optional immediate notification body")
		flags.StringVar(&input.Badge, "badge", "", "Optional short category badge (e.g. 'CI', 'Release', 'Feishu')")
		flags.Var(&metaFlags, "meta", "Optional compact metadata chip (repeatable, max 6)")
		flags.StringVar(&payloadText, "payload", "", "Optional inline content block (e.g. suggested reply draft, command, or note)")
		flags.StringVar(&payloadLabel, "payload-label", "", "Optional header label for --payload")
		flags.BoolVar(&payloadReadOnly, "payload-readonly", false, "Make --payload read-only instead of locally editable")
		flags.Var(&actionFlags, "action", "Optional custom capsule action '[primary|default|danger|subtle:]Label[=Reply text]' (repeatable, max 6; 'subtle:' dismisses locally without sending a message)")
		flags.StringVar(&actionsJSON, "actions-json", "", "Optional JSON array of NotificationAction objects")
		flags.StringVar(&input.Key, "key", "", "Session deduplication key or stable automation follow-up key")
		flags.StringVar(&input.Follow, "follow", "", "Automation follow-up: list, open, wait, resolve")
		flags.StringVar(&input.Revision, "revision", "", "Current revision from --follow list when updating")
		flags.StringVar(&input.Evidence, "evidence", "", "New source message ID or due checkpoint")
		flags.StringVar(&input.Resource, "resource", "", "Source resource ID")
		flags.Int64Var(&input.CheckAt, "check-at", 0, "Next check, Unix seconds")
		flags.BoolVar(&input.Error, "error", false, "Mark immediate alert as error/urgent")
		if err := parseFlags(flags, args[1:]); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil
			}
			return err
		}
		input.Meta = metaFlags
		if strings.TrimSpace(payloadText) != "" || strings.TrimSpace(payloadLabel) != "" {
			editable := !payloadReadOnly
			input.Payload = &model.NotificationPayload{
				Label:    payloadLabel,
				Text:     payloadText,
				Editable: &editable,
			}
		}
		if strings.TrimSpace(actionsJSON) != "" {
			var parsed []model.NotificationAction
			if err := json.Unmarshal([]byte(actionsJSON), &parsed); err != nil {
				return fmt.Errorf("invalid --actions-json: %w", err)
			}
			input.Actions = append(input.Actions, parsed...)
		}
		for _, raw := range actionFlags {
			act, err := parseNotificationActionSpec(raw)
			if err != nil {
				return err
			}
			input.Actions = append(input.Actions, act)
		}
		return request(dataDir, http.MethodPost, "/run/notify", token, input, out)
	case "silence":
		flags := flag.NewFlagSet("lever run silence", flag.ContinueOnError)
		flags.SetOutput(errOut)
		flags.StringVar(&dataDir, "data-dir", dataDir, "Lever data directory (or LEVER_DATA_DIR)")
		if err := parseFlags(flags, args[1:]); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil
			}
			return err
		}
		return request(dataDir, http.MethodPost, "/run/silence", token, nil, out)
	default:
		return fmt.Errorf("unknown run command %q", args[0])
	}
}

func runEvents(args []string, dataDir string, out, errOut io.Writer) error {
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" {
		fmt.Fprintln(out, "Usage: lever events tail [--after <seq>] [--type <types>] [--chat <id>] [--limit <n>] [--timeout <dur>] [flags]")
		return nil
	}
	if args[0] != "tail" {
		return fmt.Errorf("unknown events command %q", args[0])
	}
	token := strings.TrimSpace(os.Getenv(executionTokenEnv))
	flags := flag.NewFlagSet("lever events tail", flag.ContinueOnError)
	flags.SetOutput(errOut)
	flags.StringVar(&dataDir, "data-dir", dataDir, "Lever data directory (or LEVER_DATA_DIR)")
	var after, eventType, chatID string
	var limit int
	var timeout time.Duration
	flags.StringVar(&after, "after", "", "Start streaming events strictly after this sequence (omit for live tail; 0 for all retained)")
	flags.StringVar(&eventType, "type", "", "Comma-separated event types to filter (e.g. runs,automations)")
	flags.StringVar(&chatID, "chat", "", "Filter events by Chat ID")
	flags.IntVar(&limit, "limit", 0, "Stop after emitting N matching events (0 = unlimited)")
	flags.DurationVar(&timeout, "timeout", 0, "Stop streaming after this duration (0 = unlimited)")
	if err := parseFlags(flags, args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	query := url.Values{}
	if strings.TrimSpace(after) != "" {
		query.Set("after", strings.TrimSpace(after))
	}
	if strings.TrimSpace(eventType) != "" {
		query.Set("type", strings.TrimSpace(eventType))
	}
	if strings.TrimSpace(chatID) != "" {
		query.Set("chat", strings.TrimSpace(chatID))
	}
	if limit > 0 {
		query.Set("limit", strconv.Itoa(limit))
	}
	if timeout > 0 {
		query.Set("timeout", timeout.String())
	}
	path := "/events"
	if encoded := query.Encode(); encoded != "" {
		path += "?" + encoded
	}
	ctx := context.Background()
	var cancel context.CancelFunc
	if timeout > 0 {
		ctx, cancel = context.WithTimeout(ctx, timeout+5*time.Second)
		defer cancel()
	}
	return requestStream(ctx, dataDir, path, token, out)
}

func runContext(args []string, dataDir string, out, errOut io.Writer) error {
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" {
		fmt.Fprintln(out, "Usage: lever context find [--chat <id>] [--query <text>] [flags]")
		fmt.Fprintln(out, "       lever context read [--chat <id>] --target <main|sessionId> [flags]")
		fmt.Fprintln(out, "       lever context ref --kind <kind> --id <id> [--offset <bytes>] [flags]")
		return nil
	}
	token := strings.TrimSpace(os.Getenv(executionTokenEnv))
	switch args[0] {
	case "find":
		flags := flag.NewFlagSet("lever context find", flag.ContinueOnError)
		flags.SetOutput(errOut)
		flags.StringVar(&dataDir, "data-dir", dataDir, "Lever data directory (or LEVER_DATA_DIR)")
		var input app.FindContextCLIInput
		flags.StringVar(&input.ChatID, "chat", "", "Chat ID from lever chat list (optional inside an active Lever execution)")
		flags.StringVar(&input.Query, "query", "", "Keyword or phrase to search; omit to list recent Topics")
		if err := parseFlags(flags, args[1:]); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil
			}
			return err
		}
		input.ChatID = strings.TrimSpace(input.ChatID)
		if token == "" && input.ChatID == "" {
			return errors.New("--chat is required outside an active Lever execution")
		}
		return request(dataDir, http.MethodPost, "/context/find", token, input, out)
	case "read":
		flags := flag.NewFlagSet("lever context read", flag.ContinueOnError)
		flags.SetOutput(errOut)
		flags.StringVar(&dataDir, "data-dir", dataDir, "Lever data directory (or LEVER_DATA_DIR)")
		var input app.ReadContextCLIInput
		var runID, itemID, cursorRaw string
		var offset int
		flags.StringVar(&input.ChatID, "chat", "", "Chat ID (optional inside an active Lever execution or when --target is a sessionId)")
		flags.StringVar(&input.Target, "target", "", "main or a Topic/Chat sessionId (required)")
		flags.StringVar(&runID, "run", "", "Anchor runId to start reading from")
		flags.StringVar(&itemID, "item", "", "Anchor itemId within --run")
		flags.IntVar(&offset, "offset", 0, "UTF-8 byte offset within the anchored message")
		flags.StringVar(&input.Direction, "direction", "", "older (default) or newer; newer requires --run")
		flags.StringVar(&cursorRaw, "cursor", "", "JSON nextCursor returned by a previous lever context read")
		if err := parseFlags(flags, args[1:]); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil
			}
			return err
		}
		input.ChatID = strings.TrimSpace(input.ChatID)
		input.Target = strings.TrimSpace(input.Target)
		if input.Target == "" {
			return errors.New("--target is required")
		}
		if cursorRaw = strings.TrimSpace(cursorRaw); cursorRaw != "" {
			if runID != "" || itemID != "" || offset != 0 || input.Direction != "" {
				return errors.New("--cursor cannot be combined with --run, --item, --offset, or --direction")
			}
			var cursor app.ContextCursor
			if err := json.Unmarshal([]byte(cursorRaw), &cursor); err != nil {
				return fmt.Errorf("invalid --cursor JSON: %w", err)
			}
			input.Cursor = &cursor
		} else if runID != "" {
			if offset < 0 {
				return errors.New("--offset must be non-negative")
			}
			input.Anchor = &app.ContextAnchor{RunID: runID, ItemID: itemID, Offset: offset}
		} else if itemID != "" || offset != 0 {
			return errors.New("--item and --offset require --run")
		}
		if token == "" && input.ChatID == "" && input.Target == "main" {
			return errors.New("--chat is required when --target is main outside an active Lever execution")
		}
		return request(dataDir, http.MethodPost, "/context/read", token, input, out)
	case "ref":
		flags := flag.NewFlagSet("lever context ref", flag.ContinueOnError)
		flags.SetOutput(errOut)
		flags.StringVar(&dataDir, "data-dir", dataDir, "Lever data directory (or LEVER_DATA_DIR)")
		var input app.ReadReferenceInput
		flags.StringVar(&input.Kind, "kind", "", "Reference kind supplied in the current message (required)")
		flags.StringVar(&input.ID, "id", "", "Reference ID supplied in the current message (required)")
		flags.IntVar(&input.Offset, "offset", 0, "UTF-8 byte offset returned as nextOffset")
		if err := parseFlags(flags, args[1:]); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil
			}
			return err
		}
		input.Kind = strings.TrimSpace(input.Kind)
		input.ID = strings.TrimSpace(input.ID)
		if input.Kind == "" || input.ID == "" {
			return errors.New("--kind and --id are required")
		}
		if input.Offset < 0 {
			return errors.New("--offset must be non-negative")
		}
		return request(dataDir, http.MethodPost, "/context/reference", token, input, out)
	default:
		return fmt.Errorf("unknown context command %q", args[0])
	}
}

func runRequest(args []string, dataDir string, in io.Reader, out, errOut io.Writer) error {
	flags := flag.NewFlagSet("lever run answer", flag.ContinueOnError)
	flags.SetOutput(errOut)
	flags.StringVar(&dataDir, "data-dir", dataDir, "Lever data directory (or LEVER_DATA_DIR)")
	var reqID, optionID, answersRaw, text string
	var allow optionalBool
	flags.StringVar(&reqID, "id", "", "Pending Request ID")
	flags.StringVar(&reqID, "request", "", "Pending Request ID (required)")
	if args[0] == "answer" {
		flags.Var(&allow, "allow", "Explicitly allow or deny a permission request")
		flags.StringVar(&text, "text", "", "Single question answer, or - for stdin")
		flags.StringVar(&answersRaw, "answers", "", "JSON questionId -> [values], or '-' for stdin")
	} else {
		allow = optionalBool{set: true, value: args[0] == "approve"}
	}
	flags.StringVar(&optionID, "option", "", "Optional native permission option ID")

	if err := parseFlags(flags, args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if reqID = strings.TrimSpace(reqID); reqID == "" {
		return errors.New("--request is required")
	}
	answers := map[string][]string{}
	if text != "" {
		if answersRaw != "" || allow.set || optionID != "" {
			return errors.New("--text cannot be combined with other answer flags")
		}
		var pending model.Request
		if err := requestDecode(context.Background(), dataDir, http.MethodGet, "/ops/request.get?id="+url.QueryEscape(reqID), callerExecutionToken(), nil, nil, 10*time.Second, &pending); err != nil {
			return err
		}
		if pending.Kind != "question" || len(pending.Questions) != 1 {
			return errors.New("--text requires a single question")
		}
		answer, err := readTextArg(text, in, 1<<20)
		if err != nil {
			return err
		}
		if strings.TrimSpace(answer) == "" {
			return errors.New("empty answer")
		}
		answers[pending.Questions[0].ID] = []string{strings.TrimSuffix(answer, "\n")}
	} else if strings.TrimSpace(answersRaw) != "" {
		if err := readJSONArg(answersRaw, in, 2<<20, &answers); err != nil {
			return fmt.Errorf("invalid --answers JSON: %w", err)
		}
	}
	if !allow.set && len(answers) == 0 {
		return errors.New("pass --allow=true or --allow=false for approval, or --answers for questions")
	}
	ans := model.Answer{Allow: allow.value || !allow.set, OptionID: strings.TrimSpace(optionID), Answers: answers}
	return request(dataDir, http.MethodPost, "/requests/"+url.PathEscape(reqID)+"/answer", callerExecutionToken(), ans, out)
}

// parseNotificationActionSpec parses '[style:]Label[=Reply text]' into a NotificationAction.
func parseNotificationActionSpec(raw string) (model.NotificationAction, error) {
	spec := strings.TrimSpace(raw)
	if spec == "" {
		return model.NotificationAction{}, errors.New("empty --action value")
	}
	labelPart, replyPart, hasEq := strings.Cut(spec, "=")
	labelPart = strings.TrimSpace(labelPart)
	replyPart = strings.TrimSpace(replyPart)

	style := ""
	if prefix, rest, ok := strings.Cut(labelPart, ":"); ok {
		switch strings.ToLower(strings.TrimSpace(prefix)) {
		case "primary", "default", "danger", "subtle":
			style = strings.ToLower(strings.TrimSpace(prefix))
			labelPart = strings.TrimSpace(rest)
		}
	}
	if labelPart == "" {
		return model.NotificationAction{}, fmt.Errorf("invalid --action %q: label is required", raw)
	}
	act := model.NotificationAction{
		Label: labelPart,
		Style: style,
	}
	if hasEq {
		act.Reply = replyPart
	}
	return act, nil
}

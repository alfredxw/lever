package cli

import (
	"bytes"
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

	"lever/internal/app"
)

func runTopic(args []string, dataDir string, in io.Reader, out, errOut io.Writer) error {
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" {
		fmt.Fprintln(out, "Usage: lever topic list [--chat <id>] [--limit <n>] [flags]")
		fmt.Fprintln(out, "       lever topic create --title <title> [--brief <markdown|->] [--request-key <key>] [--carry-context] [--run] [--working-copy <id>] [--chat <id>] [flags]")
		fmt.Fprintln(out, "       lever topic reply --session <id> --request-key <key> --text <update|->")
		fmt.Fprintln(out, "       lever topic create --json <object-or-array|-> [--chat <id>] [flags]")
		return nil
	}
	token := strings.TrimSpace(os.Getenv(executionTokenEnv))
	switch args[0] {
	case "list":
		flags := flag.NewFlagSet("lever topic list", flag.ContinueOnError)
		flags.SetOutput(errOut)
		flags.StringVar(&dataDir, "data-dir", dataDir, "Lever data directory (or LEVER_DATA_DIR)")
		var chatID string
		var limit int
		flags.StringVar(&chatID, "chat", "", "Chat ID (optional inside an active Lever execution)")
		flags.IntVar(&limit, "limit", 20, "Maximum number of topics to return (1-100)")
		if err := parseFlags(flags, args[1:]); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil
			}
			return err
		}
		chatID = strings.TrimSpace(chatID)
		if token == "" && chatID == "" {
			return errors.New("--chat is required outside an active Lever execution")
		}
		query := url.Values{}
		if chatID != "" {
			query.Set("chat", chatID)
		}
		if limit != 20 {
			query.Set("limit", strconv.Itoa(limit))
		}
		path := "/topics"
		if encoded := query.Encode(); encoded != "" {
			path += "?" + encoded
		}
		return request(dataDir, http.MethodGet, path, token, nil, out)
	case "reply":
		flags := flag.NewFlagSet("lever topic reply", flag.ContinueOnError)
		flags.SetOutput(errOut)
		var input app.TopicReplyInput
		flags.StringVar(&input.SessionID, "session", "", "Background Topic session ID from this main chat")
		flags.StringVar(&input.RequestKey, "request-key", "", "Stable key for this update")
		flags.StringVar(&input.Text, "text", "", "Update to queue in the Topic (or '-' for stdin)")
		if err := parseFlags(flags, args[1:]); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil
			}
			return err
		}
		if token == "" || input.SessionID == "" || input.RequestKey == "" {
			return errors.New("topic reply requires an active main Agent execution, --session and --request-key")
		}
		text, err := readTextArg(input.Text, in, 32<<10)
		if err != nil {
			return err
		}
		input.Text = text
		return request(dataDir, http.MethodPost, "/topics/reply", token, input, out)
	case "create":
		flags := flag.NewFlagSet("lever topic create", flag.ContinueOnError)
		flags.SetOutput(errOut)
		flags.StringVar(&dataDir, "data-dir", dataDir, "Lever data directory (or LEVER_DATA_DIR)")
		var chatID, title, brief, requestKey, workingCopyID, jsonRaw string
		var carryContext, autoRun bool
		flags.StringVar(&chatID, "chat", "", "Chat ID (required outside an active Lever execution; forbidden inside one)")
		flags.StringVar(&title, "title", "", "Single-line topic title up to 120 characters (required without --json)")
		flags.StringVar(&brief, "brief", "", "Opening markdown brief for the user to align on (or '-' / piped stdin)")
		flags.StringVar(&requestKey, "request-key", "", "Stable idempotency key; required inside an active Lever execution")
		flags.BoolVar(&carryContext, "carry-context", false, "Also hand off prior conversation history on the topic's first reply")
		flags.BoolVar(&autoRun, "run", false, "Immediately execute the topic brief in the background (up to 3 concurrent per chat)")
		flags.StringVar(&workingCopyID, "working-copy", "", "Optional working copy ID")
		flags.StringVar(&jsonRaw, "json", "", "Topic JSON object or array of objects, or '-' to read stdin")
		if err := parseFlags(flags, args[1:]); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil
			}
			return err
		}
		chatID = strings.TrimSpace(chatID)
		if strings.TrimSpace(jsonRaw) != "" {
			if title != "" || brief != "" || requestKey != "" || workingCopyID != "" || carryContext || autoRun {
				return errors.New("--json cannot be combined with --title, --brief, --request-key, --carry-context, --run, or --working-copy")
			}
			rawText, err := readTextArg(jsonRaw, in, 512<<10)
			if err != nil {
				return err
			}
			trimmed := bytes.TrimSpace([]byte(rawText))
			if len(trimmed) == 0 {
				return errors.New("expected JSON payload via --json or stdin")
			}
			if trimmed[0] == '[' {
				var items []app.TopicCreateItem
				if err := json.Unmarshal(trimmed, &items); err != nil {
					return fmt.Errorf("invalid JSON: %w", err)
				}
				if chatID != "" {
					for i := range items {
						if strings.TrimSpace(items[i].ChatID) == "" {
							items[i].ChatID = chatID
						}
					}
				}
				return request(dataDir, http.MethodPost, "/topics", token, items, out)
			}
			var item app.TopicCreateItem
			if err := json.Unmarshal(trimmed, &item); err != nil {
				return fmt.Errorf("invalid JSON: %w", err)
			}
			if chatID != "" && strings.TrimSpace(item.ChatID) == "" {
				item.ChatID = chatID
			}
			return request(dataDir, http.MethodPost, "/topics", token, item, out)
		}
		title = strings.TrimSpace(title)
		if title == "" {
			return errors.New("--title is required (or pass --json)")
		}
		briefText, err := readTextArg(brief, in, 32<<10)
		if err != nil {
			return err
		}
		requestKey = strings.TrimSpace(requestKey)
		if token != "" && chatID == "" && requestKey == "" {
			return errors.New("--request-key is required inside an active Lever execution")
		}
		if token == "" && chatID == "" {
			return errors.New("--chat is required outside an active Lever execution")
		}
		item := app.TopicCreateItem{
			ChatID:        chatID,
			Title:         title,
			Brief:         briefText,
			RequestKey:    requestKey,
			CarryContext:  carryContext,
			AutoRun:       autoRun,
			WorkingCopyID: strings.TrimSpace(workingCopyID),
		}
		return request(dataDir, http.MethodPost, "/topics", token, item, out)
	default:
		return fmt.Errorf("unknown topic command %q", args[0])
	}
}

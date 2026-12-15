package cli

import (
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

	"lever/internal/model"
)

func runLarkx(args []string, dataDir string, in io.Reader, out, errOut io.Writer) error {
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" {
		fmt.Fprintln(out, "Usage: lever larkx status [flags]")
		fmt.Fprintln(out, "       lever larkx chats [--limit <1-50>] [flags]")
		fmt.Fprintln(out, "       lever larkx search --q <query> [--limit <1-50>] [flags]")
		fmt.Fprintln(out, "       lever larkx send (--chat <chatId> | --user <userId>) [--text <text|->] [--reply-to <messageId>] [--in-thread] [--mention <userId:name>]... [--json <payload|->] [flags]")
		return nil
	}
	token := strings.TrimSpace(os.Getenv(executionTokenEnv))
	switch args[0] {
	case "status":
		flags := flag.NewFlagSet("lever larkx status", flag.ContinueOnError)
		flags.SetOutput(errOut)
		flags.StringVar(&dataDir, "data-dir", dataDir, "Lever data directory (or LEVER_DATA_DIR)")
		if err := parseFlags(flags, args[1:]); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil
			}
			return err
		}
		return request(dataDir, http.MethodGet, "/larkx/status", token, nil, out)

	case "chats":
		flags := flag.NewFlagSet("lever larkx chats", flag.ContinueOnError)
		flags.SetOutput(errOut)
		flags.StringVar(&dataDir, "data-dir", dataDir, "Lever data directory (or LEVER_DATA_DIR)")
		var limit int
		flags.IntVar(&limit, "limit", 30, "Maximum number of conversations to return (1-50)")
		if err := parseFlags(flags, args[1:]); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil
			}
			return err
		}
		q := url.Values{}
		if limit > 0 {
			q.Set("limit", strconv.Itoa(limit))
		}
		path := "/larkx/chats"
		if encoded := q.Encode(); encoded != "" {
			path += "?" + encoded
		}
		return requestWithTimeout(dataDir, http.MethodGet, path, token, nil, nil, 30*time.Second, out)

	case "search":
		flags := flag.NewFlagSet("lever larkx search", flag.ContinueOnError)
		flags.SetOutput(errOut)
		flags.StringVar(&dataDir, "data-dir", dataDir, "Lever data directory (or LEVER_DATA_DIR)")
		var queryText string
		var limit int
		flags.StringVar(&queryText, "q", "", "Name or keyword to search for")
		flags.StringVar(&queryText, "query", "", "Alias for --q")
		flags.IntVar(&limit, "limit", 20, "Maximum number of results to return (1-50)")
		if err := flags.Parse(args[1:]); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil
			}
			return err
		}
		if strings.TrimSpace(queryText) == "" && flags.NArg() > 0 {
			queryText = strings.Join(flags.Args(), " ")
		} else if flags.NArg() > 0 {
			return errors.New("expected flags after the command")
		}
		queryText = strings.TrimSpace(queryText)
		if queryText == "" {
			return errors.New("--q is required")
		}
		q := url.Values{}
		q.Set("q", queryText)
		if limit > 0 {
			q.Set("limit", strconv.Itoa(limit))
		}
		return requestWithTimeout(dataDir, http.MethodGet, "/larkx/search?"+q.Encode(), token, nil, nil, 30*time.Second, out)

	case "send":
		flags := flag.NewFlagSet("lever larkx send", flag.ContinueOnError)
		flags.SetOutput(errOut)
		flags.StringVar(&dataDir, "data-dir", dataDir, "Lever data directory (or LEVER_DATA_DIR)")
		var (
			chatID, userID, text, replyTo, rawJSON string
			inThread                               bool
			mentions                               stringList
		)
		flags.StringVar(&chatID, "chat", "", "Numeric Feishu/Lark conversation ID")
		flags.StringVar(&userID, "user", "", "Numeric Feishu/Lark user ID (opens/reuses DM chat)")
		flags.StringVar(&text, "text", "", "Message body (Markdown supported; pass '-' or pipe stdin)")
		flags.StringVar(&replyTo, "reply-to", "", "Optional numeric message ID to reply to")
		flags.BoolVar(&inThread, "in-thread", false, "When --reply-to is set, reply inside a thread instead of quoting in main chat")
		flags.Var(&mentions, "mention", "Mention a user as <userId>:<displayName> (repeatable)")
		flags.StringVar(&rawJSON, "json", "", "Optional JSON PersonalChannelSendInput payload (or '-' for stdin)")
		if err := parseFlags(flags, args[1:]); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil
			}
			return err
		}
		var payload model.PersonalChannelSendInput
		if strings.TrimSpace(rawJSON) != "" {
			if err := readJSONArg(rawJSON, in, 128<<10, &payload); err != nil {
				return err
			}
		}
		if v := strings.TrimSpace(chatID); v != "" {
			payload.ChatID = v
		}
		if v := strings.TrimSpace(userID); v != "" {
			payload.UserID = v
		}
		if v := strings.TrimSpace(replyTo); v != "" {
			payload.ReplyTo = v
		}
		if inThread {
			payload.InThread = true
		}
		if strings.TrimSpace(rawJSON) == "" || text != "" {
			body, err := readTextArg(text, in, 128<<10)
			if err != nil {
				return err
			}
			if strings.TrimSpace(body) != "" {
				payload.Text = body
			}
		}
		for _, item := range mentions {
			uid, name, ok := strings.Cut(item, ":")
			uid = strings.TrimSpace(uid)
			name = strings.TrimSpace(name)
			if !ok || uid == "" || name == "" {
				return fmt.Errorf("invalid --mention %q (expected <userId>:<displayName>)", item)
			}
			payload.Mentions = append(payload.Mentions, model.PersonalChannelMention{UserID: uid, Name: name})
		}
		if (strings.TrimSpace(payload.ChatID) == "" && strings.TrimSpace(payload.UserID) == "") ||
			(strings.TrimSpace(payload.ChatID) != "" && strings.TrimSpace(payload.UserID) != "") {
			return errors.New("provide exactly one of --chat or --user")
		}
		if strings.TrimSpace(payload.Text) == "" {
			return errors.New("--text (or stdin) is required")
		}
		return requestWithTimeout(dataDir, http.MethodPost, "/larkx/send", token, nil, payload, 45*time.Second, out)

	default:
		return fmt.Errorf("unknown larkx command %q", args[0])
	}
}

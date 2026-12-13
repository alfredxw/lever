package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"lever/internal/app"
	"lever/internal/model"
)

// ExitError carries a specific POSIX exit code for script primitives
// (0=approved/chosen, 1=denied, 2=usage, 3=timeout, 4=unreachable, 130=interrupted).
type ExitError struct {
	Code int
	Err  error
}

func (e *ExitError) Error() string {
	if e.Err == nil {
		return ""
	}
	return e.Err.Error()
}

func (e *ExitError) Unwrap() error { return e.Err }

// ExitCode extracts an explicit CLI exit code from err, defaulting to 1.
func ExitCode(err error) int {
	if err == nil {
		return 0
	}
	var ee *ExitError
	if errors.As(err, &ee) && ee.Code != 0 {
		return ee.Code
	}
	return 1
}

func isUnreachableIPC(err error) bool {
	return errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ECONNREFUSED)
}

func parseScriptOptionsCSV(raw string) []model.ScriptDecisionOption {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	var out []model.ScriptDecisionOption
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		out = append(out, model.ScriptDecisionOption{ID: part, Label: part})
	}
	return out
}

func isStdinTerminal(r io.Reader) bool {
	f, ok := r.(*os.File)
	if !ok {
		return false
	}
	info, err := f.Stat()
	return err == nil && (info.Mode()&os.ModeCharDevice) != 0
}

// reorderFlagsFirst hoists recognized flags before positional arguments so
// `lever ask "Deploy?" --options a,b --timeout 5m` works while preserving
// hyphenated positional text like `lever notify "Build" "-2 tests failed"`.
func reorderFlagsFirst(args []string, fs *flag.FlagSet, boolFlags map[string]bool) []string {
	var flags, pos []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			pos = append(pos, args[i+1:]...)
			break
		}
		if strings.HasPrefix(a, "-") && len(a) > 1 {
			trimmed := strings.TrimLeft(a, "-")
			name, _, hasEq := strings.Cut(trimmed, "=")
			if name == "h" || name == "help" || fs.Lookup(name) != nil {
				flags = append(flags, a)
				isBool := name == "h" || name == "help" || boolFlags[name]
				if !hasEq && !isBool && i+1 < len(args) {
					i++
					flags = append(flags, args[i])
				}
				continue
			}
		}
		pos = append(pos, a)
	}
	return append(flags, pos...)
}

func durationToCeilSeconds(d time.Duration) (int, error) {
	if d < 0 {
		return 0, errors.New("--timeout must be >= 0")
	}
	if d == 0 {
		return 0, nil
	}
	return max(1, int(math.Ceil(d.Seconds()))), nil
}

func callerExecutionToken() string {
	return strings.TrimSpace(os.Getenv(executionTokenEnv))
}

func runAsk(args []string, dir string, in io.Reader, out, errOut io.Writer) error {
	fs := flag.NewFlagSet("ask", flag.ContinueOnError)
	fs.SetOutput(errOut)
	fs.StringVar(&dir, "data-dir", dir, "Host data directory")
	title := fs.String("title", "", "optional card title (active agent execution)")
	body := fs.String("body", "", "optional detailed context")
	actionURL := fs.String("url", "", "optional http(s) login/action link rendered as a button (active agent execution)")
	urlLabel := fs.String("url-label", "", "optional button label for --url (active agent execution)")
	source := fs.String("source", "", "optional caller/script label")
	optionsCSV := fs.String("options", "", "comma-separated choices (omit for free-text inside an active run, or yes/no approval for scripts)")
	confirm := fs.Bool("confirm", false, "show a single confirmation button instead of text input (active agent execution)")
	confirmLabel := fs.String("confirm-label", "", "custom button label for --confirm (default: Done)")
	multiple := fs.Bool("multiple", false, "allow selecting multiple --options (active agent execution)")
	var allowCustom optionalBool
	fs.Var(&allowCustom, "allow-custom", "allow custom free-text input alongside --options (true/false)")
	placeholder := fs.String("placeholder", "", "optional input placeholder (active agent execution)")
	secret := fs.Bool("secret", false, "mask input and redact persisted value from history (active agent execution)")
	writeFile := fs.Bool("write-file", false, "save answer to a private 0600 file and print its path instead of the value (active agent execution)")
	jsonOut := fs.Bool("json", false, "emit structured JSON result (active agent execution)")
	timeout := fs.Duration("timeout", 10*time.Minute, "wait timeout (e.g. 10m, 0 for no timeout; default 0 inside an active run)")
	requireRemote := fs.Bool("require-remote", false, "fail with exit 4 if Lever is unreachable instead of falling back to TTY")
	boolFlags := map[string]bool{
		"confirm":        true,
		"multiple":       true,
		"allow-custom":   true,
		"secret":         true,
		"write-file":     true,
		"json":           true,
		"require-remote": true,
	}
	if err := fs.Parse(reorderFlagsFirst(args, fs, boolFlags)); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return &ExitError{Code: 2, Err: err}
	}
	if fs.NArg() == 0 {
		return &ExitError{Code: 2, Err: errors.New("usage: lever ask QUESTION [--title TEXT] [--body TEXT] [--url URL] [--url-label TEXT] [--secret] [--write-file] [--confirm] [--options a,b,c] [--placeholder TEXT] [--timeout 10m] [--json]")}
	}
	seen := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { seen[f.Name] = true })
	question := strings.TrimSpace(strings.Join(fs.Args(), " "))

	inAgentExecution := strings.TrimSpace(os.Getenv(agentURLEnv)) != ""
	if inAgentExecution {
		effectiveTimeout := time.Duration(0)
		if seen["timeout"] {
			effectiveTimeout = *timeout
		}
		timeoutSecs, err := durationToCeilSeconds(effectiveTimeout)
		if err != nil {
			return &ExitError{Code: 2, Err: err}
		}
		var optLabels []string
		for _, opt := range parseScriptOptionsCSV(*optionsCSV) {
			optLabels = append(optLabels, opt.Label)
		}
		input := app.RunAskInput{
			Title:          *title,
			Question:       question,
			Body:           *body,
			URL:            *actionURL,
			URLLabel:       *urlLabel,
			Options:        optLabels,
			Confirm:        *confirm,
			ConfirmLabel:   *confirmLabel,
			Multiple:       *multiple,
			Placeholder:    *placeholder,
			Secret:         *secret,
			WriteFile:      *writeFile,
			TimeoutSeconds: timeoutSecs,
		}
		if allowCustom.set {
			v := allowCustom.value
			input.AllowCustom = &v
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		reqTimeout := time.Duration(0)
		if timeoutSecs > 0 {
			reqTimeout = time.Duration(timeoutSecs+15) * time.Second
		}
		var res app.RunAskResult
		if err := requestDecode(ctx, dir, http.MethodPost, "/run/ask", callerExecutionToken(), nil, input, reqTimeout, &res); err != nil {
			if ctx.Err() != nil {
				return &ExitError{Code: 130, Err: errors.New("interrupted")}
			}
			return err
		}
		if *jsonOut {
			_ = json.NewEncoder(out).Encode(res)
		}
		switch res.Status {
		case "expired":
			return &ExitError{Code: 3, Err: errors.New("timed out waiting for response")}
		case "dismissed":
			return &ExitError{Code: 1, Err: nil}
		case "answered":
			if !res.Allow {
				return &ExitError{Code: 1, Err: nil}
			}
			if !*jsonOut {
				switch {
				case res.FilePath != "":
					fmt.Fprintln(out, res.FilePath)
				case len(res.Values) > 1:
					for _, v := range res.Values {
						fmt.Fprintln(out, v)
					}
				case res.Value != "":
					fmt.Fprintln(out, res.Value)
				}
			}
			return nil
		default:
			return &ExitError{Code: 1, Err: fmt.Errorf("unexpected status %q", res.Status)}
		}
	}

	if seen["title"] || seen["url"] || seen["url-label"] || seen["confirm"] || seen["confirm-label"] || seen["multiple"] || allowCustom.set || seen["placeholder"] || seen["secret"] || seen["write-file"] || seen["json"] {
		return &ExitError{Code: 2, Err: errors.New("--title, --url, --url-label, --confirm, --multiple, --allow-custom, --placeholder, --secret, --write-file, and --json require an active Lever agent execution")}
	}
	options := parseScriptOptionsCSV(*optionsCSV)
	timeoutSecs, err := durationToCeilSeconds(*timeout)
	if err != nil {
		return &ExitError{Code: 2, Err: err}
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var decision model.ScriptDecision
	reqTimeout := time.Duration(0)
	if timeoutSecs > 0 {
		reqTimeout = time.Duration(timeoutSecs+15) * time.Second
	}
	err = requestDecode(ctx, dir, "POST", "/script/ask", callerExecutionToken(), nil, model.ScriptDecisionInput{
		Kind:           "ask",
		Title:          question,
		Body:           *body,
		Source:         *source,
		Options:        options,
		TimeoutSeconds: timeoutSecs,
	}, reqTimeout, &decision)
	if err != nil {
		if ctx.Err() != nil {
			return &ExitError{Code: 130, Err: errors.New("interrupted")}
		}
		if isUnreachableIPC(err) {
			if !*requireRemote && isStdinTerminal(in) {
				return askInteractiveTTY(question, *body, options, in, out, errOut)
			}
			return &ExitError{Code: 4, Err: err}
		}
		return err
	}

	switch decision.Status {
	case "expired":
		return &ExitError{Code: 3, Err: errors.New("timed out waiting for response")}
	case "withdrawn":
		return &ExitError{Code: 130, Err: errors.New("request withdrawn")}
	case "answered":
		if decision.Allow != nil && !*decision.Allow {
			return &ExitError{Code: 1, Err: nil}
		}
		if len(options) > 0 {
			if decision.Selected == "" {
				return &ExitError{Code: 1, Err: nil}
			}
			fmt.Fprintln(out, decision.Selected)
		}
		return nil
	default:
		return &ExitError{Code: 1, Err: fmt.Errorf("unexpected status %q", decision.Status)}
	}
}

func askInteractiveTTY(question, body string, options []model.ScriptDecisionOption, in io.Reader, out, errOut io.Writer) error {
	fmt.Fprintln(errOut, question)
	if body != "" {
		fmt.Fprintln(errOut, body)
	}
	reader := bufio.NewReader(in)
	if len(options) == 0 {
		fmt.Fprint(errOut, "Approve? [y/N]: ")
		line, err := reader.ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		ans := strings.ToLower(strings.TrimSpace(line))
		if ans == "y" || ans == "yes" {
			return nil
		}
		return &ExitError{Code: 1, Err: nil}
	}
	for i, opt := range options {
		fmt.Fprintf(errOut, "  %d) %s\n", i+1, opt.Label)
	}
	fmt.Fprintf(errOut, "Select [1-%d]: ", len(options))
	line, err := reader.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	choice := strings.TrimSpace(line)
	if idx, err := strconv.Atoi(choice); err == nil && idx >= 1 && idx <= len(options) {
		fmt.Fprintln(out, options[idx-1].ID)
		return nil
	}
	for _, opt := range options {
		if strings.EqualFold(opt.ID, choice) || strings.EqualFold(opt.Label, choice) {
			fmt.Fprintln(out, opt.ID)
			return nil
		}
	}
	return &ExitError{Code: 1, Err: nil}
}

func runNotify(args []string, dir string, out, errOut io.Writer) error {
	fs := flag.NewFlagSet("notify", flag.ContinueOnError)
	fs.SetOutput(errOut)
	fs.StringVar(&dir, "data-dir", dir, "Host data directory")
	isErr := fs.Bool("error", false, "mark notification as an error alert")
	strict := fs.Bool("strict", false, "return non-zero exit code if Lever is unreachable")
	if err := fs.Parse(reorderFlagsFirst(args, fs, map[string]bool{"error": true, "strict": true})); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return &ExitError{Code: 2, Err: err}
	}
	if fs.NArg() < 1 {
		return &ExitError{Code: 2, Err: errors.New("usage: lever notify TITLE [BODY] [--error] [--strict]")}
	}
	title := fs.Arg(0)
	body := ""
	if fs.NArg() > 1 {
		body = strings.Join(fs.Args()[1:], " ")
	}
	severity := "info"
	if *isErr {
		severity = "error"
	}
	tok := callerExecutionToken()
	ctx := context.Background()
	if tok == "" {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
	}
	var notice model.ScriptNotification
	err := requestDecode(ctx, dir, "POST", "/script/notify", tok, nil, map[string]string{
		"title":    title,
		"body":     body,
		"severity": severity,
	}, 10*time.Second, &notice)
	if err != nil {
		if !*strict && isUnreachableIPC(err) {
			return nil
		}
		if isUnreachableIPC(err) {
			return &ExitError{Code: 4, Err: err}
		}
		return err
	}
	return json.NewEncoder(out).Encode(notice)
}

func runDecision(args []string, dir string, in io.Reader, out, errOut io.Writer) error {
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" || args[0] == "help" {
		fmt.Fprintln(out, "lever decision raise|get|list|withdraw [flags]")
		return nil
	}
	op := args[0]
	args = args[1:]
	tok := callerExecutionToken()
	ctx := context.Background()
	if tok == "" || op == "get" || op == "list" {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
	}

	switch op {
	case "raise":
		fs := flag.NewFlagSet("decision raise", flag.ContinueOnError)
		fs.SetOutput(errOut)
		fs.StringVar(&dir, "data-dir", dir, "Host data directory")
		filePath := fs.String("file", "", "JSON decision payload file (or '-' for stdin)")
		ref := fs.String("ref", "", "idempotency key")
		title := fs.String("title", "", "decision title")
		body := fs.String("body", "", "decision details")
		source := fs.String("source", "", "caller/script label")
		optionsCSV := fs.String("options", "", "comma-separated option labels")
		timeout := fs.Duration("timeout", 0, "optional expiry duration")
		if err := fs.Parse(reorderFlagsFirst(args, fs, nil)); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil
			}
			return &ExitError{Code: 2, Err: err}
		}
		timeoutSecs, err := durationToCeilSeconds(*timeout)
		if err != nil {
			return &ExitError{Code: 2, Err: err}
		}
		var payload model.ScriptDecisionInput
		if *filePath != "" {
			var raw []byte
			if *filePath == "-" {
				raw, err = io.ReadAll(io.LimitReader(in, 256*1024))
			} else {
				raw, err = os.ReadFile(*filePath)
			}
			if err != nil {
				return &ExitError{Code: 2, Err: err}
			}
			if err := json.Unmarshal(raw, &payload); err != nil {
				return &ExitError{Code: 2, Err: fmt.Errorf("parse decision JSON: %w", err)}
			}
		}
		if *ref != "" {
			payload.Ref = *ref
		}
		if *title != "" {
			payload.Title = *title
		}
		if *body != "" {
			payload.Body = *body
		}
		if *source != "" {
			payload.Source = *source
		}
		if *optionsCSV != "" {
			payload.Options = parseScriptOptionsCSV(*optionsCSV)
		}
		if timeoutSecs > 0 {
			payload.TimeoutSeconds = timeoutSecs
		}
		payload.Kind = "decision"
		var created model.ScriptDecision
		if err := requestDecode(ctx, dir, "POST", "/script/decisions", tok, nil, payload, 15*time.Second, &created); err != nil {
			if isUnreachableIPC(err) {
				return &ExitError{Code: 4, Err: err}
			}
			return err
		}
		return json.NewEncoder(out).Encode(created)

	case "get":
		fs := flag.NewFlagSet("decision get", flag.ContinueOnError)
		fs.SetOutput(errOut)
		fs.StringVar(&dir, "data-dir", dir, "Host data directory")
		if err := fs.Parse(reorderFlagsFirst(args, fs, nil)); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil
			}
			return &ExitError{Code: 2, Err: err}
		}
		if fs.NArg() != 1 {
			return &ExitError{Code: 2, Err: errors.New("usage: lever decision get ID_OR_REF")}
		}
		var d model.ScriptDecision
		if err := requestDecode(ctx, dir, "GET", "/script/decisions/"+url.PathEscape(fs.Arg(0)), tok, nil, nil, 15*time.Second, &d); err != nil {
			return err
		}
		return json.NewEncoder(out).Encode(d)

	case "list":
		fs := flag.NewFlagSet("decision list", flag.ContinueOnError)
		fs.SetOutput(errOut)
		fs.StringVar(&dir, "data-dir", dir, "Host data directory")
		status := fs.String("status", "pending", "pending, answered, withdrawn, expired, or all")
		if err := fs.Parse(reorderFlagsFirst(args, fs, nil)); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil
			}
			return &ExitError{Code: 2, Err: err}
		}
		var list []model.ScriptDecision
		if err := requestDecode(ctx, dir, "GET", "/script/decisions?status="+url.QueryEscape(*status), tok, nil, nil, 15*time.Second, &list); err != nil {
			return err
		}
		return json.NewEncoder(out).Encode(list)

	case "withdraw":
		fs := flag.NewFlagSet("decision withdraw", flag.ContinueOnError)
		fs.SetOutput(errOut)
		fs.StringVar(&dir, "data-dir", dir, "Host data directory")
		if err := fs.Parse(reorderFlagsFirst(args, fs, nil)); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil
			}
			return &ExitError{Code: 2, Err: err}
		}
		if fs.NArg() != 1 {
			return &ExitError{Code: 2, Err: errors.New("usage: lever decision withdraw ID_OR_REF")}
		}
		var d model.ScriptDecision
		if err := requestDecode(ctx, dir, "POST", "/script/decisions/"+url.PathEscape(fs.Arg(0))+"/withdraw", tok, nil, nil, 15*time.Second, &d); err != nil {
			return err
		}
		return json.NewEncoder(out).Encode(d)

	default:
		return &ExitError{Code: 2, Err: fmt.Errorf("unknown decision command %q", op)}
	}
}

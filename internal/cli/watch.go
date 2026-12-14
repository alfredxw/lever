package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"lever/internal/app"
)

func parseWatchDeliver(raw string) (deliver bool, set bool, err error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "":
		return false, false, nil
	case "local", "lever":
		return false, true, nil
	case "channel":
		return true, true, nil
	default:
		return false, false, fmt.Errorf("invalid --deliver %q (use local or channel)", raw)
	}
}

func runWatch(args []string, dataDir string, in io.Reader, out, errOut io.Writer) error {
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" {
		fmt.Fprintln(out, "Usage: lever watch list [flags]")
		fmt.Fprintln(out, "       lever watch create --prompt <text|-> [--name <name>] [--interval <minutes>] [--ttl <dur>] [--check <cmd>] [--check-timeout <sec>] [--notify actionable|always|silent] [--deliver local|channel] [--after-finish=true|false]")
		fmt.Fprintln(out, "       lever watch update --id <id> [--name <name>] [--prompt <text|->] [--interval <minutes>] [--ttl <dur>] [--check <cmd> | --clear-check] [--check-timeout <sec>] [--notify actionable|always|silent] [--deliver local|channel] [--after-finish=true|false]")
		fmt.Fprintln(out, "       lever watch pause|resume|stop --id <id> [flags]")
		return nil
	}
	token := strings.TrimSpace(os.Getenv(executionTokenEnv))
	switch args[0] {
	case "list":
		flags := flag.NewFlagSet("lever watch list", flag.ContinueOnError)
		flags.SetOutput(errOut)
		flags.StringVar(&dataDir, "data-dir", dataDir, "Lever data directory (or LEVER_DATA_DIR)")
		if err := parseFlags(flags, args[1:]); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil
			}
			return err
		}
		return request(dataDir, http.MethodGet, "/watches", token, nil, out)

	case "create":
		flags := flag.NewFlagSet("lever watch create", flag.ContinueOnError)
		flags.SetOutput(errOut)
		flags.StringVar(&dataDir, "data-dir", dataDir, "Lever data directory (or LEVER_DATA_DIR)")
		var name, prompt, checkCmd, notifyPolicy, deliver string
		var interval, checkTimeout int
		var ttl time.Duration
		var expiresAt int64
		var afterFinish optionalBool
		flags.StringVar(&name, "name", "", "Watch display name (defaults to current session title)")
		flags.StringVar(&prompt, "prompt", "", "Instructions executed when a watch cycle wakes this session (or '-' / stdin)")
		flags.IntVar(&interval, "interval", 3, "Interval between checks in minutes (default 3)")
		flags.DurationVar(&ttl, "ttl", 0, "Auto-expiration duration from now (e.g. 4h, 30m; default 4h, max 168h)")
		flags.Int64Var(&expiresAt, "expires-at", 0, "Optional Unix timestamp (seconds) to auto-pause")
		flags.StringVar(&checkCmd, "check", "", "Optional zero-token pre-run shell command (exit 0=wake, 2=skip, other=fail; requires user approval)")
		flags.IntVar(&checkTimeout, "check-timeout", 0, "Pre-run check timeout in seconds (default 30, max 300)")
		flags.StringVar(&notifyPolicy, "notify", "actionable", "Notification policy: actionable (default), always, or silent")
		flags.StringVar(&deliver, "deliver", "local", "Alert delivery for channel sessions: local (default, Lever only) or channel (opt-in reply to channel)")
		flags.Var(&afterFinish, "after-finish", "Measure interval from previous completion (default true)")
		if err := parseFlags(flags, args[1:]); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil
			}
			return err
		}
		deliverToChannel, _, err := parseWatchDeliver(deliver)
		if err != nil {
			return err
		}
		promptText, err := readTextArg(prompt, in, 32<<10)
		if err != nil {
			return err
		}
		if strings.TrimSpace(promptText) == "" {
			return errors.New("--prompt is required")
		}
		payload := app.WatchCreateInput{
			Name:                 strings.TrimSpace(name),
			Prompt:               strings.TrimSpace(promptText),
			IntervalMinutes:      interval,
			ExpiresAt:            expiresAt,
			PreRunCommand:        strings.TrimSpace(checkCmd),
			PreRunTimeoutSeconds: checkTimeout,
			NotifyPolicy:         strings.TrimSpace(notifyPolicy),
			DeliverToChannel:     deliverToChannel,
		}
		if ttl > 0 {
			mins := int((ttl + time.Minute - 1) / time.Minute)
			payload.TTLMinutes = mins
		} else if ttl < 0 {
			return errors.New("--ttl must be positive")
		}
		if afterFinish.set {
			v := afterFinish.value
			payload.AfterFinish = &v
		}
		timeout := 15 * time.Second
		if payload.PreRunCommand != "" {
			// Creating a pre-run hook may pause on an interactive user approval card.
			timeout = 0
		}
		return requestWithTimeout(dataDir, http.MethodPost, "/watches", token, nil, payload, timeout, out)

	case "update":
		flags := flag.NewFlagSet("lever watch update", flag.ContinueOnError)
		flags.SetOutput(errOut)
		flags.StringVar(&dataDir, "data-dir", dataDir, "Lever data directory (or LEVER_DATA_DIR)")
		var id, name, prompt, checkCmd, notifyPolicy, deliver string
		var interval, checkTimeout int
		var ttl time.Duration
		var expiresAt int64
		var clearCheck bool
		var afterFinish optionalBool
		flags.StringVar(&id, "id", "", "Watch ID (required)")
		flags.StringVar(&name, "name", "", "Updated display name")
		flags.StringVar(&prompt, "prompt", "", "Updated prompt (or '-' / stdin)")
		flags.IntVar(&interval, "interval", 0, "Updated interval in minutes")
		flags.DurationVar(&ttl, "ttl", 0, "Updated auto-expiration duration from now")
		flags.Int64Var(&expiresAt, "expires-at", 0, "Updated Unix timestamp (seconds) to auto-pause")
		flags.StringVar(&checkCmd, "check", "", "Updated pre-run shell command (requires user approval if changed)")
		flags.BoolVar(&clearCheck, "clear-check", false, "Remove the pre-run check command")
		flags.IntVar(&checkTimeout, "check-timeout", 0, "Updated pre-run check timeout in seconds")
		flags.StringVar(&notifyPolicy, "notify", "", "Updated notification policy: actionable, always, or silent")
		flags.StringVar(&deliver, "deliver", "", "Updated alert delivery for channel sessions: local or channel")
		flags.Var(&afterFinish, "after-finish", "Measure interval from previous completion (true/false)")
		if err := parseFlags(flags, args[1:]); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil
			}
			return err
		}
		deliverToChannel, deliverSet, err := parseWatchDeliver(deliver)
		if err != nil {
			return err
		}
		if id = strings.TrimSpace(id); id == "" {
			return errors.New("--id is required")
		}
		if clearCheck && strings.TrimSpace(checkCmd) != "" {
			return errors.New("pass either --clear-check or --check, not both")
		}
		payload := app.WatchUpdateInput{}
		if strings.TrimSpace(name) != "" {
			v := strings.TrimSpace(name)
			payload.Name = &v
		}
		if prompt != "" {
			text, err := readTextArg(prompt, in, 32<<10)
			if err != nil {
				return err
			}
			v := strings.TrimSpace(text)
			payload.Prompt = &v
		}
		if interval > 0 {
			payload.IntervalMinutes = &interval
		}
		if ttl > 0 {
			mins := int((ttl + time.Minute - 1) / time.Minute)
			payload.TTLMinutes = &mins
		} else if ttl < 0 {
			return errors.New("--ttl must be positive")
		}
		if expiresAt > 0 {
			payload.ExpiresAt = &expiresAt
		}
		if afterFinish.set {
			v := afterFinish.value
			payload.AfterFinish = &v
		}
		if clearCheck {
			payload.ClearPreRun = true
		} else if strings.TrimSpace(checkCmd) != "" {
			v := strings.TrimSpace(checkCmd)
			payload.PreRunCommand = &v
		}
		if checkTimeout > 0 {
			payload.PreRunTimeoutSeconds = &checkTimeout
		}
		if strings.TrimSpace(notifyPolicy) != "" {
			v := strings.TrimSpace(notifyPolicy)
			payload.NotifyPolicy = &v
		}
		if deliverSet {
			payload.DeliverToChannel = &deliverToChannel
		}
		timeout := 15 * time.Second
		if payload.PreRunCommand != nil && *payload.PreRunCommand != "" {
			timeout = 0
		}
		return requestWithTimeout(dataDir, http.MethodPatch, "/watches/"+url.PathEscape(id), token, nil, payload, timeout, out)

	case "pause", "resume":
		enabled := args[0] == "resume"
		flags := flag.NewFlagSet("lever watch "+args[0], flag.ContinueOnError)
		flags.SetOutput(errOut)
		flags.StringVar(&dataDir, "data-dir", dataDir, "Lever data directory (or LEVER_DATA_DIR)")
		var id string
		flags.StringVar(&id, "id", "", "Watch ID (required)")
		if err := parseFlags(flags, args[1:]); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil
			}
			return err
		}
		if id = strings.TrimSpace(id); id == "" {
			return errors.New("--id is required")
		}
		return request(dataDir, http.MethodPatch, "/watches/"+url.PathEscape(id), token, app.WatchUpdateInput{Enabled: &enabled}, out)

	case "stop":
		flags := flag.NewFlagSet("lever watch stop", flag.ContinueOnError)
		flags.SetOutput(errOut)
		flags.StringVar(&dataDir, "data-dir", dataDir, "Lever data directory (or LEVER_DATA_DIR)")
		var id string
		flags.StringVar(&id, "id", "", "Watch ID (required)")
		if err := parseFlags(flags, args[1:]); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil
			}
			return err
		}
		if id = strings.TrimSpace(id); id == "" {
			return errors.New("--id is required")
		}
		return request(dataDir, http.MethodDelete, "/watches/"+url.PathEscape(id), token, nil, out)

	default:
		return fmt.Errorf("unknown watch command %q", args[0])
	}
}

// Package cli handles commands shared by the desktop and server binaries.
package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"lever/internal/localipc"
	"lever/internal/model"
)

const (
	executionTokenEnv = "LEVER_EXECUTION_TOKEN"
	agentURLEnv       = "LEVER_AGENT_URL"
)

var UsageText = workspaceHelp(`Usage: lever [server flags]
       lever serve [--listen HOST:PORT] [--advertise HOST:PORT] [--stdio] [--json]
       lever version [--json|--short]
       lever agent list|get|create|update [flags]
       lever project list|get|create|update|delete [flags]
       lever providers list|models [flags]
       lever chat list|create|send [flags]
       lever topic list|create [flags]
       lever evidence list|set|remove [flags]
       lever run get|wait|stop|pause|resume|answer|notify|silence [flags]
       lever watch list|create|update|pause|resume|stop [flags]
       lever context find|read|ref [flags]
       lever memory read|append|replace|utterances|suggest [flags]
       lever resources list|query|read [flags]
       lever larkx status|chats|search|send [flags]
       lever browser attach
       lever task complete [flags]
       lever transfer list|send|fetch [flags]
       lever automations list|get|create|update|enable|disable|archive|run|history|emit|import-codex [flags]
       lever issues list|get|create|update|delete|dispatch [flags]
       lever task-sources types|list|get|create|update|enable|disable|sync|delete|inspect|preview|lark-preview [flags]
       lever notes list|get|create|update|append [flags]
       lever events tail [flags]
       lever ask QUESTION [--url URL] [--secret] [--write-file] [--confirm] [--options a,b,c] [--timeout 10m] [flags]
       lever notify TITLE [BODY] [--error] [--strict] [flags]
       lever decision raise|get|list|withdraw [flags]
       lever remote relay|cloud|bootstrap|ssh|trusted|trust|untrust|delegation|pair|ticket|status|devices|peers|forget-peer|access|agents|browse-roots|lan|inbox|accept|decline|unpair|expose|forward|ssh-proxy|cp [flags]
       lever request approve|deny|answer [flags]`)

func Run(args []string, dataDir string, out, errOut io.Writer) (bool, error) {
	return RunWithInput(args, dataDir, os.Stdin, out, errOut)
}

func RunWithInput(args []string, dataDir string, in io.Reader, out, errOut io.Writer) (bool, error) {
	if len(args) == 0 {
		return false, nil
	}
	if handled, err := workspaceCommand(args, dataDir, in, out, errOut); handled {
		return true, err
	}
	switch args[0] {
	case "browser":
		if len(args) != 2 || args[1] != "attach" {
			return true, errors.New("usage: lever browser attach")
		}
		return true, request(dataDir, http.MethodPost, "/browser/attach", strings.TrimSpace(os.Getenv(executionTokenEnv)), nil, out)
	case "remote":
		return true, runRemote(args[1:], dataDir, in, out, errOut)
	case "agent":
		return true, runAgent(args[1:], dataDir, in, out, errOut)
	case "project", "projects":
		return true, runProject(args[1:], dataDir, in, out, errOut)
	case "providers":
		return true, runProviders(args[1:], dataDir, out, errOut)
	case "automations":
		return true, runAutomations(args[1:], dataDir, in, out, errOut)
	case "chat":
		return true, runChat(args[1:], dataDir, in, out, errOut)
	case "topic":
		return true, runTopic(args[1:], dataDir, in, out, errOut)
	case "evidence":
		return true, runEvidence(args[1:], dataDir, out, errOut)
	case "run":
		return true, runRun(args[1:], dataDir, in, out, errOut)
	case "watch":
		return true, runWatch(args[1:], dataDir, in, out, errOut)
	case "context":
		return true, runContext(args[1:], dataDir, out, errOut)
	case "memory":
		return true, runMemory(args[1:], dataDir, in, out, errOut)
	case "resources":
		return true, runPluginResources(args[1:], dataDir, in, out, errOut)
	case "larkx":
		return true, runLarkx(args[1:], dataDir, in, out, errOut)
	case "task":
		return true, runTask(args[1:], dataDir, out, errOut)
	case "transfer":
		return true, runTransfer(args[1:], dataDir, out, errOut)
	case "issues":
		return true, runIssues(args[1:], dataDir, out, errOut, false)
	case "work-items":
		return true, runIssues(args[1:], dataDir, out, errOut, true)
	case "task-sources":
		return true, runTaskSources(args[1:], dataDir, in, out, errOut, "task-sources")
	case "sources":
		return true, runTaskSources(args[1:], dataDir, in, out, errOut, "sources")
	case "notes":
		return true, runNotes(args[1:], dataDir, in, out, errOut)
	case "events":
		return true, runEvents(args[1:], dataDir, out, errOut)
	case "ask":
		return true, runAsk(args[1:], dataDir, in, out, errOut)
	case "notify":
		return true, runNotify(args[1:], dataDir, out, errOut)
	case "decision":
		return true, runDecision(args[1:], dataDir, in, out, errOut)
	default:
		return false, nil
	}
}

type stringList []string

func (s *stringList) String() string { return strings.Join(*s, ",") }
func (s *stringList) Set(value string) error {
	value = strings.TrimSpace(value)
	if value != "" {
		*s = append(*s, value)
	}
	return nil
}

type optionalBool struct {
	set   bool
	value bool
}

func (b *optionalBool) String() string {
	if !b.set {
		return ""
	}
	if b.value {
		return "true"
	}
	return "false"
}
func (b *optionalBool) IsBoolFlag() bool { return true }
func (b *optionalBool) Set(raw string) error {
	b.set = true
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "true", "1", "yes":
		b.value = true
		return nil
	case "false", "0", "no":
		b.value = false
		return nil
	default:
		return fmt.Errorf("invalid boolean value %q", raw)
	}
}

type selectionFlags struct {
	provider   string
	model      string
	effort     string
	permission string
	fast       optionalBool
	speed      string
}

func (f *selectionFlags) register(fs *flag.FlagSet) {
	fs.StringVar(&f.provider, "provider", "", "Runtime provider ID override")
	fs.StringVar(&f.model, "model", "", "Model ID override")
	fs.StringVar(&f.effort, "effort", "", "Reasoning effort override (e.g. low, medium, high, xhigh, max)")
	fs.StringVar(&f.permission, "permission", "", "Permission policy override (e.g. ask, auto_review, accept_edits, full_access)")
	fs.Var(&f.fast, "fast", "Enable fast mode (true/false)")
	fs.StringVar(&f.speed, "speed", "", "Speed mode override (standard, fast, ultrafast)")
}

func (f *selectionFlags) toSelection() *model.Selection {
	speed := strings.TrimSpace(f.speed)
	sel := model.Selection{
		Provider:   strings.TrimSpace(f.provider),
		Model:      strings.TrimSpace(f.model),
		Effort:     strings.TrimSpace(f.effort),
		Permission: strings.TrimSpace(f.permission),
		Fast:       f.fast.set && f.fast.value,
		Speed:      speed,
	}
	if sel == (model.Selection{}) && !f.fast.set && speed == "" {
		return nil
	}
	if normalized, ok := model.NormalizeSpeed(speed); ok {
		if speed != "" {
			sel.Speed = normalized
			sel.Fast = normalized == model.SpeedFast
		} else if sel.Fast {
			sel.Speed = model.SpeedFast
		}
	}
	return &sel
}

func parseFlags(flags *flag.FlagSet, args []string) error {
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("expected flags after the command")
	}
	return nil
}

func readTextArg(value string, in io.Reader, limit int64) (string, error) {
	if value != "" && value != "-" {
		return value, nil
	}
	if in == nil {
		return "", nil
	}
	if value == "" {
		if file, ok := in.(*os.File); ok {
			if info, err := file.Stat(); err == nil && info.Mode()&os.ModeCharDevice != 0 {
				return "", nil
			}
		}
	}
	raw, err := io.ReadAll(io.LimitReader(in, limit+1))
	if err != nil {
		return "", err
	}
	if int64(len(raw)) > limit {
		return "", fmt.Errorf("input exceeds %d bytes", limit)
	}
	return string(raw), nil
}

func readJSONArg(raw string, in io.Reader, limit int64, dst any) error {
	text, err := readTextArg(raw, in, limit)
	if err != nil {
		return err
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return errors.New("expected JSON payload via --json or stdin")
	}
	dec := json.NewDecoder(strings.NewReader(text))
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("invalid JSON: %w", err)
	}
	return nil
}

type operatorRoundTripper struct {
	base    http.RoundTripper
	dataDir string
}

func (t operatorRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Header.Get("Authorization") == "" && strings.TrimSpace(os.Getenv(executionTokenEnv)) == "" {
		if op := localipc.ReadOperatorToken(t.dataDir); op != "" {
			clone := req.Clone(req.Context())
			clone.Header.Set(localipc.OperatorHeader, op)
			req = clone
		}
	}
	return t.base.RoundTrip(req)
}

func ipcClient(dataDir string, timeout time.Duration) http.Client {
	return http.Client{
		Timeout:       timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport: operatorRoundTripper{
			dataDir: dataDir,
			base: &http.Transport{
				DisableKeepAlives: true,
				DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
					return localipc.Dial(ctx, dataDir)
				},
			},
		},
	}
}

func agentEndpointURL(rawBase, path string) (string, error) {
	u, err := url.Parse(rawBase)
	if err != nil || u.Scheme != "http" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Port() == "" {
		return "", errors.New("invalid LEVER_AGENT_URL")
	}
	host := u.Hostname()
	if ip := net.ParseIP(host); (ip == nil || !ip.IsLoopback()) && !strings.EqualFold(host, "localhost") {
		return "", errors.New("LEVER_AGENT_URL must target a loopback address")
	}
	return strings.TrimRight(rawBase, "/") + path, nil
}

func request(dataDir, method, path, token string, input any, out io.Writer) error {
	return requestWithTimeout(dataDir, method, path, token, nil, input, 10*time.Second, out)
}

func requestWithHeaders(dataDir, method, path, token string, headers map[string]string, input any, out io.Writer) error {
	return requestWithTimeout(dataDir, method, path, token, headers, input, 10*time.Second, out)
}

func requestWithTimeout(dataDir, method, path, token string, headers map[string]string, input any, timeout time.Duration, out io.Writer) error {
	raw, err := requestRaw(context.Background(), dataDir, method, path, token, headers, input, timeout)
	if err != nil {
		return err
	}
	if out == nil {
		return nil
	}
	return json.NewEncoder(out).Encode(raw)
}

func requestDecode(ctx context.Context, dataDir, method, path, token string, headers map[string]string, input any, timeout time.Duration, dst any) error {
	raw, err := requestRaw(ctx, dataDir, method, path, token, headers, input, timeout)
	if err != nil {
		return err
	}
	if dst == nil {
		return nil
	}
	return json.Unmarshal(raw, dst)
}

var errWaitTimeout = errors.New("wait timed out")

func requestRaw(ctx context.Context, dataDir, method, path, token string, headers map[string]string, input any, timeout time.Duration) (json.RawMessage, error) {
	var body io.Reader
	contentType := "application/json"
	if upload, ok := input.(*messageUpload); ok {
		body = upload
		contentType = upload.contentType
	} else if input != nil {
		data, err := json.Marshal(input)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(data)
	}
	if token != "" && method != http.MethodGet && path != "/run/ask" && path != "/script/ask" {
		// Control-plane CLI writes inside an active execution may pause on an
		// interactive user approval card; do not cut them off with a short timeout.
		timeout = 0
	}
	targetURL := "http://lever" + path
	var client http.Client
	if agentBase := strings.TrimSpace(os.Getenv(agentURLEnv)); agentBase != "" {
		if token == "" {
			token = strings.TrimSpace(os.Getenv(executionTokenEnv))
		}
		if token == "" {
			return nil, errors.New("Lever: LEVER_EXECUTION_TOKEN is required when LEVER_AGENT_URL is set")
		}
		if method != http.MethodGet && path != "/run/ask" && path != "/script/ask" {
			timeout = 0
		}
		resolved, err := agentEndpointURL(agentBase, path)
		if err != nil {
			return nil, err
		}
		targetURL = resolved
		client = http.Client{
			Timeout:       timeout,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
			Transport:     &http.Transport{DisableKeepAlives: true},
		}
	} else {
		client = ipcClient(dataDir, timeout)
	}
	req, err := http.NewRequestWithContext(ctx, method, targetURL, body)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", contentType)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	res, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("connect to the running Lever instance for %q: %w", dataDir, err)
	}
	defer res.Body.Close()
	decoder := json.NewDecoder(res.Body)
	if res.StatusCode != http.StatusOK {
		var payload struct{ Error string }
		if decoder.Decode(&payload) == nil && payload.Error != "" {
			if res.StatusCode == http.StatusRequestTimeout && strings.Contains(path, "/wait") {
				return nil, fmt.Errorf("%w: %s", errWaitTimeout, payload.Error)
			}
			return nil, fmt.Errorf("Lever: %s", payload.Error)
		}
		return nil, fmt.Errorf("Lever: %s", res.Status)
	}
	var result json.RawMessage
	if err := decoder.Decode(&result); err != nil {
		return nil, err
	}
	return result, nil
}

func requestStream(ctx context.Context, dataDir, path, token string, out io.Writer) error {
	targetURL := "http://lever" + path
	var client http.Client
	if agentBase := strings.TrimSpace(os.Getenv(agentURLEnv)); agentBase != "" {
		if token == "" {
			token = strings.TrimSpace(os.Getenv(executionTokenEnv))
		}
		if token == "" {
			return errors.New("Lever: LEVER_EXECUTION_TOKEN is required when LEVER_AGENT_URL is set")
		}
		resolved, err := agentEndpointURL(agentBase, path)
		if err != nil {
			return err
		}
		targetURL = resolved
		client = http.Client{
			Timeout:       0,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
			Transport:     &http.Transport{DisableKeepAlives: true},
		}
	} else {
		client = ipcClient(dataDir, 0)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("connect to the running Lever instance for %q: %w", dataDir, err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		var payload struct{ Error string }
		if json.NewDecoder(res.Body).Decode(&payload) == nil && payload.Error != "" {
			return fmt.Errorf("Lever: %s", payload.Error)
		}
		return fmt.Errorf("Lever: %s", res.Status)
	}
	_, err = io.Copy(out, res.Body)
	return err
}

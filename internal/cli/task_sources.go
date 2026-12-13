package cli

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"lever/internal/model"
)

const taskSourceRequestTimeout = 65 * time.Second

func resolveTaskSourcePlugin(pluginID, contributionID string) (string, string) {
	pluginID = strings.TrimSpace(pluginID)
	contributionID = strings.TrimSpace(contributionID)
	if contributionID == "" {
		if left, right, ok := strings.Cut(pluginID, "/"); ok {
			pluginID = strings.TrimSpace(left)
			contributionID = strings.TrimSpace(right)
		}
	}
	switch pluginID {
	case "github":
		pluginID = "lever.github"
		if contributionID == "" {
			contributionID = "github"
		}
	case "lever.github":
		if contributionID == "" {
			contributionID = "github"
		}
	case "lark-todos":
		pluginID = "lever.lark-todos"
		if contributionID == "" {
			contributionID = "lark-todos"
		}
	case "lever.lark-todos":
		if contributionID == "" {
			contributionID = "lark-todos"
		}
	case "":
		switch contributionID {
		case "github":
			pluginID = "lever.github"
		case "lark-todos":
			pluginID = "lever.lark-todos"
		}
	}
	return pluginID, contributionID
}

func runTaskSources(args []string, dataDir string, in io.Reader, out, errOut io.Writer, cmdName string) error {
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" {
		fmt.Fprintf(out, "Usage: lever %s types [flags]\n", cmdName)
		fmt.Fprintf(out, "       lever %s list [--plugin <id>] [--contribution <id>] [--enabled=true|false] [flags]\n", cmdName)
		fmt.Fprintf(out, "       lever %s get --id <id> [flags]\n", cmdName)
		fmt.Fprintf(out, "       lever %s create --plugin <id> [--contribution <id>] [--target <target>] [--name <name>] [--sync-kind issue|pr|both] [--intake-mode triage|todo|auto_assign] [--default-agent <id>] [--auto-queue=true|false] [--safe-plan-only=true|false] [--config <json|->] [--lark-scope <json|->] [--json <payload|->] [flags]\n", cmdName)
		fmt.Fprintf(out, "       lever %s update --id <id> [--name <name>] [--enabled=true|false] [--sync-kind issue|pr|both] [--intake-mode triage|todo|auto_assign] [--default-agent <id>] [--auto-queue=true|false] [--safe-plan-only=true|false] [--config <json|->] [--lark-scope <json|->] [--json <payload|->] [flags]\n", cmdName)
		fmt.Fprintf(out, "       lever %s enable|disable|sync|delete --id <id> [flags]\n", cmdName)
		fmt.Fprintf(out, "       lever %s inspect [--id <sourceId>] [--plugin <id>] [--contribution <id>] [--config <json|->] [--search-field <key>] [--search-query <q>] [--refresh] [--json <payload|->] [flags]\n", cmdName)
		fmt.Fprintf(out, "       lever %s preview [--id <sourceId>] [--plugin <id>] [--contribution <id>] [--config <json|->] [--refresh] [--json <payload|->] [flags]\n", cmdName)
		fmt.Fprintf(out, "       lever %s lark-preview [--id <sourceId>] [flags]\n", cmdName)
		return nil
	}
	token := strings.TrimSpace(os.Getenv(executionTokenEnv))
	switch args[0] {
	case "types":
		flags := flag.NewFlagSet("lever "+cmdName+" types", flag.ContinueOnError)
		flags.SetOutput(errOut)
		flags.StringVar(&dataDir, "data-dir", dataDir, "Lever data directory (or LEVER_DATA_DIR)")
		if err := parseFlags(flags, args[1:]); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil
			}
			return err
		}
		return request(dataDir, http.MethodGet, "/task-sources/types", token, nil, out)
	case "list":
		flags := flag.NewFlagSet("lever "+cmdName+" list", flag.ContinueOnError)
		flags.SetOutput(errOut)
		flags.StringVar(&dataDir, "data-dir", dataDir, "Lever data directory (or LEVER_DATA_DIR)")
		var pluginID, contributionID string
		var enabled optionalBool
		flags.StringVar(&pluginID, "plugin", "", "Filter by plugin ID (e.g. lever.github or github)")
		flags.StringVar(&contributionID, "contribution", "", "Filter by contribution ID (e.g. github)")
		flags.Var(&enabled, "enabled", "Filter by enabled state (true/false)")
		if err := parseFlags(flags, args[1:]); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil
			}
			return err
		}
		query := url.Values{}
		if strings.TrimSpace(pluginID) != "" || strings.TrimSpace(contributionID) != "" {
			if strings.Contains(pluginID, "/") && strings.TrimSpace(contributionID) == "" {
				pluginID, contributionID = resolveTaskSourcePlugin(pluginID, contributionID)
			} else {
				switch strings.TrimSpace(pluginID) {
				case "github":
					pluginID = "lever.github"
				case "lark-todos":
					pluginID = "lever.lark-todos"
				default:
					pluginID = strings.TrimSpace(pluginID)
				}
				contributionID = strings.TrimSpace(contributionID)
			}
		}
		if pluginID != "" {
			query.Set("plugin", pluginID)
		}
		if contributionID != "" {
			query.Set("contribution", contributionID)
		}
		if enabled.set {
			query.Set("enabled", enabled.String())
		}
		path := "/task-sources"
		if encoded := query.Encode(); encoded != "" {
			path += "?" + encoded
		}
		return request(dataDir, http.MethodGet, path, token, nil, out)
	case "get":
		flags := flag.NewFlagSet("lever "+cmdName+" get", flag.ContinueOnError)
		flags.SetOutput(errOut)
		flags.StringVar(&dataDir, "data-dir", dataDir, "Lever data directory (or LEVER_DATA_DIR)")
		var id string
		flags.StringVar(&id, "id", "", "Task source ID (required)")
		if err := parseFlags(flags, args[1:]); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil
			}
			return err
		}
		id = strings.TrimSpace(id)
		if id == "" {
			return errors.New("--id is required")
		}
		return request(dataDir, http.MethodGet, "/task-sources/"+url.PathEscape(id), token, nil, out)
	case "create", "add":
		flags := flag.NewFlagSet("lever "+cmdName+" create", flag.ContinueOnError)
		flags.SetOutput(errOut)
		flags.StringVar(&dataDir, "data-dir", dataDir, "Lever data directory (or LEVER_DATA_DIR)")
		var jsonRaw, pluginID, contributionID, target, name, syncKind, intakeMode, defaultAgent, configRaw, larkScopeRaw string
		var autoQueue, safePlanOnly optionalBool
		flags.StringVar(&jsonRaw, "json", "", "Full model.TaskSourceCreate JSON payload, or '-' to read stdin")
		flags.StringVar(&pluginID, "plugin", "", "Plugin ID (e.g. lever.github, github, lark-todos, or <pluginId>/<contributionId>)")
		flags.StringVar(&contributionID, "contribution", "", "Task source contribution ID (optional for github and lark-todos)")
		flags.StringVar(&target, "target", "", "Source target (e.g. owner/repo for GitHub)")
		flags.StringVar(&name, "name", "", "Optional custom display name")
		flags.StringVar(&syncKind, "sync-kind", "", "GitHub sync kind (issue, pr, both)")
		flags.StringVar(&intakeMode, "intake-mode", "", "Intake mode (triage, todo, auto_assign)")
		flags.StringVar(&defaultAgent, "default-agent", "", "Optional default Agent ID")
		flags.Var(&autoQueue, "auto-queue", "Auto-enqueue newly synced open items when intake-mode is auto_assign (true/false)")
		flags.Var(&safePlanOnly, "safe-plan-only", "Restrict auto-queued items to read-only plan mode (true/false)")
		flags.StringVar(&configRaw, "config", "", "JSON object config for external task sources (or '-' to read stdin)")
		flags.StringVar(&larkScopeRaw, "lark-scope", "", "JSON LarkTaskScope for Lark Todos (or '-' to read stdin)")
		if err := parseFlags(flags, args[1:]); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil
			}
			return err
		}
		setFlags := map[string]bool{}
		flags.Visit(func(f *flag.Flag) { setFlags[f.Name] = true })
		var input model.TaskSourceCreate
		if strings.TrimSpace(jsonRaw) != "" {
			for _, other := range []string{"plugin", "contribution", "target", "name", "sync-kind", "intake-mode", "default-agent", "auto-queue", "safe-plan-only", "config", "lark-scope"} {
				if setFlags[other] {
					return errors.New("--json cannot be combined with other create flags")
				}
			}
			if err := readJSONArg(jsonRaw, in, 512<<10, &input); err != nil {
				return err
			}
			input.PluginID, input.ContributionID = resolveTaskSourcePlugin(input.PluginID, input.ContributionID)
		} else {
			pluginID, contributionID = resolveTaskSourcePlugin(pluginID, contributionID)
			if pluginID == "" || contributionID == "" {
				return errors.New("--plugin and --contribution are required (e.g. --plugin github --target owner/repo)")
			}
			input = model.TaskSourceCreate{
				PluginID:       pluginID,
				ContributionID: contributionID,
				Target:         strings.TrimSpace(target),
				Name:           strings.TrimSpace(name),
				SyncKind:       model.TaskSourceKind(strings.TrimSpace(syncKind)),
				IntakeMode:     model.TaskSourceIntakeMode(strings.TrimSpace(intakeMode)),
				DefaultAgentID: strings.TrimSpace(defaultAgent),
			}
			if autoQueue.set {
				input.AutoQueue = autoQueue.value
			}
			if safePlanOnly.set {
				v := safePlanOnly.value
				input.SafePlanOnly = &v
			}
			if setFlags["config"] {
				var raw json.RawMessage
				if err := readJSONArg(configRaw, in, 256<<10, &raw); err != nil {
					return fmt.Errorf("--config: %w", err)
				}
				input.Config = raw
			}
			if setFlags["lark-scope"] {
				var scope model.LarkTaskScope
				if err := readJSONArg(larkScopeRaw, in, 256<<10, &scope); err != nil {
					return fmt.Errorf("--lark-scope: %w", err)
				}
				input.LarkScope = &scope
			}
		}
		return requestWithTimeout(dataDir, http.MethodPost, "/task-sources", token, nil, input, taskSourceRequestTimeout, out)
	case "update":
		flags := flag.NewFlagSet("lever "+cmdName+" update", flag.ContinueOnError)
		flags.SetOutput(errOut)
		flags.StringVar(&dataDir, "data-dir", dataDir, "Lever data directory (or LEVER_DATA_DIR)")
		var id, jsonRaw, name, syncKind, intakeMode, defaultAgent, configRaw, larkScopeRaw string
		var enabled, autoQueue, safePlanOnly optionalBool
		flags.StringVar(&id, "id", "", "Task source ID (required)")
		flags.StringVar(&jsonRaw, "json", "", "Full model.TaskSourceUpdate JSON payload, or '-' to read stdin")
		flags.StringVar(&name, "name", "", "Updated custom display name")
		flags.Var(&enabled, "enabled", "Enable or pause automatic syncing (true/false)")
		flags.StringVar(&syncKind, "sync-kind", "", "Updated GitHub sync kind (issue, pr, both)")
		flags.StringVar(&intakeMode, "intake-mode", "", "Updated intake mode (triage, todo, auto_assign)")
		flags.StringVar(&defaultAgent, "default-agent", "", "Updated default Agent ID (pass empty string to clear)")
		flags.Var(&autoQueue, "auto-queue", "Auto-enqueue newly synced open items when intake-mode is auto_assign (true/false)")
		flags.Var(&safePlanOnly, "safe-plan-only", "Restrict auto-queued items to read-only plan mode (true/false)")
		flags.StringVar(&configRaw, "config", "", "Updated JSON object config for external task sources (or '-' to read stdin)")
		flags.StringVar(&larkScopeRaw, "lark-scope", "", "Updated JSON LarkTaskScope for Lark Todos (or '-' to read stdin)")
		if err := parseFlags(flags, args[1:]); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil
			}
			return err
		}
		id = strings.TrimSpace(id)
		if id == "" {
			return errors.New("--id is required")
		}
		setFlags := map[string]bool{}
		flags.Visit(func(f *flag.Flag) { setFlags[f.Name] = true })
		var update model.TaskSourceUpdate
		if strings.TrimSpace(jsonRaw) != "" {
			for _, other := range []string{"name", "enabled", "sync-kind", "intake-mode", "default-agent", "auto-queue", "safe-plan-only", "config", "lark-scope"} {
				if setFlags[other] {
					return errors.New("--json cannot be combined with other update flags")
				}
			}
			if err := readJSONArg(jsonRaw, in, 512<<10, &update); err != nil {
				return err
			}
		} else {
			updatedAny := false
			if setFlags["name"] {
				v := strings.TrimSpace(name)
				update.Name = &v
				updatedAny = true
			}
			if enabled.set {
				v := enabled.value
				update.Enabled = &v
				updatedAny = true
			}
			if setFlags["sync-kind"] {
				v := model.TaskSourceKind(strings.TrimSpace(syncKind))
				update.SyncKind = &v
				updatedAny = true
			}
			if setFlags["intake-mode"] {
				v := model.TaskSourceIntakeMode(strings.TrimSpace(intakeMode))
				update.IntakeMode = &v
				updatedAny = true
			}
			if setFlags["default-agent"] {
				v := strings.TrimSpace(defaultAgent)
				update.DefaultAgentID = &v
				updatedAny = true
			}
			if autoQueue.set {
				v := autoQueue.value
				update.AutoQueue = &v
				updatedAny = true
			}
			if safePlanOnly.set {
				v := safePlanOnly.value
				update.SafePlanOnly = &v
				updatedAny = true
			}
			if setFlags["config"] {
				var raw json.RawMessage
				if err := readJSONArg(configRaw, in, 256<<10, &raw); err != nil {
					return fmt.Errorf("--config: %w", err)
				}
				update.Config = raw
				updatedAny = true
			}
			if setFlags["lark-scope"] {
				var scope model.LarkTaskScope
				if err := readJSONArg(larkScopeRaw, in, 256<<10, &scope); err != nil {
					return fmt.Errorf("--lark-scope: %w", err)
				}
				update.LarkScope = &scope
				updatedAny = true
			}
			if !updatedAny {
				return errors.New("specify at least one update flag (--name, --enabled, --sync-kind, --intake-mode, --default-agent, --auto-queue, --safe-plan-only, --config, --lark-scope, or --json)")
			}
		}
		return requestWithTimeout(dataDir, http.MethodPut, "/task-sources/"+url.PathEscape(id), token, nil, update, taskSourceRequestTimeout, out)
	case "enable", "disable":
		flags := flag.NewFlagSet("lever "+cmdName+" "+args[0], flag.ContinueOnError)
		flags.SetOutput(errOut)
		flags.StringVar(&dataDir, "data-dir", dataDir, "Lever data directory (or LEVER_DATA_DIR)")
		var id string
		flags.StringVar(&id, "id", "", "Task source ID (required)")
		if err := parseFlags(flags, args[1:]); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil
			}
			return err
		}
		id = strings.TrimSpace(id)
		if id == "" {
			return errors.New("--id is required")
		}
		enabled := args[0] == "enable"
		return request(dataDir, http.MethodPut, "/task-sources/"+url.PathEscape(id), token, model.TaskSourceUpdate{Enabled: &enabled}, out)
	case "sync":
		flags := flag.NewFlagSet("lever "+cmdName+" sync", flag.ContinueOnError)
		flags.SetOutput(errOut)
		flags.StringVar(&dataDir, "data-dir", dataDir, "Lever data directory (or LEVER_DATA_DIR)")
		var id string
		flags.StringVar(&id, "id", "", "Task source ID (required)")
		if err := parseFlags(flags, args[1:]); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil
			}
			return err
		}
		id = strings.TrimSpace(id)
		if id == "" {
			return errors.New("--id is required")
		}
		return request(dataDir, http.MethodPost, "/task-sources/"+url.PathEscape(id)+"/sync", token, nil, out)
	case "delete", "remove":
		flags := flag.NewFlagSet("lever "+cmdName+" "+args[0], flag.ContinueOnError)
		flags.SetOutput(errOut)
		flags.StringVar(&dataDir, "data-dir", dataDir, "Lever data directory (or LEVER_DATA_DIR)")
		var id string
		flags.StringVar(&id, "id", "", "Task source ID (required)")
		if err := parseFlags(flags, args[1:]); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil
			}
			return err
		}
		id = strings.TrimSpace(id)
		if id == "" {
			return errors.New("--id is required")
		}
		return request(dataDir, http.MethodDelete, "/task-sources/"+url.PathEscape(id), token, nil, out)
	case "inspect":
		flags := flag.NewFlagSet("lever "+cmdName+" inspect", flag.ContinueOnError)
		flags.SetOutput(errOut)
		flags.StringVar(&dataDir, "data-dir", dataDir, "Lever data directory (or LEVER_DATA_DIR)")
		var jsonRaw, id, pluginID, contributionID, configRaw, searchField, searchQuery string
		var refresh bool
		flags.StringVar(&jsonRaw, "json", "", "Full model.TaskSourceInspectRequest JSON payload, or '-' to read stdin")
		flags.StringVar(&id, "id", "", "Existing task source ID")
		flags.StringVar(&pluginID, "plugin", "", "External plugin ID (or <pluginId>/<contributionId>)")
		flags.StringVar(&contributionID, "contribution", "", "Task source contribution ID")
		flags.StringVar(&configRaw, "config", "", "JSON object config (or '-' to read stdin)")
		flags.StringVar(&searchField, "search-field", "", "Optional searchable field key")
		flags.StringVar(&searchQuery, "search-query", "", "Optional search query")
		flags.BoolVar(&refresh, "refresh", false, "Bypass plugin cache")
		if err := parseFlags(flags, args[1:]); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil
			}
			return err
		}
		setFlags := map[string]bool{}
		flags.Visit(func(f *flag.Flag) { setFlags[f.Name] = true })
		var input model.TaskSourceInspectRequest
		if strings.TrimSpace(jsonRaw) != "" {
			for _, other := range []string{"id", "plugin", "contribution", "config", "search-field", "search-query", "refresh"} {
				if setFlags[other] {
					return errors.New("--json cannot be combined with other inspect flags")
				}
			}
			if err := readJSONArg(jsonRaw, in, 512<<10, &input); err != nil {
				return err
			}
			input.PluginID, input.ContributionID = resolveTaskSourcePlugin(input.PluginID, input.ContributionID)
		} else {
			pluginID, contributionID = resolveTaskSourcePlugin(pluginID, contributionID)
			id = strings.TrimSpace(id)
			if id == "" && (pluginID == "" || contributionID == "") {
				return errors.New("specify --id or both --plugin and --contribution")
			}
			input = model.TaskSourceInspectRequest{
				PluginID:       pluginID,
				ContributionID: contributionID,
				SourceID:       id,
				SearchField:    strings.TrimSpace(searchField),
				SearchQuery:    strings.TrimSpace(searchQuery),
				Refresh:        refresh,
			}
			if setFlags["config"] {
				var raw json.RawMessage
				if err := readJSONArg(configRaw, in, 256<<10, &raw); err != nil {
					return fmt.Errorf("--config: %w", err)
				}
				input.Config = raw
			}
		}
		return requestWithTimeout(dataDir, http.MethodPost, "/task-sources/inspect", token, nil, input, taskSourceRequestTimeout, out)
	case "preview":
		flags := flag.NewFlagSet("lever "+cmdName+" preview", flag.ContinueOnError)
		flags.SetOutput(errOut)
		flags.StringVar(&dataDir, "data-dir", dataDir, "Lever data directory (or LEVER_DATA_DIR)")
		var jsonRaw, id, pluginID, contributionID, configRaw string
		var refresh bool
		flags.StringVar(&jsonRaw, "json", "", "Full model.TaskSourcePreviewRequest JSON payload, or '-' to read stdin")
		flags.StringVar(&id, "id", "", "Existing task source ID")
		flags.StringVar(&pluginID, "plugin", "", "External plugin ID (or <pluginId>/<contributionId>)")
		flags.StringVar(&contributionID, "contribution", "", "Task source contribution ID")
		flags.StringVar(&configRaw, "config", "", "JSON object config (or '-' to read stdin)")
		flags.BoolVar(&refresh, "refresh", false, "Bypass plugin cache")
		if err := parseFlags(flags, args[1:]); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil
			}
			return err
		}
		setFlags := map[string]bool{}
		flags.Visit(func(f *flag.Flag) { setFlags[f.Name] = true })
		var input model.TaskSourcePreviewRequest
		if strings.TrimSpace(jsonRaw) != "" {
			for _, other := range []string{"id", "plugin", "contribution", "config", "refresh"} {
				if setFlags[other] {
					return errors.New("--json cannot be combined with other preview flags")
				}
			}
			if err := readJSONArg(jsonRaw, in, 512<<10, &input); err != nil {
				return err
			}
			input.PluginID, input.ContributionID = resolveTaskSourcePlugin(input.PluginID, input.ContributionID)
		} else {
			pluginID, contributionID = resolveTaskSourcePlugin(pluginID, contributionID)
			id = strings.TrimSpace(id)
			if id == "" && (pluginID == "" || contributionID == "") {
				return errors.New("specify --id or both --plugin and --contribution")
			}
			input = model.TaskSourcePreviewRequest{
				PluginID:       pluginID,
				ContributionID: contributionID,
				SourceID:       id,
				Refresh:        refresh,
			}
			if setFlags["config"] {
				var raw json.RawMessage
				if err := readJSONArg(configRaw, in, 256<<10, &raw); err != nil {
					return fmt.Errorf("--config: %w", err)
				}
				input.Config = raw
			}
		}
		return requestWithTimeout(dataDir, http.MethodPost, "/task-sources/preview", token, nil, input, taskSourceRequestTimeout, out)
	case "lark-preview":
		flags := flag.NewFlagSet("lever "+cmdName+" lark-preview", flag.ContinueOnError)
		flags.SetOutput(errOut)
		flags.StringVar(&dataDir, "data-dir", dataDir, "Lever data directory (or LEVER_DATA_DIR)")
		var id string
		flags.StringVar(&id, "id", "", "Optional existing Lark Todos source ID")
		if err := parseFlags(flags, args[1:]); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil
			}
			return err
		}
		path := "/task-sources/lark-preview"
		if id = strings.TrimSpace(id); id != "" {
			path += "?sourceId=" + url.QueryEscape(id)
		}
		return requestWithTimeout(dataDir, http.MethodGet, path, token, nil, nil, taskSourceRequestTimeout, out)
	default:
		return fmt.Errorf("unknown %s command %q", cmdName, args[0])
	}
}

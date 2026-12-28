package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"slices"
	"strings"
	"time"

	"lever/internal/cliops"
)

// Keep root help to one line per command group. Subcommand help lists flags.
func workspaceHelp(base string) string {
	lines := strings.Split(base, "\n")
	for _, c := range cliops.Commands {
		group, action, hasAction := strings.Cut(c.Name, " ")
		prefix := "       lever " + group + " "
		if !hasAction {
			lines = append(lines, prefix+"[flags]")
			continue
		}
		idx := slices.IndexFunc(lines, func(line string) bool { return strings.HasPrefix(line, prefix) })
		if idx < 0 {
			lines = append(lines, prefix+action+" [flags]")
		} else {
			lines[idx] = strings.TrimSuffix(lines[idx], " [flags]") + "|" + action + " [flags]"
		}
	}
	return strings.Join(lines, "\n")
}

func workspaceUsage(group string) string {
	var lines []string
	for _, c := range cliops.Commands {
		if !strings.HasPrefix(c.Name, group+" ") {
			continue
		}
		line := "lever " + c.Name
		for _, k := range strings.Fields(c.Required) {
			line += " --" + k + " <value>"
		}
		for _, k := range strings.Fields(c.Optional) {
			if k == "refresh" || k == "footprints" {
				line += " [--" + k + "]"
				continue
			}
			line += " [--" + k + " <value>]"
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
}

func workspaceCommand(args []string, dir string, in io.Reader, out, errOut io.Writer) (bool, error) {
	group := args[0]
	c, ok := cliops.Find(group)
	if strings.Contains(group, ".") {
		return false, nil
	}
	rest := args[1:]
	if !ok && len(rest) > 0 {
		c, ok = cliops.Find(group + "." + rest[0])
		if ok {
			rest = rest[1:]
		}
	}
	if !ok {
		if group == "request" && len(rest) > 0 && slices.Contains([]string{"approve", "deny", "answer"}, rest[0]) {
			return true, runRequest(rest, dir, in, out, errOut)
		}
		if help := workspaceUsage(group); help != "" {
			existing := slices.Contains([]string{"run", "chat", "topic", "providers", "memory", "notes", "decision"}, group)
			if len(rest) == 0 || rest[0] == "--help" || rest[0] == "-h" || rest[0] == "help" {
				fmt.Fprintln(out, help)
				if group == "request" {
					fmt.Fprintln(out, "lever request approve|deny|answer --id <id> [--answers <json>]")
				}
			} else if !existing {
				return true, fmt.Errorf("unknown %s command %q", group, rest[0])
			}
			if !existing {
				return true, nil
			}
		}
		return false, nil
	}
	fs := flag.NewFlagSet("lever "+c.Name, flag.ContinueOnError)
	fs.SetOutput(errOut)
	fs.StringVar(&dir, "data-dir", dir, "Lever data directory")
	q := url.Values{}
	descriptions := map[string]string{
		"json":       "JSON object or '-' for stdin",
		"since":      "Duration such as 24h, or RFC3339 timestamp",
		"before":     "Exclusive pagination cursor",
		"output":     "json (default) or text",
		"key":        cliops.Settings,
		"sequence":   "Last visible sequence",
		"refresh":    "Refresh cached data",
		"footprints": "Include sanitized local diagnostic footprints",
		"command-id": "Stable idempotency key for retries",
		"action":     "accept or dismiss",
		"period":     "24h, 7d, 30d or 90d",
		"scope":      "all or lever",
		"id":         "Resource ID",
	}
	if c.Name == "search" {
		descriptions["scope"] = "messages (default) or all"
	}
	if c.Name == "stats" {
		descriptions["since"] = descriptions["period"]
		descriptions["by"] = "agent, model, provider or project"
	}
	if slices.Contains([]string{"skills update", "skills unsubscribe", "skills check"}, c.Name) {
		descriptions["id"] = "Skill subscription ID"
	}
	for _, key := range strings.Fields(c.Required + " " + c.Optional) {
		desc := descriptions[key]
		if desc == "" {
			desc = key
		}
		if key == "refresh" || key == "footprints" {
			fs.Bool(key, false, desc)
		} else {
			fs.String(key, "", desc)
		}
	}
	if (group == "search" || group == "settings") && len(rest) > 0 && !strings.HasPrefix(rest[0], "-") && c.Required != "" {
		rest = append([]string{"--" + strings.Fields(c.Required)[0]}, rest...)
	}
	if err := parseFlags(fs, rest); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return true, nil
		}
		return true, &ExitError{Code: 2, Err: err}
	}
	fs.Visit(func(f *flag.Flag) {
		if f.Name != "data-dir" {
			q.Set(f.Name, f.Value.String())
		}
	})
	for _, k := range strings.Fields(c.Required) {
		if strings.TrimSpace(q.Get(k)) == "" {
			return true, fmt.Errorf("--%s is required", k)
		}
	}
	var input any
	if raw := q.Get("json"); raw != "" {
		q.Del("json")
		data, err := readTextArg(raw, in, 2<<20)
		if err != nil {
			return true, err
		}
		var obj map[string]json.RawMessage
		if err = json.Unmarshal([]byte(data), &obj); err != nil || obj == nil {
			return true, errors.New("--json requires a single JSON object")
		}
		input = obj
	}
	output := q.Get("output")
	q.Del("output")
	if output != "" && output != "text" && output != "json" {
		return true, errors.New("--output must be json or text")
	}
	path := "/ops/" + c.Key()
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	if output == "text" {
		var result struct{ Text string }
		if err := requestDecode(context.Background(), dir, c.Method(), path, callerExecutionToken(), nil, input, 30*time.Second, &result); err != nil {
			return true, err
		}
		_, err := fmt.Fprintln(out, result.Text)
		return true, err
	}
	return true, requestWithTimeout(dir, c.Method(), path, callerExecutionToken(), nil, input, 2*time.Minute, out)
}

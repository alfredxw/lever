package httpapi

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"lever/internal/app"
	"lever/internal/cliops"
	"lever/internal/model"
)

func cliInvalid(message string) error { return &app.Error{Status: 400, Message: message} }

func (s *Server) mountWorkspaceCLI(mux *http.ServeMux, requireExec bool) {
	for _, c := range cliops.Commands {
		mux.HandleFunc(c.Method()+" /ops/"+c.Key(), func(w http.ResponseWriter, r *http.Request) {
			if c.Name == "whoami" || c.Name == "capabilities" {
				if !s.requireExecutionOrOperatorAuth(w, r, requireExec, "Workspace commands require a local operator") {
					return
				}
			} else if !s.requireOperatorAuth(w, r, requireExec, "Workspace commands require a local operator") {
				return
			}
			auth := strings.TrimSpace(r.Header.Get("Authorization"))
			identity, err := s.App.CLIIdentity(r.Context(), auth)
			if err != nil {
				respond(w, nil, err)
				return
			}
			q := r.URL.Query()
			detail, err := validateCLIAction(w, r, c)
			if err != nil {
				respond(w, nil, err)
				return
			}
			if c.Method() == "POST" {
				if identity.Role != "operator" && operatorOnly(c.Name, q.Get("key")) {
					respond(w, nil, &app.Error{Status: 403, Message: "This action requires a local operator"})
					return
				}
				if !s.requireOperatorWriteApproval(w, r, app.CLIAccessAction{Title: "Lever CLI", Detail: detail}) {
					return
				}
			}
			if !strings.Contains(c.Route, " ") {
				v, err := s.workspaceQuery(r, c.Name, identity)
				respond(w, v, err)
				return
			}
			s.serveCLIAction(w, r, c)
		})
	}
}

// Validate selectors before showing the approval card. Keep secret values and
// full configuration payloads out of the card and out of the URL.
func validateCLIAction(w http.ResponseWriter, r *http.Request, c cliops.Command) (string, error) {
	q := r.URL.Query()
	allowed := strings.Fields(c.Required + " " + c.Optional)
	for k, vs := range q {
		if !slices.Contains(allowed, k) || k == "json" || len(vs) != 1 {
			return "", cliInvalid("Unexpected parameter " + k)
		}
	}
	required := strings.Fields(c.Required)
	for _, k := range required {
		if k != "json" && strings.TrimSpace(q.Get(k)) == "" {
			return "", cliInvalid("Missing " + k)
		}
	}
	if key := q.Get("key"); key != "" && !slices.Contains(strings.Fields(cliops.Settings), key) {
		return "", cliInvalid("Unknown settings group")
	}
	detail := c.Name
	for _, k := range []string{"id", "key", "agent", "session", "chat", "action", "name", "directory", "project", "preview", "sequence"} {
		if v := q.Get(k); v != "" {
			detail += fmt.Sprintf(" %s=%q", k, v)
		}
	}
	if !slices.Contains(required, "json") {
		return detail, nil
	}
	var input map[string]json.RawMessage
	if err := read(w, r, &input); err != nil {
		return "", err
	}
	if input == nil {
		return "", cliInvalid("Expected a JSON object")
	}
	switch c.Name {
	case "providers add", "providers update":
		for key, v := range input {
			if strings.EqualFold(key, "id") {
				var id string
				if json.Unmarshal(v, &id) != nil || id != "" && id != q.Get("id") {
					return "", cliInvalid("Payload ID conflicts with command target")
				}
				delete(input, key)
			}
		}
		if q.Has("id") {
			input["id"], _ = json.Marshal(q.Get("id"))
		}
	case "memory set":
		if input["content"] == nil || string(input["content"]) == "null" {
			return "", cliInvalid("Provide memory content explicitly")
		}
	}
	if strings.HasPrefix(c.Name, "providers ") || strings.HasPrefix(c.Name, "mcp ") || c.Name == "plugins install" {
		for _, k := range []string{"id", "name", "directory", "command", "transport"} {
			var value string
			if json.Unmarshal(input[k], &value) == nil && value != "" {
				detail += fmt.Sprintf(" %s=%q", k, value)
			}
		}
	}
	data, err := json.Marshal(input)
	if err != nil {
		return "", err
	}
	r.Body = io.NopCloser(bytes.NewReader(data))
	r.ContentLength = int64(len(data))
	return detail, nil
}

func operatorOnly(name, key string) bool {
	return name == "delegation remote-answer" || name == "decision answer" || name == "settings set" && (key == "permissions" || key == "guardrails")
}

// Dispatch only the exact registered desktop handler. Identifiers become path
// values after lookup, so even a slash or a reserved ID cannot select a route.
func (s *Server) serveCLIAction(w http.ResponseWriter, r *http.Request, c cliops.Command) {
	q := r.URL.Query()
	pattern := strings.ReplaceAll(c.Route, "{key}", q.Get("key"))
	method, path, _ := strings.Cut(pattern, " ")
	target := r.Clone(r.Context())
	target.Method = method
	target.URL = &url.URL{Path: path}
	for _, segment := range strings.Split(path, "/") {
		if !strings.HasPrefix(segment, "{") {
			continue
		}
		k := strings.Trim(segment, "{}")
		flag := k
		switch {
		case k == "suggestionId":
			flag = "id"
		case strings.HasPrefix(c.Name, "memory "):
			flag = "agent"
		case strings.HasPrefix(c.Name, "topic ") && c.Name != "topic get":
			flag = "chat"
		case c.Name == "queue resume":
			flag = "session"
		}
		v := q.Get(flag)
		if v == "" || v == "." || v == ".." || strings.ContainsAny(v, "/\\\x00") {
			respond(w, nil, cliInvalid("Invalid "+flag))
			return
		}
		target.URL.Path = strings.ReplaceAll(target.URL.Path, segment, "_")
		target.SetPathValue(k, v)
	}
	handler, matched := s.cliAPI.Handler(target)
	if matched != pattern {
		respond(w, nil, fmt.Errorf("Unavailable CLI route for %s", c.Name))
		return
	}
	target.URL.RawQuery = q.Encode()
	target.RequestURI = target.URL.RequestURI()
	target.Pattern = pattern
	body, err := cliActionPayload(c.Name, q)
	if err != nil {
		respond(w, nil, err)
		return
	}
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			respond(w, nil, err)
			return
		}
		target.Body = io.NopCloser(bytes.NewReader(data))
		target.ContentLength = int64(len(data))
		target.Header.Set("Content-Type", "application/json")
	}
	handler.ServeHTTP(w, target)
}

func cliActionPayload(name string, q url.Values) (any, error) {
	id := q.Get("id")
	switch name {
	case "run retry":
		key := q.Get("command-id")
		if key == "" {
			key = app.ID()
		}
		return map[string]string{"commandId": key}, nil
	case "queue remove", "queue run-now", "queue send":
		return map[string]string{"action": strings.ReplaceAll(strings.TrimPrefix(name, "queue "), "-", "_"), "steerRunId": q.Get("steer-run")}, nil
	case "notes archive", "notes delete", "notes restore":
		state := map[string]model.TaskNoteState{"notes archive": model.TaskNoteArchived, "notes delete": model.TaskNoteDeleted, "notes restore": model.TaskNoteActive}
		return map[string]string{"state": string(state[name]), "directory": q.Get("directory")}, nil
	case "chat rename":
		return map[string]string{"title": q.Get("title")}, nil
	case "topic rename":
		return map[string]string{"title": q.Get("title"), "topicId": id}, nil
	case "session fork":
		return model.ForkSessionInput{UpToRunID: q.Get("run"), WorkingCopyID: q.Get("working-copy")}, nil
	case "session clear", "session read":
		seq, err := strconv.ParseInt(q.Get("sequence"), 10, 64)
		if err != nil || seq < 1 {
			return nil, cliInvalid("Expected a positive sequence")
		}
		return map[string]any{"items": []model.ReadMark{{SessionID: id, Sequence: seq}}}, nil
	case "session pin", "session unpin":
		var at int64
		if name == "session pin" {
			at = time.Now().UnixMilli()
		}
		return map[string]any{"items": []model.PinMark{{SessionID: id, PinnedAt: at}}}, nil
	case "memory review":
		action := model.MemorySuggestionAction{Action: q.Get("action")}
		if q.Has("text") {
			v := q.Get("text")
			action.Text = &v
		}
		return action, nil
	case "skills install":
		return map[string]string{"directory": q.Get("directory")}, nil
	case "plugins enable", "plugins disable", "mcp enable", "mcp disable":
		return map[string]bool{"enabled": strings.HasSuffix(name, " enable")}, nil
	}
	return nil, nil
}

package cli

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"lever/internal/cliops"
)

func TestWorkspaceCLIHelp(t *testing.T) {
	for _, c := range cliops.Commands {
		var out bytes.Buffer
		ok, err := Run(append(strings.Fields(c.Name), "--help"), "", &out, &out)
		if !ok || err != nil || !strings.Contains(out.String(), c.Name) {
			t.Errorf("%s: %t %v %s", c.Name, ok, err, out.String())
		}
	}
	for _, cmd := range []string{"decision list", "notify", "request approve", "request deny", "run wait"} {
		if ok, err := Run(append(strings.Fields(cmd), "--help"), "", io.Discard, io.Discard); !ok || err != nil {
			t.Errorf("%s: %v", cmd, err)
		}
	}
}

func TestWorkspaceCLIWaitCodes(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test" {
			t.Error("missing agent token")
		}
		status := strings.Split(r.URL.Path, "/")[2]
		if status == "timeout" {
			w.WriteHeader(408)
			fmt.Fprint(w, `{"error":"timeout"}`)
			return
		}
		fmt.Fprintf(w, `{"status":%q}`, status)
	}))
	defer server.Close()
	t.Setenv(agentURLEnv, server.URL)
	t.Setenv(executionTokenEnv, "test")
	for status, code := range map[string]int{"completed": 0, "failed": 1, "unknown": 1, "timeout": 3, "waiting_user": 5, "paused": 6, "cancelled": 7, "interrupted": 7} {
		var out bytes.Buffer
		args := []string{"run", "wait", "--id", status}
		_, err := Run(append(args, "--check"), "", &out, io.Discard)
		if ExitCode(err) != code || status != "timeout" && !strings.Contains(out.String(), status) {
			t.Errorf("%s: %v %s", status, err, out.String())
		}
		if status != "timeout" {
			if _, err := Run(args, "", io.Discard, io.Discard); err != nil {
				t.Errorf("default wait changed: %v", err)
			}
		}
	}
}

func TestWorkspaceCLIRejectAmbiguousAnswers(t *testing.T) {
	for _, args := range [][]string{
		{"run", "answer", "--request", "x"},
		{"request", "answer", "--id", "x", "--answers", "{}"},
		{"request", "deny", "--id", "x", "--allow=true"},
		{"settings", "set", "permissions", "--json", "null"},
		{"run", "wait", "--id", "x", "--timeout", "-1s"},
	} {
		if ok, err := Run(args, "", io.Discard, io.Discard); !ok || err == nil || strings.Contains(err.Error(), "connect to the running") {
			t.Fatalf("expected local rejection of %v, got %v", args, err)
		}
	}
}

package relay_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	"lever/internal/relay"
)

func TestDropboxMonotonicSubsecondOrderingAndReplaceKey(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	const secret = "dropbox-order-replace-secret-0123456789"
	rl, err := relay.New(relay.Config{
		Mode:       relay.ModeStandalone,
		Secret:     secret,
		DropboxDir: t.TempDir(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := rl.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer rl.Shutdown(context.Background())

	srv := httptest.NewServer(rl.Handler())
	defer srv.Close()

	hostID := uuid.NewString()
	senderA := uuid.NewString()
	senderB := uuid.NewString()

	put := func(sender, kind, replaceKey string, body []byte) (*http.Response, relay.DropboxItem) {
		t.Helper()
		req, _ := http.NewRequest(http.MethodPost, srv.URL+"/relay/v1/dropbox/"+hostID, bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+secret)
		req.Header.Set("X-Lever-Device-ID", sender)
		req.Header.Set("X-Lever-Dropbox-Kind", kind)
		if replaceKey != "" {
			req.Header.Set("X-Lever-Dropbox-Replace-Key", replaceKey)
		}
		req.Header.Set("Content-Type", "application/octet-stream")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("dropbox put: %v", err)
		}
		defer resp.Body.Close()
		var out struct {
			Item relay.DropboxItem `json:"item"`
		}
		if resp.StatusCode == http.StatusCreated {
			_ = json.NewDecoder(resp.Body).Decode(&out)
		}
		return resp, out.Item
	}

	list := func() []relay.DropboxItem {
		t.Helper()
		req, _ := http.NewRequest(http.MethodGet, srv.URL+"/relay/v1/dropbox", nil)
		req.Header.Set("Authorization", "Bearer "+secret)
		req.Header.Set("X-Lever-Device-ID", hostID)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("dropbox list: %v", err)
		}
		defer resp.Body.Close()
		var out struct {
			Items []relay.DropboxItem `json:"items"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatalf("decode list: %v", err)
		}
		return out.Items
	}

	getBlob := func(id string) string {
		t.Helper()
		req, _ := http.NewRequest(http.MethodGet, srv.URL+"/relay/v1/dropbox/"+id, nil)
		req.Header.Set("Authorization", "Bearer "+secret)
		req.Header.Set("X-Lever-Device-ID", hostID)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("dropbox get: %v", err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		return string(raw)
	}

	// 1. Sub-second monotonic ordering: 12 rapid puts must come back in exact insertion order.
	wantPayloads := make([]string, 0, 12)
	for i := 0; i < 12; i++ {
		payload := fmt.Sprintf("seq-%02d", i)
		wantPayloads = append(wantPayloads, payload)
		resp, item := put(senderA, "mailbox", "", []byte(payload))
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("put %d status=%d", i, resp.StatusCode)
		}
		if item.CreatedAtNs <= 0 {
			t.Fatalf("expected positive CreatedAtNs, got %+v", item)
		}
	}
	listed := list()
	if len(listed) != 12 {
		t.Fatalf("expected 12 items, got %d", len(listed))
	}
	var prevNs int64
	for i, item := range listed {
		if item.CreatedAtNs <= prevNs {
			t.Fatalf("expected strictly increasing CreatedAtNs at %d: prev=%d cur=%d", i, prevNs, item.CreatedAtNs)
		}
		prevNs = item.CreatedAtNs
		if got := getBlob(item.ID); got != wantPayloads[i] {
			t.Fatalf("item %d out of order: got %q want %q", i, got, wantPayloads[i])
		}
	}

	// 2. Invalid ReplaceKey is rejected with 400.
	badResp, _ := put(senderA, "mailbox", "NOT-HEX!", []byte("bad"))
	if badResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid replace key, got %d", badResp.StatusCode)
	}

	// 3. ReplaceKey atomically supersedes only the same sender's matching slot,
	// leaving another sender's matching slot and non-keyed items intact.
	slotKey := strings.Repeat("ab", 32) // 64 lowercase hex chars
	respA1, _ := put(senderA, "mailbox", slotKey, []byte("senderA-v1"))
	respB1, itemB1 := put(senderB, "mailbox", slotKey, []byte("senderB-v1"))
	respA2, _ := put(senderA, "mailbox", slotKey, []byte("senderA-v2"))
	respA3, itemA3 := put(senderA, "mailbox", slotKey, []byte("senderA-v3"))
	for idx, r := range []*http.Response{respA1, respB1, respA2, respA3} {
		if r.StatusCode != http.StatusCreated {
			t.Fatalf("slot put %d status=%d", idx, r.StatusCode)
		}
	}

	afterReplace := list()
	// 12 non-keyed + 1 senderB + 1 latest senderA = 14 total.
	if len(afterReplace) != 14 {
		t.Fatalf("expected 14 items after replacement, got %d", len(afterReplace))
	}
	gotB := getBlob(itemB1.ID)
	gotA := getBlob(itemA3.ID)
	if gotB != "senderB-v1" || gotA != "senderA-v3" {
		t.Fatalf("unexpected blobs after replace: senderB=%q senderA=%q", gotB, gotA)
	}
}

package httpapi_test

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"lever/internal/model"
)

func TestHTTPChunkedVideoUploadAndRangeServing(t *testing.T) {
	f := newFixture(t)
	agent := f.agent("codex")
	chat := f.chat(agent)

	// CSP includes media-src 'self' blob: on frontend page responses.
	cspResp, err := http.Get(f.s.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	cspResp.Body.Close()
	if csp := cspResp.Header.Get("Content-Security-Policy"); csp != "" && !strings.Contains(csp, "media-src 'self' blob:") {
		t.Fatalf("expected CSP to contain media-src 'self' blob:, got %q", csp)
	}

	payload := append([]byte("\x00\x00\x00\x18ftypisom\x00\x00\x00\x00isommp42"), bytes.Repeat([]byte("ABCD"), 256)...)

	var sess model.AttachmentUploadSession
	f.request("POST", "/chats/"+chat.ID+"/attachment-uploads", map[string]any{
		"name": "demo.mp4",
		"size": len(payload),
	}, http.StatusOK, &sess)
	if sess.UploadID == "" || sess.ChunkBytes != model.AttachmentUploadChunkBytes {
		t.Fatalf("unexpected upload session: %+v", sess)
	}

	// Chunk 1 via raw application/octet-stream.
	putRaw := func(offset int, chunk []byte) int {
		t.Helper()
		req, err := http.NewRequest("PUT", f.s.URL+"/api/attachment-uploads/"+sess.UploadID+"?offset="+itoa(offset), bytes.NewReader(chunk))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+f.s.Token)
		req.Header.Set("Content-Type", "application/octet-stream")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		return resp.StatusCode
	}
	if code := putRaw(0, payload[:256]); code != http.StatusOK {
		t.Fatalf("chunk 1 raw PUT got %d", code)
	}
	// Idempotent retry on same offset.
	if code := putRaw(0, payload[:256]); code != http.StatusOK {
		t.Fatalf("chunk 1 retry PUT got %d", code)
	}
	// Chunk 2 via JSON base64 payload.
	f.request("PUT", "/attachment-uploads/"+sess.UploadID+"?offset=256", map[string]string{
		"data": base64.StdEncoding.EncodeToString(payload[256:]),
	}, http.StatusOK, nil)

	var att model.Attachment
	f.request("POST", "/attachment-uploads/"+sess.UploadID+"/complete", map[string]any{}, http.StatusOK, &att)
	if att.MediaType != "video/mp4" || att.Size != int64(len(payload)) {
		t.Fatalf("unexpected committed attachment: %+v", att)
	}

	var replay model.Attachment
	f.request("POST", "/attachment-uploads/"+sess.UploadID+"/complete", map[string]any{}, http.StatusOK, &replay)
	if replay != att || att.ID != sess.UploadID || sess.AttachmentID != att.ID {
		t.Fatalf("unexpected replay: %+v, original: %+v, session: %+v", replay, att, sess)
	}

	// Inline Range GET returns 206 Partial Content and inline disposition.
	getAtt := func(rawQuery, rangeHdr string) (*http.Response, []byte) {
		t.Helper()
		u := f.s.URL + "/api/attachments/" + att.ID
		if rawQuery != "" {
			u += "?" + rawQuery
		}
		req, _ := http.NewRequest("GET", u, nil)
		req.Header.Set("Authorization", "Bearer "+f.s.Token)
		if rangeHdr != "" {
			req.Header.Set("Range", rangeHdr)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		return resp, body
	}

	resp, body := getAtt("", "bytes=0-15")
	if resp.StatusCode != http.StatusPartialContent {
		t.Fatalf("expected 206 Partial Content, got %d", resp.StatusCode)
	}
	if got := resp.Header.Get("Content-Type"); got != "video/mp4" {
		t.Fatalf("expected Content-Type video/mp4, got %q", got)
	}
	if disp := resp.Header.Get("Content-Disposition"); !strings.HasPrefix(disp, "inline;") {
		t.Fatalf("expected inline Content-Disposition, got %q", disp)
	}
	if !strings.HasPrefix(resp.Header.Get("Content-Range"), "bytes 0-15/") || !bytes.Equal(body, payload[:16]) {
		t.Fatalf("unexpected range response: header=%q len=%d", resp.Header.Get("Content-Range"), len(body))
	}

	// ?download=true forces attachment disposition.
	dlResp, dlBody := getAtt("download=true", "")
	if dlResp.StatusCode != http.StatusOK || !bytes.Equal(dlBody, payload) {
		t.Fatalf("download failed: status=%d len=%d", dlResp.StatusCode, len(dlBody))
	}
	if disp := dlResp.Header.Get("Content-Disposition"); !strings.HasPrefix(disp, "attachment;") {
		t.Fatalf("expected attachment Content-Disposition on download=true, got %q", disp)
	}

	// Abort endpoint cleans up in-flight draft upload.
	var abortSess model.AttachmentUploadSession
	f.request("POST", "/agents/"+agent.ID+"/attachment-uploads", map[string]any{
		"name": "cancel.mkv",
		"size": 64,
	}, http.StatusOK, &abortSess)
	delReq, _ := http.NewRequest("DELETE", f.s.URL+"/api/attachment-uploads/"+abortSess.UploadID, nil)
	delReq.Header.Set("Authorization", "Bearer "+f.s.Token)
	delResp, err := http.DefaultClient.Do(delReq)
	if err != nil {
		t.Fatal(err)
	}
	delResp.Body.Close()
	if delResp.StatusCode != http.StatusOK && delResp.StatusCode != http.StatusNoContent {
		t.Fatalf("abort got unexpected status %d", delResp.StatusCode)
	}
	// Non-inline container (.mkv) keeps attachment disposition.
	mkvBytes := bytes.Repeat([]byte{0x01, 0x02}, 32)
	var mkvSess model.AttachmentUploadSession
	f.request("POST", "/chats/"+chat.ID+"/attachment-uploads", map[string]any{
		"name": "clip.mkv",
		"size": len(mkvBytes),
	}, http.StatusOK, &mkvSess)
	rawPut, _ := http.NewRequest("PUT", f.s.URL+"/api/attachment-uploads/"+mkvSess.UploadID+"?offset=0", bytes.NewReader(mkvBytes))
	rawPut.Header.Set("Authorization", "Bearer "+f.s.Token)
	rawPut.Header.Set("Content-Type", "application/octet-stream")
	r2, err := http.DefaultClient.Do(rawPut)
	if err != nil {
		t.Fatal(err)
	}
	r2.Body.Close()
	var mkvAtt model.Attachment
	f.request("POST", "/attachment-uploads/"+mkvSess.UploadID+"/complete", map[string]any{}, http.StatusOK, &mkvAtt)
	mkvReq, _ := http.NewRequest("GET", f.s.URL+"/api/attachments/"+mkvAtt.ID, nil)
	mkvReq.Header.Set("Authorization", "Bearer "+f.s.Token)
	mkvResp, err := http.DefaultClient.Do(mkvReq)
	if err != nil {
		t.Fatal(err)
	}
	mkvResp.Body.Close()
	if disp := mkvResp.Header.Get("Content-Disposition"); !strings.HasPrefix(disp, "attachment;") {
		t.Fatalf("expected attachment disposition for mkv, got %q", disp)
	}
	_ = json.Marshal // keep json usable if needed
}

func itoa(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

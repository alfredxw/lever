package remote

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"lever/internal/app"
	"lever/internal/model"
	"lever/internal/store"
)

func TestPeerChunkedAttachmentUploadAndInlineVideo(t *testing.T) {
	a, err := app.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()

	agent := model.Agent{ID: "agent-1", Name: "Peer Agent"}
	chat := model.Chat{ID: "chat-1", AgentID: agent.ID}
	if err := a.Store.Write(t.Context(), func(tx *sql.Tx) error {
		if _, err := tx.Exec("INSERT INTO agents(id,data) VALUES(?,?)", agent.ID, store.JSON(agent)); err != nil {
			return err
		}
		if _, err := tx.Exec("INSERT INTO chats(id,agent_id,data) VALUES(?,?,?)", chat.ID, agent.ID, store.JSON(chat)); err != nil {
			return err
		}
		_, err := tx.Exec("INSERT INTO remote_memberships(hub,space,origin,credential,epoch,expose_all) VALUES(?,?,?,?,?,?)", "hub-1", "space-1", "https://hub.example", "cred", "ep-1", 1)
		return err
	}); err != nil {
		t.Fatal(err)
	}

	q := &peerRequest{
		host:  &Host{App: a},
		actor: peerActor{scope: model.SharedScope{HubID: "hub-1", SpaceID: "space-1"}},
	}
	payload := append([]byte("\x00\x00\x00\x18ftypisom\x00\x00\x00\x00isommp42"), bytes.Repeat([]byte{0x7f}, 120)...)

	// Begin upload on chat.
	beginBody, _ := json.Marshal(map[string]any{"name": "peer.mp4", "size": len(payload)})
	beginReq := httptest.NewRequest(http.MethodPost, "/peer/v1/chats/chat-1/attachment-uploads", bytes.NewReader(beginBody))
	beginReq.SetPathValue("id", chat.ID)
	res, err := q.beginAttachmentUpload(httptest.NewRecorder(), beginReq)
	if err != nil {
		t.Fatal(err)
	}
	sess := res.(model.AttachmentUploadSession)

	// Upload target resolution scopes to the actor's (hub, space) peer view.
	if tgt, err := q.target(t.Context(), "attachment_upload", sess.UploadID); err != nil || tgt != chat.ID {
		t.Fatalf("unexpected attachment_upload target: tgt=%q err=%v", tgt, err)
	}
	other := &peerRequest{
		host:  &Host{App: a},
		actor: peerActor{scope: model.SharedScope{HubID: "hub-1", SpaceID: "other-space"}},
	}
	if _, err := other.target(t.Context(), "attachment_upload", sess.UploadID); err == nil {
		t.Fatal("expected cross-space attachment_upload target lookup to fail")
	}

	// Write chunk 1 raw octet-stream + idempotent retry + chunk 2.
	writeChunk := func(offset string, chunk []byte) {
		t.Helper()
		r := httptest.NewRequest(http.MethodPut, "/peer/v1/attachment-uploads/"+sess.UploadID+"?offset="+offset, bytes.NewReader(chunk))
		r.SetPathValue("id", sess.UploadID)
		r.Header.Set("Content-Type", "application/octet-stream")
		if _, err := q.writeAttachmentUploadChunk(httptest.NewRecorder(), r); err != nil {
			t.Fatalf("write chunk offset=%s failed: %v", offset, err)
		}
	}
	writeChunk("0", payload[:64])
	writeChunk("0", payload[:64])
	writeChunk("64", payload[64:])

	// Commit.
	commitReq := httptest.NewRequest(http.MethodPost, "/peer/v1/attachment-uploads/"+sess.UploadID+"/complete", nil)
	commitReq.SetPathValue("id", sess.UploadID)
	attRes, err := q.commitAttachmentUpload(httptest.NewRecorder(), commitReq)
	if err != nil {
		t.Fatal(err)
	}
	att := attRes.(model.Attachment)
	if att.MediaType != "video/mp4" || att.Size != int64(len(payload)) {
		t.Fatalf("unexpected peer attachment: %+v", att)
	}

	if tgt, err := q.target(t.Context(), "attachment_complete", sess.UploadID); err != nil || tgt != chat.ID {
		t.Fatalf("completed upload target: %q, %v", tgt, err)
	}
	if _, err := other.target(t.Context(), "attachment_complete", sess.UploadID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("another space must not recover the result: %v", err)
	}
	if _, err := q.target(t.Context(), "attachment_upload", sess.UploadID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("published files must not authorize chunk writes: %v", err)
	}
	if replay, err := q.commitAttachmentUpload(httptest.NewRecorder(), commitReq); err != nil || replay != att {
		t.Fatalf("commit replay: %+v, %v", replay, err)
	}

	// GET serves inline video with Range support.
	getReq := httptest.NewRequest(http.MethodGet, "/peer/v1/attachments/"+att.ID, nil)
	getReq.SetPathValue("id", att.ID)
	getReq.Header.Set("Range", "bytes=0-11")
	w := httptest.NewRecorder()
	if _, err := q.attachment(w, getReq); err != nil {
		t.Fatal(err)
	}
	if w.Code != http.StatusPartialContent || w.Header().Get("Content-Type") != "video/mp4" {
		t.Fatalf("expected 206 video/mp4, got %d %q", w.Code, w.Header().Get("Content-Type"))
	}
	if disp := w.Header().Get("Content-Disposition"); disp != "" && !strings.HasPrefix(disp, "inline;") {
		t.Fatalf("expected inline (or omitted) disposition, got %q", disp)
	}
	if !bytes.Equal(w.Body.Bytes(), payload[:12]) {
		t.Fatalf("range bytes mismatch: got %d bytes", w.Body.Len())
	}

	// ?download=true forces attachment disposition.
	dlReq := httptest.NewRequest(http.MethodGet, "/peer/v1/attachments/"+att.ID+"?download=true", nil)
	dlReq.SetPathValue("id", att.ID)
	dlW := httptest.NewRecorder()
	if _, err := q.attachment(dlW, dlReq); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(dlW.Header().Get("Content-Disposition"), "attachment;") {
		t.Fatalf("expected attachment disposition, got %q", dlW.Header().Get("Content-Disposition"))
	}

	// Authorization is live, even if this space completed the upload itself.
	if _, err := a.Store.DB.Exec("UPDATE remote_memberships SET expose_all=0 WHERE hub=? AND space=?", "hub-1", "space-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := q.target(t.Context(), "attachment_complete", sess.UploadID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("revoked share still authorized replay: %v", err)
	}
	if _, err := a.Store.DB.Exec("UPDATE remote_memberships SET expose_all=1 WHERE hub=? AND space=?", "hub-1", "space-1"); err != nil {
		t.Fatal(err)
	}

	// DELETE unused peer attachment succeeds.
	delReq := httptest.NewRequest(http.MethodDelete, "/peer/v1/attachments/"+att.ID, nil)
	delReq.SetPathValue("id", att.ID)
	if _, err := q.deleteAttachment(httptest.NewRecorder(), delReq); err != nil {
		t.Fatal(err)
	}
}

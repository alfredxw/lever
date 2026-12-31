package app

import (
	"bytes"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"lever/internal/model"
	"lever/internal/store"
)

func seedAttachmentApp(t *testing.T) (*App, string, string) {
	t.Helper()
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Close() })

	agent := model.Agent{ID: "agent-1", Name: "Test Agent"}
	chat := model.Chat{ID: "chat-1", AgentID: agent.ID}
	if err := a.Store.Write(t.Context(), func(tx *sql.Tx) error {
		if _, err := tx.Exec("INSERT INTO agents(id,data) VALUES(?,?)", agent.ID, store.JSON(agent)); err != nil {
			return err
		}
		_, err := tx.Exec("INSERT INTO chats(id,agent_id,data) VALUES(?,?,?)", chat.ID, agent.ID, store.JSON(chat))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return a, agent.ID, chat.ID
}

func TestChunkedAttachmentUploadLifecycle(t *testing.T) {
	ctx := t.Context()
	a, _, chatID := seedAttachmentApp(t)

	payload := append([]byte("\x00\x00\x00\x18ftypisom\x00\x00\x00\x00isommp42"), bytes.Repeat([]byte{0x42}, 1500)...)
	sess, err := a.BeginAttachmentUpload(ctx, chatID, "", "demo.mp4", int64(len(payload)))
	if err != nil {
		t.Fatal(err)
	}
	if sess.ChunkBytes != AttachmentUploadChunkBytes || sess.Size != int64(len(payload)) {
		t.Fatalf("unexpected upload session: %+v", sess)
	}
	gotChat, gotAgent, ok := a.AttachmentUploadTarget(sess.UploadID)
	if !ok || gotChat != chatID || gotAgent != "" {
		t.Fatalf("unexpected target: chat=%q agent=%q ok=%v", gotChat, gotAgent, ok)
	}

	// Write first chunk.
	off, err := a.WriteAttachmentUploadChunk(ctx, sess.UploadID, 0, payload[:512])
	if err != nil || off != 512 {
		t.Fatalf("chunk 1 failed: off=%d err=%v", off, err)
	}
	// Idempotent retry with identical bytes succeeds.
	off, err = a.WriteAttachmentUploadChunk(ctx, sess.UploadID, 0, payload[:512])
	if err != nil || off != 512 {
		t.Fatalf("idempotent retry failed: off=%d err=%v", off, err)
	}
	// Retry with mismatched bytes conflicts.
	bad := bytes.Clone(payload[:512])
	bad[10] ^= 0xff
	if _, err := a.WriteAttachmentUploadChunk(ctx, sess.UploadID, 0, bad); err == nil {
		t.Fatal("expected conflict on mismatched retry bytes")
	}
	// Out-of-order offset conflicts.
	if _, err := a.WriteAttachmentUploadChunk(ctx, sess.UploadID, 600, payload[600:700]); err == nil {
		t.Fatal("expected conflict on skipped offset")
	}
	// Premature commit conflicts.
	if _, err := a.CommitAttachmentUpload(ctx, sess.UploadID); err == nil {
		t.Fatal("expected conflict committing incomplete upload")
	}

	// Write remainder and commit.
	off, err = a.WriteAttachmentUploadChunk(ctx, sess.UploadID, 512, payload[512:])
	if err != nil || off != int64(len(payload)) {
		t.Fatalf("chunk 2 failed: off=%d err=%v", off, err)
	}
	att, err := a.CommitAttachmentUpload(ctx, sess.UploadID)
	if err != nil {
		t.Fatal(err)
	}
	if att.MediaType != "video/mp4" || att.Size != int64(len(payload)) || att.Name != "demo.mp4" {
		t.Fatalf("unexpected committed attachment: %+v", att)
	}
	stored, err := os.ReadFile(a.AttachmentPath(att))
	if err != nil || !bytes.Equal(stored, payload) {
		t.Fatalf("stored bytes mismatch: err=%v len=%d", err, len(stored))
	}
	if _, _, ok := a.AttachmentUploadTarget(sess.UploadID); ok {
		t.Fatal("committed upload session should be removed")
	}
}

func TestChunkedAttachmentUploadLimitsAndAbort(t *testing.T) {
	ctx := t.Context()
	a, agentID, chatID := seedAttachmentApp(t)

	// Reject > 200 MiB on begin.
	if _, err := a.BeginAttachmentUpload(ctx, chatID, "", "huge.mp4", MaxAttachmentBytes+1); err == nil {
		t.Fatal("expected error for file > 200 MiB")
	}

	// Abort cleans up temp directory and blocks subsequent writes.
	sess, err := a.BeginAttachmentUpload(ctx, "", agentID, "draft.mov", 128)
	if err != nil {
		t.Fatal(err)
	}
	st, err := a.lookupAttachmentUpload(sess.UploadID)
	if err != nil {
		t.Fatal(err)
	}
	tempDir := st.dir
	if _, err := a.WriteAttachmentUploadChunk(ctx, sess.UploadID, 0, bytes.Repeat([]byte{1}, 64)); err != nil {
		t.Fatal(err)
	}
	if err := a.AbortAttachmentUpload(ctx, sess.UploadID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(tempDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected temp upload dir %s removed, err=%v", tempDir, err)
	}
	if _, err := a.WriteAttachmentUploadChunk(ctx, sess.UploadID, 64, bytes.Repeat([]byte{1}, 64)); err == nil {
		t.Fatal("expected write after abort to fail")
	}

	// Reject image > 5 MiB on commit.
	pngHeader := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}
	imgSize := int64(MaxImageAttachmentBytes + 1)
	imgSess, err := a.BeginAttachmentUpload(ctx, chatID, "", "big.png", imgSize)
	if err != nil {
		t.Fatal(err)
	}
	chunk := make([]byte, AttachmentUploadChunkBytes)
	copy(chunk, pngHeader)
	for off := int64(0); off < imgSize; {
		n := min(int64(len(chunk)), imgSize-off)
		data := chunk[:n]
		if off > 0 {
			data = make([]byte, n)
		}
		if _, err := a.WriteAttachmentUploadChunk(ctx, imgSess.UploadID, off, data); err != nil {
			t.Fatal(err)
		}
		off += n
	}
	if _, err := a.CommitAttachmentUpload(ctx, imgSess.UploadID); err == nil {
		t.Fatal("expected commit to reject image > 5 MiB")
	}
}

func TestMessageAttachmentTotalLimits(t *testing.T) {
	ctx := t.Context()
	a, agentID, chatID := seedAttachmentApp(t)

	insertAtt := func(id, name, mediaType string, size int64) {
		t.Helper()
		att := model.Attachment{
			ID:        id,
			ChatID:    chatID,
			Name:      name,
			MediaType: mediaType,
			Size:      size,
		}
		p := a.AttachmentPath(att)
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := a.Store.Write(ctx, func(tx *sql.Tx) error {
			_, err := tx.Exec("INSERT INTO attachments(id,chat_id,data) VALUES(?,?,?)", att.ID, chatID, store.JSON(att))
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}

	// Two 180 MiB videos (360 MiB <= 400 MiB) pass.
	insertAtt("v1", "a.mp4", "video/mp4", 180<<20)
	insertAtt("v2", "b.mp4", "video/mp4", 180<<20)
	insertAtt("v3", "c.mp4", "video/mp4", 50<<20)
	if err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		files, err := a.messageAttachments(ctx, tx, chatID, agentID, []string{"v1", "v2"})
		if err != nil || len(files) != 2 {
			t.Fatalf("expected two 180 MiB videos to pass: len=%d err=%v", len(files), err)
		}
		if _, err := a.messageAttachments(ctx, tx, chatID, agentID, []string{"v1", "v2", "v3"}); err == nil {
			t.Fatal("expected 410 MiB total attachments to fail")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// Images stay capped at 20 MiB total.
	for _, id := range []string{"i1", "i2", "i3", "i4", "i5"} {
		insertAtt(id, id+".png", "image/png", 5<<20)
	}
	if err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		if _, err := a.messageAttachments(ctx, tx, chatID, agentID, []string{"i1", "i2", "i3", "i4"}); err != nil {
			t.Fatalf("expected 20 MiB images to pass: %v", err)
		}
		if _, err := a.messageAttachments(ctx, tx, chatID, agentID, []string{"i1", "i2", "i3", "i4", "i5"}); err == nil {
			t.Fatal("expected 25 MiB images to fail")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestChunkedAttachmentReplay(t *testing.T) {
	ctx := t.Context()
	a, agentID, chatID := seedAttachmentApp(t)
	sess, err := a.BeginAttachmentUpload(ctx, "", agentID, "draft.txt", 1)
	if err != nil {
		t.Fatal(err)
	}
	id := sess.UploadID
	if _, err := a.WriteAttachmentUploadChunk(ctx, id, 0, []byte("x")); err != nil {
		t.Fatal(err)
	}

	type result struct {
		file model.Attachment
		err  error
	}
	results := make(chan result, 8)
	for range cap(results) {
		go func() {
			file, err := a.CommitAttachmentUpload(ctx, id)
			results <- result{file, err}
		}()
	}
	for range cap(results) {
		r := <-results
		if r.err != nil || r.file.ID != id || r.file.Size != 1 || r.file.ChatID != "" {
			t.Fatalf("concurrent complete: %+v", r)
		}
	}
	if err := a.AbortAttachmentUpload(ctx, id); err != nil {
		t.Fatal(err)
	}
	if err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		_, err := a.messageAttachments(ctx, tx, chatID, agentID, []string{id})
		return err
	}); err != nil {
		t.Fatal(err)
	}

	dir := a.Store.Dir
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	replay, err := reopened.CommitAttachmentUpload(ctx, id)
	if err != nil || replay.ID != id || replay.ChatID != chatID {
		t.Fatalf("after draft promotion and restart: %+v, %v", replay, err)
	}
	if err := reopened.DeleteAttachment(ctx, id); err != nil {
		t.Fatal(err)
	}
	if _, err := reopened.CommitAttachmentUpload(ctx, id); err == nil {
		t.Fatal("replayed deleted attachment")
	}
}

func TestChunkedAttachmentCommitAbortRace(t *testing.T) {
	a, _, chatID := seedAttachmentApp(t)
	ctx := t.Context()
	for range 15 {
		session, err := a.BeginAttachmentUpload(ctx, chatID, "", "empty.txt", 0)
		if err != nil {
			t.Fatal(err)
		}
		id := session.UploadID
		done := make(chan error, 1)
		go func() { done <- a.AbortAttachmentUpload(ctx, id) }()
		saved, err := a.CommitAttachmentUpload(ctx, id)
		if abortErr := <-done; abortErr != nil {
			t.Fatal(abortErr)
		}
		replay, replayErr := a.CommitAttachmentUpload(ctx, id)
		if err != nil {
			var ae *Error
			if !errors.As(err, &ae) || ae.Status != 404 || replayErr == nil {
				t.Fatalf("abort won: %v, replay: %v", err, replayErr)
			}
		} else if replayErr != nil || replay != saved {
			t.Fatalf("lost published result: %+v, %v", replay, replayErr)
		} else if _, err := os.Stat(a.AttachmentPath(saved)); err != nil {
			t.Fatal(err)
		}
	}
}

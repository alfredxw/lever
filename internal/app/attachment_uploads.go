package app

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/google/uuid"
	"lever/internal/model"
	"lever/internal/store"
)

const (
	attachmentUploadIdleTTL   = 10 * time.Minute
	maxPendingAttachmentCount = 64
	maxPendingAttachmentBytes = 1 << 30 // 1 GiB reserved across in-flight chunked uploads
)

type attachmentUploadState struct {
	mu        sync.Mutex
	id        string
	chatID    string
	agentID   string
	name      string
	size      int64
	offset    int64
	dir       string
	partPath  string
	updatedAt time.Time
	closed    bool
}

func (a *App) attachmentUploadsRoot() string {
	return filepath.Join(a.Store.Dir, "attachments", ".uploads")
}

func validUploadID(id string) bool {
	if id == "" || len(id) > 64 {
		return false
	}
	_, err := uuid.Parse(id)
	return err == nil
}

func (a *App) sweepExpiredAttachmentUploadsLocked(now time.Time) {
	for id, st := range a.attachmentUploads {
		if now.Sub(st.updatedAt) > attachmentUploadIdleTTL {
			delete(a.attachmentUploads, id)
			dir := st.dir
			go func(s *attachmentUploadState, d string) {
				s.mu.Lock()
				s.closed = true
				s.mu.Unlock()
				_ = os.RemoveAll(d)
			}(st, dir)
		}
	}
	entries, err := os.ReadDir(a.attachmentUploadsRoot())
	if err != nil {
		return
	}
	for _, entry := range entries {
		name := entry.Name()
		if _, tracked := a.attachmentUploads[name]; tracked {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		if now.Sub(info.ModTime()) > attachmentUploadIdleTTL {
			_ = os.RemoveAll(filepath.Join(a.attachmentUploadsRoot(), name))
		}
	}
}

// BeginAttachmentUpload creates a staged partial upload so clients across local,
// Hub, LAN, and mobile transports can stream up to MaxAttachmentBytes in bounded
// AttachmentUploadChunkBytes requests without holding the whole file in memory.
func (a *App) BeginAttachmentUpload(ctx context.Context, chatID, agentID, name string, size int64) (model.AttachmentUploadSession, error) {
	var session model.AttachmentUploadSession
	if (chatID == "") == (agentID == "") {
		return session, invalid("Specify either a chat or an agent for attachment upload")
	}
	if size < 0 {
		return session, invalid("Invalid attachment size")
	}
	if size > MaxAttachmentBytes {
		return session, invalid("Each attachment must be at most 200 MiB")
	}
	file, err := newAttachment(chatID, name)
	if err != nil {
		return session, err
	}
	if err := a.validateAttachmentTarget(ctx, chatID, agentID); err != nil {
		return session, err
	}
	nowTime := time.Now().UTC()
	uploadID := file.ID
	dir := filepath.Join(a.attachmentUploadsRoot(), uploadID)
	partPath := filepath.Join(dir, "data.part")

	a.attachmentUploadMu.Lock()
	if a.attachmentUploads == nil {
		a.attachmentUploads = map[string]*attachmentUploadState{}
	}
	a.sweepExpiredAttachmentUploadsLocked(nowTime)
	var reserved int64
	for _, st := range a.attachmentUploads {
		reserved += st.size
	}
	if len(a.attachmentUploads) >= maxPendingAttachmentCount || reserved+size > maxPendingAttachmentBytes {
		a.attachmentUploadMu.Unlock()
		return session, &Error{Status: 429, Message: "Too many attachment uploads are already in progress"}
	}
	st := &attachmentUploadState{
		id:        uploadID,
		chatID:    chatID,
		agentID:   agentID,
		name:      file.Name,
		size:      size,
		dir:       dir,
		partPath:  partPath,
		updatedAt: nowTime,
	}
	a.attachmentUploads[uploadID] = st
	a.attachmentUploadMu.Unlock()

	if err := os.MkdirAll(dir, 0700); err != nil {
		_ = a.dropAttachmentUpload(st)
		return session, err
	}
	f, err := os.OpenFile(partPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		_ = a.dropAttachmentUpload(st)
		return session, err
	}
	if err := f.Close(); err != nil {
		_ = a.dropAttachmentUpload(st)
		return session, err
	}
	return model.AttachmentUploadSession{
		UploadID:     uploadID,
		AttachmentID: uploadID,
		Name:         file.Name,
		Size:         size,
		ChunkBytes:   AttachmentUploadChunkBytes,
		Offset:       0,
		ExpiresAt:    nowTime.Add(attachmentUploadIdleTTL).Format(time.RFC3339Nano),
	}, nil
}

func (a *App) dropAttachmentUpload(st *attachmentUploadState) error {
	a.attachmentUploadMu.Lock()
	delete(a.attachmentUploads, st.id)
	a.attachmentUploadMu.Unlock()
	return os.RemoveAll(st.dir)
}

func (a *App) lookupAttachmentUpload(uploadID string) (*attachmentUploadState, error) {
	if !validUploadID(uploadID) {
		return nil, notFound("Upload session not found")
	}
	a.attachmentUploadMu.Lock()
	st := a.attachmentUploads[uploadID]
	expired := st != nil && time.Since(st.updatedAt) > attachmentUploadIdleTTL
	if expired {
		delete(a.attachmentUploads, uploadID)
	}
	a.attachmentUploadMu.Unlock()
	if st == nil || expired {
		if expired {
			st.mu.Lock()
			st.closed = true
			st.mu.Unlock()
			_ = os.RemoveAll(st.dir)
		}
		return nil, notFound("Upload session not found or expired")
	}
	return st, nil
}

// AttachmentUploadTarget returns the owning chat or agent ID for peer authorization checks.
func (a *App) AttachmentUploadTarget(uploadID string) (chatID, agentID string, ok bool) {
	st, err := a.lookupAttachmentUpload(uploadID)
	if err != nil {
		return "", "", false
	}
	return st.chatID, st.agentID, true
}

// WriteAttachmentUploadChunk appends a sequential chunk at offset. Retrying an
// already-written range with identical bytes succeeds idempotently.
func (a *App) WriteAttachmentUploadChunk(ctx context.Context, uploadID string, offset int64, chunk []byte) (int64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if len(chunk) > AttachmentUploadChunkBytes {
		return 0, invalid(fmt.Sprintf("Chunk exceeds %d bytes", AttachmentUploadChunkBytes))
	}
	st, err := a.lookupAttachmentUpload(uploadID)
	if err != nil {
		return 0, err
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.closed {
		return 0, notFound("Upload session not found or expired")
	}
	if offset < 0 || offset+int64(len(chunk)) > st.size {
		return st.offset, invalid("Chunk offset or length exceeds declared attachment size")
	}
	if len(chunk) == 0 {
		if offset <= st.offset {
			a.touchAttachmentUpload(st)
			return st.offset, nil
		}
		return st.offset, conflict(fmt.Sprintf("Expected upload offset %d", st.offset))
	}
	if offset < st.offset {
		end := offset + int64(len(chunk))
		if end > st.offset {
			return st.offset, conflict(fmt.Sprintf("Expected upload offset %d", st.offset))
		}
		f, err := os.Open(st.partPath)
		if err != nil {
			return st.offset, err
		}
		existing := make([]byte, len(chunk))
		_, rerr := f.ReadAt(existing, offset)
		_ = f.Close()
		if rerr != nil || !bytes.Equal(existing, chunk) {
			return st.offset, conflict(fmt.Sprintf("Expected upload offset %d", st.offset))
		}
		a.touchAttachmentUpload(st)
		return st.offset, nil
	}
	if offset > st.offset {
		return st.offset, conflict(fmt.Sprintf("Expected upload offset %d", st.offset))
	}
	f, err := os.OpenFile(st.partPath, os.O_WRONLY, 0600)
	if err != nil {
		return st.offset, err
	}
	n, werr := f.WriteAt(chunk, offset)
	cerr := f.Close()
	if werr != nil {
		return st.offset, werr
	}
	if cerr != nil {
		return st.offset, cerr
	}
	st.offset += int64(n)
	a.touchAttachmentUpload(st)
	return st.offset, nil
}

func (a *App) touchAttachmentUpload(st *attachmentUploadState) {
	nowTime := time.Now().UTC()
	a.attachmentUploadMu.Lock()
	st.updatedAt = nowTime
	a.attachmentUploadMu.Unlock()
}

// The published row is the receipt, including after a restart or a draft
// moving to its chat. Never recreate an attachment that was deleted.
func (a *App) publishedUpload(ctx context.Context, id string) (model.Attachment, error) {
	file, err := a.Attachment(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return model.Attachment{}, notFound("Upload session not found or expired")
	}
	return file, err
}

// CommitAttachmentUpload verifies the uploaded byte count and media type,
// publishes the attachment into the database, and removes the staging folder.
func (a *App) CommitAttachmentUpload(ctx context.Context, uploadID string) (model.Attachment, error) {
	var file model.Attachment
	st, err := a.lookupAttachmentUpload(uploadID)
	if err != nil {
		if !validUploadID(uploadID) {
			return file, err
		}
		return a.publishedUpload(ctx, uploadID)
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.closed {
		// Another complete may have published while we waited on st.mu.
		return a.publishedUpload(ctx, uploadID)
	}
	if st.offset != st.size {
		return file, conflict(fmt.Sprintf("Upload is incomplete (%d of %d bytes)", st.offset, st.size))
	}
	if err := a.validateAttachmentTarget(ctx, st.chatID, st.agentID); err != nil {
		return file, err
	}
	partFile, err := os.OpenFile(st.partPath, os.O_RDWR, 0600)
	if err != nil {
		return file, err
	}
	info, statErr := partFile.Stat()
	header := make([]byte, 512)
	n, readErr := partFile.ReadAt(header, 0)
	syncErr := partFile.Sync()
	_ = partFile.Close()
	if statErr != nil {
		return file, statErr
	}
	if readErr != nil && !errors.Is(readErr, io.EOF) {
		return file, readErr
	}
	if syncErr != nil {
		return file, syncErr
	}
	if info.Size() != st.size {
		return file, conflict(fmt.Sprintf("Upload size mismatch (%d of %d bytes)", info.Size(), st.size))
	}
	file = model.Attachment{
		ID:        st.id,
		ChatID:    st.chatID,
		Name:      st.name,
		Size:      st.size,
		MediaType: attachmentMediaType(st.name, header[:n]),
	}
	if isImage(file) && file.Size > maxAttachmentImageBytes {
		st.closed = true
		_ = a.dropAttachmentUpload(st)
		return model.Attachment{}, invalid("Images must be at most 5 MiB")
	}
	finalPath := a.AttachmentPath(file)
	if err := os.MkdirAll(filepath.Dir(finalPath), 0700); err != nil {
		return model.Attachment{}, err
	}
	if err := os.Rename(st.partPath, finalPath); err != nil {
		_ = a.removeAttachmentFile(file)
		return model.Attachment{}, err
	}
	err = a.Store.Write(ctx, func(tx *sql.Tx) error {
		if st.agentID != "" {
			_, err := tx.Exec("INSERT INTO draft_attachments(id,agent_id,data) VALUES(?,?,?)", file.ID, st.agentID, store.JSON(file))
			return err
		}
		return insertAttachment(ctx, tx, file)
	})
	if err != nil {
		_ = a.removeAttachmentFile(file)
		st.closed = true
		_ = a.dropAttachmentUpload(st)
		return model.Attachment{}, err
	}
	st.closed = true
	_ = a.dropAttachmentUpload(st)
	return file, nil
}

// AbortAttachmentUpload cancels and deletes a staged upload (idempotent).
func (a *App) AbortAttachmentUpload(_ context.Context, uploadID string) error {
	if !validUploadID(uploadID) {
		return nil
	}
	st, err := a.lookupAttachmentUpload(uploadID)
	if err != nil {
		return os.RemoveAll(filepath.Join(a.attachmentUploadsRoot(), uploadID))
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.closed {
		return nil
	}
	st.closed = true
	return a.dropAttachmentUpload(st)
}

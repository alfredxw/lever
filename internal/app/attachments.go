package app

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"lever/internal/model"
	"lever/internal/store"
)

const (
	MaxAttachmentBytes           = model.MaxAttachmentBytes
	MaxTotalAttachmentBytes      = model.MaxTotalAttachmentBytes
	MaxImageAttachmentBytes      = model.MaxImageAttachmentBytes
	MaxTotalImageAttachmentBytes = model.MaxTotalImageAttachmentBytes
	MaxSingleShotAttachmentBytes = model.MaxSingleShotAttachmentBytes
	AttachmentUploadChunkBytes   = model.AttachmentUploadChunkBytes
	MaxAttachments               = 8
	maxAttachmentImageBytes      = model.MaxImageAttachmentBytes
)

func (a *App) AttachmentPath(file model.Attachment) string {
	return filepath.Join(a.Store.Dir, "attachments", file.ID, file.Name)
}

func (a *App) Attachment(ctx context.Context, id string) (model.Attachment, error) {
	return store.Get[model.Attachment](ctx, a.Store.ReadDB(), "SELECT data FROM attachments WHERE id=? UNION ALL SELECT data FROM draft_attachments WHERE id=?", id, id)
}

func (a *App) Upload(ctx context.Context, chatID, name string, reader io.Reader) (model.Attachment, error) {
	return a.upload(ctx, chatID, "", name, reader)
}

func (a *App) UploadDraft(ctx context.Context, agentID, name string, reader io.Reader) (model.Attachment, error) {
	return a.upload(ctx, "", agentID, name, reader)
}

func (a *App) upload(ctx context.Context, chatID, agentID, name string, reader io.Reader) (model.Attachment, error) {
	file, err := newAttachment(chatID, name)
	if err != nil {
		return file, err
	}
	if err := a.validateAttachmentTarget(ctx, chatID, agentID); err != nil {
		return file, err
	}
	file, err = a.writeAttachment(file, reader)
	if err != nil {
		return file, err
	}
	err = a.Store.Write(ctx, func(tx *sql.Tx) error {
		if agentID != "" {
			_, err := tx.Exec("INSERT INTO draft_attachments(id,agent_id,data) VALUES(?,?,?)", file.ID, agentID, store.JSON(file))
			return err
		}
		return insertAttachment(ctx, tx, file)
	})
	if err != nil {
		_ = a.removeAttachmentFile(file)
	}
	return file, err
}

func newAttachment(chatID, name string) (model.Attachment, error) {
	file := model.Attachment{ID: ID(), ChatID: chatID, Name: filepath.Base(strings.ReplaceAll(name, "\\", "/"))}
	if file.Name == "." || !filepath.IsLocal(file.Name) || len(file.Name) > 240 || strings.ContainsAny(file.Name, "\x00\r\n") {
		return file, invalid("Invalid attachment name")
	}
	return file, nil
}

func insertAttachment(ctx context.Context, tx *sql.Tx, file model.Attachment) error {
	_, err := tx.ExecContext(ctx, "INSERT INTO attachments(id,chat_id,data) VALUES(?,?,?)", file.ID, file.ChatID, store.JSON(file))
	return err
}

func (a *App) removeAttachmentFile(file model.Attachment) error {
	return os.RemoveAll(filepath.Dir(a.AttachmentPath(file)))
}

// The caller publishes the attachment and removes its file if publication fails.
func (a *App) writeAttachment(file model.Attachment, reader io.Reader) (model.Attachment, error) {
	dir := filepath.Dir(a.AttachmentPath(file))
	if err := os.MkdirAll(dir, 0700); err != nil {
		return file, err
	}
	written := false
	defer func() {
		if !written {
			_ = a.removeAttachmentFile(file)
		}
	}()
	out, err := os.OpenFile(a.AttachmentPath(file), os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil {
		return file, err
	}
	defer out.Close()
	file.Size, err = io.Copy(out, io.LimitReader(reader, MaxAttachmentBytes+1))
	if err != nil {
		return file, err
	}
	if file.Size > MaxAttachmentBytes {
		return file, invalid("Each attachment must be at most 200 MiB")
	}
	header := make([]byte, 512)
	n, err := out.ReadAt(header, 0)
	if err != nil && !errors.Is(err, io.EOF) {
		return file, err
	}
	file.MediaType = attachmentMediaType(file.Name, header[:n])
	if isImage(file) && file.Size > maxAttachmentImageBytes {
		return file, invalid("Images must be at most 5 MiB")
	}
	if err = out.Sync(); err != nil {
		return file, err
	}
	written = true
	return file, nil
}

var videoMediaTypesByExt = map[string]string{
	".avi":  "video/x-msvideo",
	".m4v":  "video/mp4",
	".mkv":  "video/x-matroska",
	".mov":  "video/quicktime",
	".mp4":  "video/mp4",
	".ogv":  "video/ogg",
	".webm": "video/webm",
}

func normalizeBaseMediaType(mediaType string) string {
	return strings.ToLower(strings.TrimSpace(strings.SplitN(mediaType, ";", 2)[0]))
}

// IsVideoMediaType reports whether mediaType represents a real video container
// (excluding MPEG-TS types commonly misassigned to TypeScript source files).
func IsVideoMediaType(mediaType string) bool {
	base := normalizeBaseMediaType(mediaType)
	if !strings.HasPrefix(base, "video/") || base == "video/" || base == "video/*" {
		return false
	}
	return base != "video/mp2t" && base != "video/vnd.dlna.mpeg-tts"
}

// IsInlineVideoMediaType reports whether a browser/native player can stream the
// attachment inline with its recorded MIME type.
func IsInlineVideoMediaType(mediaType string) bool {
	switch normalizeBaseMediaType(mediaType) {
	case "video/mp4", "video/webm", "video/quicktime", "video/ogg":
		return true
	}
	return false
}

func (a *App) validateAttachmentTarget(ctx context.Context, chatID, agentID string) error {
	if agentID != "" {
		agent, err := store.Get[model.Agent](ctx, a.Store.DB, "SELECT data FROM agents WHERE id=?", agentID)
		if err != nil {
			return err
		}
		if agent.Archived {
			return conflict("Agent is archived")
		}
		return nil
	}
	if _, err := store.Get[model.Chat](ctx, a.Store.DB, "SELECT data FROM chats WHERE id=?", chatID); err != nil {
		return err
	}
	return nil
}

func attachmentMediaType(name string, header []byte) string {
	mediaType := http.DetectContentType(header)
	ext := strings.ToLower(filepath.Ext(name))
	switch mediaType {
	case "audio/wave", "audio/x-wav":
		return "audio/wav"
	case "video/avi":
		return "video/x-msvideo"
	case "video/mp2t", "video/vnd.dlna.mpeg-tts":
		if ext == ".ts" || ext == ".mts" || ext == ".cts" {
			return "text/plain; charset=utf-8"
		}
		return "application/octet-stream"
	case "application/ogg":
		if bytes.Contains(header, []byte("OpusHead")) || bytes.Contains(header, []byte("\x01vorbis")) {
			return "audio/ogg"
		}
		if ext == ".ogv" {
			return "video/ogg"
		}
	case "video/mp4", "application/octet-stream":
		if (mediaType == "video/mp4" && ext == ".m4a") || (len(header) >= 12 && string(header[4:12]) == "ftypM4A ") {
			return "audio/mp4"
		}
		if bytes.HasPrefix(header, []byte("fLaC")) {
			return "audio/flac"
		}
		if ext == ".aac" && len(header) >= 7 && header[0] == 0xff && header[1]&0xf6 == 0xf0 {
			return "audio/aac"
		}
		if ext == ".mp3" && len(header) >= 4 && header[0] == 0xff && header[1]&0xe6 == 0xe2 && header[1]&0x18 != 0x08 && header[2]>>4 != 0xf && header[2]&0x0c != 0x0c {
			return "audio/mpeg"
		}
		if mediaType == "application/octet-stream" {
			if videoType, ok := videoMediaTypesByExt[ext]; ok {
				return videoType
			}
		}
	case "video/webm":
		if ext == ".weba" {
			return "audio/webm"
		}
	}
	return mediaType
}

func isImage(file model.Attachment) bool {
	switch file.MediaType {
	case "image/png", "image/jpeg", "image/webp", "image/gif":
		return true
	}
	return false
}

func (a *App) DeleteAttachment(ctx context.Context, id string) error {
	var file model.Attachment
	err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		var err error
		file, err = store.Get[model.Attachment](ctx, tx, "SELECT data FROM attachments WHERE id=? UNION ALL SELECT data FROM draft_attachments WHERE id=?", id, id)
		if err != nil {
			return err
		}
		var used int
		if err = tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM run_attachments WHERE attachment_id=?", id).Scan(&used); err != nil {
			return err
		}
		if used > 0 {
			return conflict("Attachment is already part of a sent message")
		}
		if file.ChatID == "" {
			_, err = tx.Exec("DELETE FROM draft_attachments WHERE id=?", id)
		} else {
			_, err = tx.Exec("DELETE FROM attachments WHERE id=?", id)
		}
		return err
	})
	if err != nil {
		return err
	}
	return a.removeAttachmentFile(file)
}

// Preserve IDs on the request. Only the provider receives host-local paths.
func (a *App) questionFileAnswer(ctx context.Context, tx *sql.Tx, req model.Request, ans model.Answer) (model.Answer, error) {
	if req.Kind != "question" || !ans.Allow || req.ChatID == "" {
		return ans, invalid("Unexpected question attachment")
	}
	var ids, keys []string
	for key, list := range ans.AttachmentIDs {
		allowed := false
		for _, q := range req.Questions {
			if q.ID == key {
				allowed = q.AllowAttachments && q.AllowsCustom() && !q.Secret && q.InputType == ""
			}
		}
		if !allowed || len(list) == 0 || len(ids)+len(list) > MaxAttachments {
			return ans, invalid("Unsupported question attachment or too many files")
		}
		for _, id := range list {
			keys = append(keys, key)
			ids = append(ids, id)
		}
	}
	files, err := a.messageAttachments(ctx, tx, req.ChatID, "", ids)
	if err != nil {
		return ans, err
	}
	values := map[string][]string{}
	for k, v := range ans.Answers {
		values[k] = append([]string(nil), v...)
	}
	for i, file := range files {
		if _, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO run_attachments(run_id,attachment_id) VALUES(?,?)", req.RunID, file.ID); err != nil {
			return ans, err
		}
		k := keys[i]
		if len(values[k]) == 0 {
			values[k] = []string{""}
		}
		last := len(values[k]) - 1
		if values[k][last] != "" {
			values[k][last] += "\n"
		}
		values[k][last] += "Attachment: " + a.AttachmentPath(file)
	}
	ans.Answers = values
	return ans, nil
}

package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"slices"
	"strings"
	"time"

	"lever/internal/analytics"
	"lever/internal/app"
	"lever/internal/model"
)

func (s *Server) sendCLIMessage(w http.ResponseWriter, r *http.Request) {
	var in model.SendInput
	var files *multipart.Reader
	if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
		r.Body = http.MaxBytesReader(w, r.Body, model.MaxTotalAttachmentBytes+(3<<20))
		var err error
		files, err = r.MultipartReader()
		if err != nil {
			respond(w, nil, cliInvalid("Invalid multipart message"))
			return
		}
		metadata, err := files.NextPart()
		if err != nil || metadata.FormName() != "message" {
			respond(w, nil, cliInvalid("Missing message metadata"))
			return
		}
		raw, err := io.ReadAll(io.LimitReader(metadata, (2<<20)+1))
		if err != nil || len(raw) > 2<<20 || json.Unmarshal(raw, &in) != nil {
			respond(w, nil, cliInvalid("Invalid message metadata"))
			return
		}
	} else if err := read(w, r, &in); err != nil {
		respond(w, nil, err)
		return
	}
	target := strings.TrimSpace(in.ChatID)
	if target == "" {
		target = strings.TrimSpace(in.AgentID)
	}
	detail := fmt.Sprintf("Send message to %s", target)
	if files != nil {
		detail += " with uploaded files"
	}
	if !s.requireOperatorWriteApproval(w, r, app.CLIAccessAction{Title: "Send message via Lever CLI", Detail: detail}) {
		return
	}
	if err := s.App.ResolveCLIReferences(r.Context(), in.References); err != nil {
		respond(w, nil, err)
		return
	}
	var uploaded []string
	var fingerprints []app.CLIUpload
	defer func() {
		if len(uploaded) == 0 {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		for _, id := range uploaded {
			_ = s.App.DeleteAttachment(ctx, id)
		}
	}()
	if files != nil {
		_ = http.NewResponseController(w).SetReadDeadline(time.Time{})
		for {
			part, err := files.NextPart()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil || part.FormName() != "file" || part.FileName() == "" || len(in.AttachmentIDs) >= app.MaxAttachments {
				respond(w, nil, cliInvalid("Invalid file part or too many files"))
				return
			}
			hasher := sha256.New()
			content := io.TeeReader(part, hasher)
			var file model.Attachment
			if in.ChatID != "" {
				file, err = s.App.Upload(r.Context(), in.ChatID, part.FileName(), content)
			} else {
				file, err = s.App.UploadDraft(r.Context(), in.AgentID, part.FileName(), content)
			}
			if err != nil {
				respond(w, nil, err)
				return
			}
			fingerprints = append(fingerprints, app.CLIUpload{Name: file.Name, SHA256: [32]byte(hasher.Sum(nil))})
			uploaded = append(uploaded, file.ID)
			in.AttachmentIDs = append(in.AttachmentIDs, file.ID)
		}
	}
	v, err := s.App.SendCLI(app.WithAnalyticsSurface(r.Context(), analytics.SurfaceCLI), in, fingerprints)
	if err == nil {
		uploaded = slices.DeleteFunc(uploaded, func(id string) bool {
			return slices.ContainsFunc(v.Attachments, func(file model.Attachment) bool { return file.ID == id })
		})
	}
	respond(w, v, err)
}

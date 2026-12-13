package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"os"
	"path/filepath"
	"time"

	"lever/internal/app"
	"lever/internal/model"
)

func sendTimeout(files []string) time.Duration {
	if len(files) > 0 {
		return 0
	}
	return 15 * time.Second
}

type messageUpload struct {
	*io.PipeReader
	contentType string
}

// Stream the same message metadata and file contents together so the host
// authorizes a single send and owns cleanup if any part fails.
func newMessageUpload(input model.SendInput, paths []string) (*messageUpload, error) {
	if len(paths)+len(input.AttachmentIDs) > app.MaxAttachments {
		return nil, fmt.Errorf("at most %d attachments", app.MaxAttachments)
	}
	for _, path := range paths {
		fi, err := os.Stat(path)
		if err != nil {
			return nil, err
		}
		if !fi.Mode().IsRegular() || fi.Size() > model.MaxAttachmentBytes {
			return nil, fmt.Errorf("invalid file or file too large: %s", path)
		}
	}
	reader, writer := io.Pipe()
	form := multipart.NewWriter(writer)
	upload := &messageUpload{reader, form.FormDataContentType()}
	go func() {
		err := writeMessageParts(form, input, paths)
		if err == nil {
			err = form.Close()
		}
		_ = writer.CloseWithError(err)
	}()
	return upload, nil
}

func writeMessageParts(form *multipart.Writer, input model.SendInput, paths []string) error {
	field, err := form.CreateFormField("message")
	if err != nil {
		return err
	}
	if err = json.NewEncoder(field).Encode(input); err != nil {
		return err
	}
	for _, path := range paths {
		part, err := form.CreateFormFile("file", filepath.Base(path))
		if err != nil {
			return err
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		_, err = io.Copy(part, f)
		f.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

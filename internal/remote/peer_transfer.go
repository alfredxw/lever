package remote

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"lever/internal/app"
	"lever/internal/model"
	p "lever/internal/remoteproto"
	"lever/internal/workspace"
)

func (q *peerRequest) transferRead(w http.ResponseWriter, r *http.Request) (any, error) {
	rawPath := r.URL.Query().Get("path")
	resolved, err := ValidateTransferReadPath(rawPath, q.host.App.Store.Dir)
	if err != nil {
		return nil, &app.Error{Status: http.StatusForbidden, Message: err.Error()}
	}
	return nil, serveTransferRead(w, resolved, q.host.App.Store.Dir)
}

func (q *peerRequest) transferWrite(w http.ResponseWriter, r *http.Request) (any, error) {
	if q.policy.readOnly || q.actor.draining {
		return nil, os.ErrPermission
	}
	qParams := r.URL.Query()
	dest := qParams.Get("dest")
	kind := qParams.Get("kind")
	if kind == "" {
		kind = r.Header.Get("X-Lever-Kind")
	}
	if kind != "dir" {
		kind = "file"
	}
	name := qParams.Get("name")
	if name == "" {
		name = r.Header.Get("X-Lever-Name")
	}
	expectedSHA := strings.ToLower(strings.TrimSpace(qParams.Get("sha256")))
	if expectedSHA == "" {
		expectedSHA = strings.ToLower(strings.TrimSpace(r.Header.Get("X-Lever-Sha256")))
	}
	overwrite := qParams.Get("overwrite") == "true" || qParams.Get("overwrite") == "1"

	res, err := receiveTransferWrite(r.Body, dest, name, kind, expectedSHA, overwrite, q.host.App.Store.Dir)
	if err != nil {
		return nil, err
	}
	res.DestNode = q.host.App.Store.DeviceID
	return res, nil
}

func serveTransferRead(w http.ResponseWriter, resolvedPath, leverDataDir string) error {
	info, err := os.Stat(resolvedPath)
	if err != nil {
		return err
	}
	baseName := filepath.Base(resolvedPath)
	if !info.IsDir() {
		if info.Size() > maxTransferBytes {
			return &app.Error{Status: http.StatusRequestEntityTooLarge, Message: fmt.Sprintf("File exceeds %d MiB transfer limit", maxTransferBytes>>20)}
		}
		sum, err := hashFileSHA256(resolvedPath)
		if err != nil {
			return err
		}
		f, err := os.Open(resolvedPath)
		if err != nil {
			return err
		}
		defer f.Close()
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("X-Lever-Kind", "file")
		w.Header().Set("X-Lever-Name", baseName)
		w.Header().Set("X-Lever-Sha256", sum)
		w.Header().Set("Content-Length", strconv.FormatInt(info.Size(), 10))
		_, _ = io.Copy(w, io.LimitReader(f, maxTransferBytes))
		return nil
	}

	// Directory transfer: build a bounded temporary zip skipping secrets and escaping symlinks.
	tmpZip, err := os.CreateTemp("", "lever-xfer-dir-*.zip")
	if err != nil {
		return err
	}
	tmpPath := tmpZip.Name()
	defer os.Remove(tmpPath)

	zw := zip.NewWriter(tmpZip)
	var totalBytes int64
	walkErr := filepath.WalkDir(resolvedPath, func(curr string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(resolvedPath, curr)
		if err != nil || rel == "." {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil // Never follow symlinks inside transferred directories.
		}
		if d.IsDir() {
			if workspace.IsSensitiveCredentialDir(d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if isSecretFilename(d.Name()) || isWithinDir(curr, leverDataDir) {
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return nil
		}
		totalBytes += fi.Size()
		if totalBytes > maxTransferBytes {
			return &app.Error{Status: http.StatusRequestEntityTooLarge, Message: "Directory exceeds 512 MiB transfer limit"}
		}
		hdr, err := zip.FileInfoHeader(fi)
		if err != nil {
			return err
		}
		hdr.Name = filepath.ToSlash(rel)
		hdr.Method = zip.Deflate
		entryWriter, err := zw.CreateHeader(hdr)
		if err != nil {
			return err
		}
		f, err := os.Open(curr)
		if err != nil {
			return err
		}
		_, copyErr := io.Copy(entryWriter, io.LimitReader(f, maxTransferBytes))
		f.Close()
		return copyErr
	})
	closeErr := zw.Close()
	_ = tmpZip.Close()
	if walkErr != nil {
		return walkErr
	}
	if closeErr != nil {
		return closeErr
	}
	zipInfo, err := os.Stat(tmpPath)
	if err != nil {
		return err
	}
	sum, err := hashFileSHA256(tmpPath)
	if err != nil {
		return err
	}
	zf, err := os.Open(tmpPath)
	if err != nil {
		return err
	}
	defer zf.Close()
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("X-Lever-Kind", "dir")
	w.Header().Set("X-Lever-Name", baseName)
	w.Header().Set("X-Lever-Sha256", sum)
	w.Header().Set("Content-Length", strconv.FormatInt(zipInfo.Size(), 10))
	_, _ = io.Copy(w, zf)
	return nil
}

func receiveTransferWrite(body io.Reader, rawDest, sourceBase, kind, expectedSHA string, overwrite bool, leverDataDir string) (model.FileTransferResult, error) {
	targetPath, err := ValidateTransferWritePath(rawDest, sourceBase, leverDataDir)
	if err != nil {
		return model.FileTransferResult{}, &app.Error{Status: http.StatusForbidden, Message: err.Error()}
	}
	if !overwrite {
		if _, err := os.Lstat(targetPath); err == nil {
			return model.FileTransferResult{}, &app.Error{Status: http.StatusConflict, Message: "Destination already exists (pass overwrite=true to replace)"}
		}
	} else {
		// Remove any pre-existing symlink at targetPath so rename/mkdir never follows a dangling/hostile symlink.
		if fi, err := os.Lstat(targetPath); err == nil && fi.Mode()&os.ModeSymlink != 0 {
			_ = os.Remove(targetPath)
		}
	}
	if err := os.MkdirAll(filepath.Dir(targetPath), 0o755); err != nil {
		return model.FileTransferResult{}, err
	}

	tmp, err := os.CreateTemp(filepath.Dir(targetPath), ".lever-xfer-*")
	if err != nil {
		return model.FileTransferResult{}, err
	}
	tmpPath := tmp.Name()
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.Remove(tmpPath)
		}
	}()

	h := sha256.New()
	limited := io.LimitReader(body, maxTransferBytes+1)
	n, err := io.Copy(io.MultiWriter(tmp, h), limited)
	closeErr := tmp.Close()
	if err != nil {
		return model.FileTransferResult{}, err
	}
	if closeErr != nil {
		return model.FileTransferResult{}, closeErr
	}
	if n > maxTransferBytes {
		return model.FileTransferResult{}, &app.Error{Status: http.StatusRequestEntityTooLarge, Message: "Transfer exceeds 512 MiB limit"}
	}
	actualSHA := hex.EncodeToString(h.Sum(nil))
	if expectedSHA != "" && actualSHA != expectedSHA {
		return model.FileTransferResult{}, &app.Error{Status: http.StatusBadRequest, Message: "SHA-256 verification failed"}
	}

	if kind == "dir" {
		if err := extractZipSafely(tmpPath, targetPath, overwrite); err != nil {
			return model.FileTransferResult{}, err
		}
		return model.FileTransferResult{
			DestPath: targetPath,
			Bytes:    n,
			SHA256:   actualSHA,
			Kind:     "dir",
		}, nil
	}

	if err := os.Rename(tmpPath, targetPath); err != nil {
		return model.FileTransferResult{}, err
	}
	cleanupTmp = false
	return model.FileTransferResult{
		DestPath: targetPath,
		Bytes:    n,
		SHA256:   actualSHA,
		Kind:     "file",
	}, nil
}

func extractZipSafely(zipPath, destDir string, overwrite bool) error {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return &app.Error{Status: http.StatusBadRequest, Message: "Invalid zip payload"}
	}
	defer zr.Close()

	// Extract into a sibling staging directory first so a malformed or blocked
	// archive never partially clobbers an existing destination tree.
	stageDir, err := os.MkdirTemp(filepath.Dir(destDir), ".lever-xfer-dir-*")
	if err != nil {
		return err
	}
	cleanupStage := true
	defer func() {
		if cleanupStage {
			_ = os.RemoveAll(stageDir)
		}
	}()

	cleanStage := filepath.Clean(stageDir) + string(filepath.Separator)
	var total int64
	for _, f := range zr.File {
		if f.Mode()&os.ModeSymlink != 0 {
			continue
		}
		relSlash := filepath.ToSlash(filepath.Clean(filepath.FromSlash(f.Name)))
		outPath := filepath.Clean(filepath.Join(stageDir, filepath.FromSlash(f.Name)))
		if !strings.HasPrefix(outPath, cleanStage) {
			return &app.Error{Status: http.StatusBadRequest, Message: "Zip entry escapes destination directory"}
		}
		// Validate the final logical destination path against write guards (.git/hooks, .zshrc, etc.).
		finalEntryPath := filepath.Clean(filepath.Join(destDir, filepath.FromSlash(relSlash)))
		if err := checkForbiddenWriteTarget(finalEntryPath); err != nil {
			return &app.Error{Status: http.StatusForbidden, Message: err.Error()}
		}
		if isSecretFilename(filepath.Base(finalEntryPath)) {
			return &app.Error{Status: http.StatusForbidden, Message: "Archive contains forbidden secret or key file"}
		}
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(outPath, 0o755); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
			return err
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		outFile, err := os.OpenFile(outPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
		if err != nil {
			rc.Close()
			return err
		}
		written, copyErr := io.Copy(outFile, io.LimitReader(rc, maxTransferBytes-total+1))
		rc.Close()
		closeErr := outFile.Close()
		total += written
		if copyErr != nil {
			return copyErr
		}
		if closeErr != nil {
			return closeErr
		}
		if total > maxTransferBytes {
			return &app.Error{Status: http.StatusRequestEntityTooLarge, Message: "Extracted archive exceeds transfer limit"}
		}
	}

	if overwrite {
		_ = os.RemoveAll(destDir)
	}
	if err := os.Rename(stageDir, destDir); err != nil {
		return err
	}
	cleanupStage = false
	return nil
}

func hashFileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// ListTransferNodes returns paired remote nodes available for file transfer.
func (h *Host) ListTransferNodes() []model.TransferNodeSummary {
	h.nodesMu.RLock()
	defer h.nodesMu.RUnlock()
	out := make([]model.TransferNodeSummary, 0, len(h.nodes))
	for _, n := range h.nodes {
		st := n.router.Status()
		if st.NodeID == "" {
			continue
		}
		out = append(out, model.TransferNodeSummary{
			ID:          st.NodeID,
			Name:        st.Name,
			Online:      st.Online,
			AccessLevel: string(st.AccessLevel),
			ReadOnlyFS:  st.ReadOnlyFS,
		})
	}
	return out
}

func (h *Host) lookupNodeByIDOrName(query string) *connectedNode {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil
	}
	h.nodesMu.RLock()
	defer h.nodesMu.RUnlock()
	if n, ok := h.nodes[query]; ok {
		return n
	}
	for _, n := range h.nodes {
		st := n.router.Status()
		if strings.EqualFold(st.Name, query) {
			return n
		}
	}
	return nil
}

func (h *Host) isLocalNodeSpec(spec string) bool {
	spec = strings.TrimSpace(spec)
	return spec == "" || spec == "local" || spec == h.App.Store.DeviceID
}

// TransferFile copies a file or directory across paired nodes (local->remote,
// remote->local, or remote->remote) with SHA-256 integrity verification and
// secret/startup path guards.
func (h *Host) TransferFile(ctx context.Context, req model.FileTransferRequest) (model.FileTransferResult, error) {
	srcLocal := h.isLocalNodeSpec(req.SourceNode)
	dstLocal := h.isLocalNodeSpec(req.DestNode)
	if srcLocal && dstLocal {
		return model.FileTransferResult{}, &app.Error{Status: 400, Message: "Specify a remote sourceNode or destNode"}
	}
	if strings.TrimSpace(req.SourcePath) == "" {
		return model.FileTransferResult{}, &app.Error{Status: 400, Message: "sourcePath is required"}
	}

	// Stage source bytes (file or zipped dir) into a bounded temp file so we can
	// compute/verify SHA-256 and pass an exact Content-Length / body to peer Open.
	var payloadPath string
	var cleanupPayload func()
	var kind, baseName, shaSum string
	var resolvedSrcPath string

	if srcLocal {
		resolved, err := ValidateTransferReadPath(req.SourcePath, h.App.Store.Dir)
		if err != nil {
			return model.FileTransferResult{}, &app.Error{Status: http.StatusForbidden, Message: err.Error()}
		}
		resolvedSrcPath = resolved
		info, err := os.Stat(resolved)
		if err != nil {
			return model.FileTransferResult{}, err
		}
		baseName = filepath.Base(resolved)
		if !info.IsDir() {
			if info.Size() > maxTransferBytes {
				return model.FileTransferResult{}, &app.Error{Status: http.StatusRequestEntityTooLarge, Message: "File exceeds 512 MiB transfer limit"}
			}
			sum, err := hashFileSHA256(resolved)
			if err != nil {
				return model.FileTransferResult{}, err
			}
			kind = "file"
			shaSum = sum
			payloadPath = resolved
			cleanupPayload = func() {}
		} else {
			tmp, err := os.CreateTemp("", "lever-xfer-src-*.zip")
			if err != nil {
				return model.FileTransferResult{}, err
			}
			tmpPath := tmp.Name()
			tmp.Close()
			cleanupPayload = func() { _ = os.Remove(tmpPath) }
			// Reuse serveTransferRead via an in-file ResponseRecorder? Simpler: write zip directly.
			if err := buildTransferZip(resolved, tmpPath, h.App.Store.Dir); err != nil {
				cleanupPayload()
				return model.FileTransferResult{}, err
			}
			sum, err := hashFileSHA256(tmpPath)
			if err != nil {
				cleanupPayload()
				return model.FileTransferResult{}, err
			}
			kind = "dir"
			shaSum = sum
			payloadPath = tmpPath
		}
	} else {
		srcNode := h.lookupNodeByIDOrName(req.SourceNode)
		if srcNode == nil {
			return model.FileTransferResult{}, &app.Error{Status: 404, Message: "Source node not found"}
		}
		q := url.Values{"path": {req.SourcePath}}.Encode()
		resp, err := srcNode.router.Open(ctx, http.MethodGet, "/transfer/read?"+q, nil, nil)
		if err != nil {
			return model.FileTransferResult{}, err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
			return model.FileTransferResult{}, &app.Error{Status: resp.StatusCode, Message: strings.TrimSpace(string(msg))}
		}
		kind = resp.Header.Get("X-Lever-Kind")
		if kind != "dir" {
			kind = "file"
		}
		baseName = resp.Header.Get("X-Lever-Name")
		if baseName == "" {
			baseName = filepath.Base(req.SourcePath)
		}
		shaSum = strings.ToLower(strings.TrimSpace(resp.Header.Get("X-Lever-Sha256")))
		resolvedSrcPath = req.SourcePath

		if dstLocal {
			res, err := receiveTransferWrite(resp.Body, req.DestPath, baseName, kind, shaSum, req.Overwrite, h.App.Store.Dir)
			if err != nil {
				return model.FileTransferResult{}, err
			}
			res.SourceNode = srcNode.router.Status().NodeID
			res.SourcePath = resolvedSrcPath
			res.DestNode = h.App.Store.DeviceID
			return res, nil
		}

		// Remote -> Remote: spool to temp file, verify SHA, then push to dest node.
		tmp, err := os.CreateTemp("", "lever-xfer-relay-*")
		if err != nil {
			return model.FileTransferResult{}, err
		}
		tmpPath := tmp.Name()
		cleanupPayload = func() { _ = os.Remove(tmpPath) }
		hasher := sha256.New()
		n, copyErr := io.Copy(io.MultiWriter(tmp, hasher), io.LimitReader(resp.Body, maxTransferBytes+1))
		tmp.Close()
		if copyErr != nil || n > maxTransferBytes {
			cleanupPayload()
			if n > maxTransferBytes {
				return model.FileTransferResult{}, &app.Error{Status: http.StatusRequestEntityTooLarge, Message: "Transfer exceeds 512 MiB limit"}
			}
			return model.FileTransferResult{}, copyErr
		}
		actual := hex.EncodeToString(hasher.Sum(nil))
		if shaSum != "" && actual != shaSum {
			cleanupPayload()
			return model.FileTransferResult{}, &app.Error{Status: http.StatusBadGateway, Message: "Source SHA-256 mismatch"}
		}
		shaSum = actual
		payloadPath = tmpPath
	}
	defer cleanupPayload()

	dstNode := h.lookupNodeByIDOrName(req.DestNode)
	if dstNode == nil {
		return model.FileTransferResult{}, &app.Error{Status: 404, Message: "Destination node not found"}
	}
	payloadBytes, err := os.ReadFile(payloadPath)
	if err != nil {
		return model.FileTransferResult{}, err
	}
	q := url.Values{
		"dest":   {req.DestPath},
		"kind":   {kind},
		"name":   {baseName},
		"sha256": {shaSum},
	}
	if req.Overwrite {
		q.Set("overwrite", "true")
	}
	hdr := http.Header{
		"Content-Type":   {"application/octet-stream"},
		"X-Lever-Kind":   {kind},
		"X-Lever-Name":   {baseName},
		"X-Lever-Sha256": {shaSum},
	}
	resp, err := dstNode.router.Open(ctx, http.MethodPost, "/transfer/write?"+q.Encode(), payloadBytes, hdr)
	if err != nil {
		return model.FileTransferResult{}, err
	}
	defer resp.Body.Close()
	rawResp, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if resp.StatusCode != http.StatusOK {
		return model.FileTransferResult{}, &app.Error{Status: resp.StatusCode, Message: strings.TrimSpace(string(rawResp))}
	}
	var res model.FileTransferResult
	if err := json.Unmarshal(rawResp, &res); err != nil {
		return model.FileTransferResult{}, fmt.Errorf("decode transfer response: %w", err)
	}
	if srcLocal {
		res.SourceNode = h.App.Store.DeviceID
	} else if srcNode := h.lookupNodeByIDOrName(req.SourceNode); srcNode != nil {
		res.SourceNode = srcNode.router.Status().NodeID
	}
	res.SourcePath = resolvedSrcPath
	if res.DestNode == "" {
		res.DestNode = dstNode.router.Status().NodeID
	}
	return res, nil
}

func buildTransferZip(dirPath, outZipPath, leverDataDir string) error {
	f, err := os.Create(outZipPath)
	if err != nil {
		return err
	}
	zw := zip.NewWriter(f)
	var total int64
	walkErr := filepath.WalkDir(dirPath, func(curr string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dirPath, curr)
		if err != nil || rel == "." {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		if d.IsDir() {
			if workspace.IsSensitiveCredentialDir(d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if isSecretFilename(d.Name()) || isWithinDir(curr, leverDataDir) {
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return nil
		}
		total += fi.Size()
		if total > maxTransferBytes {
			return &app.Error{Status: http.StatusRequestEntityTooLarge, Message: "Directory exceeds 512 MiB transfer limit"}
		}
		hdr, err := zip.FileInfoHeader(fi)
		if err != nil {
			return err
		}
		hdr.Name = filepath.ToSlash(rel)
		hdr.Method = zip.Deflate
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			return err
		}
		src, err := os.Open(curr)
		if err != nil {
			return err
		}
		_, copyErr := io.Copy(w, io.LimitReader(src, maxTransferBytes))
		src.Close()
		return copyErr
	})
	closeErr := zw.Close()
	_ = f.Close()
	if walkErr != nil {
		return walkErr
	}
	if closeErr != nil {
		return closeErr
	}
	_ = p.AccessWorkspace // keep remoteproto import used if needed
	return nil
}

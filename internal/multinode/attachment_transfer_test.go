package multinode

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"lever/internal/lanclient"
	"lever/internal/model"
	p "lever/internal/remoteproto"
)

func newTestMobileDir(t *testing.T, handler http.Handler) (*MobileDirectory, string) {
	t.Helper()
	hostID := p.NewID()
	ctrlID := p.NewID()
	hostPub, hostPriv, _ := ed25519.GenerateKey(rand.Reader)
	ctrlPub, ctrlPriv, _ := ed25519.GenerateKey(rand.Reader)

	sn, _ := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	leaf := x509.Certificate{
		SerialNumber: sn,
		NotBefore:    time.Now().Add(-time.Minute),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, _ := x509.CreateCertificate(rand.Reader, &leaf, &leaf, hostPub, hostPriv)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: handler}
	go srv.Serve(tls.NewListener(ln, &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: hostPriv}},
	}))
	t.Cleanup(func() { _ = srv.Close() })

	hostIdent := p.Identity{ID: hostID, PublicKey: hostPub}
	grant := p.IssueGrant(p.Grant{
		HubID:      hostID,
		SpaceID:    hostID,
		UserID:     "local",
		Controller: p.Identity{ID: ctrlID, PublicKey: ctrlPub},
		Host:       hostIdent,
		Policy:     1,
		Expires:    time.Now().Add(time.Hour).Unix(),
	}, hostPriv)
	state := p.ClientState{
		Direct:      true,
		LANAddr:     ln.Addr().String(),
		DirectGrant: grant,
		Key:         ctrlPriv,
		Membership: p.Membership{
			Hub:      hostIdent,
			SpaceID:  hostID,
			UserID:   "local",
			DeviceID: ctrlID,
			Role:     p.Controller,
		},
	}
	desc := p.NodeDescriptor{
		NodeID:                hostID,
		PublicKey:             hostPub,
		ProtocolVersion:       p.Version,
		MinCompatibleProtocol: p.Version,
		Features:              []string{p.FeaturePeer},
		AccessLevel:           p.AccessWorkspace,
		Online:                true,
	}
	node := New(Target{
		Info: p.Device{
			Identity: hostIdent,
			SpaceID:  hostID,
			Online:   true,
			Node:     &desc,
		},
		LAN: &state,
	}, &lanclient.Client{})
	node.status = Status{NodeDescriptor: desc, Route: "lan"}
	dir := &MobileDirectory{
		nodes: map[string]*Node{hostID: node},
	}
	return dir, hostID
}

func TestMobileDirectoryChunkedUploadAndRetry(t *testing.T) {
	var mu sync.Mutex
	var received bytes.Buffer
	chunk1Failures := 0

	mux := http.NewServeMux()
	mux.HandleFunc("POST /peer/v1/chats/chat-1/attachment-uploads", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Name string `json:"name"`
			Size int64  `json:"size"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(model.AttachmentUploadSession{
			UploadID:   "up-1",
			Name:       body.Name,
			Size:       body.Size,
			ChunkBytes: 512 << 10,
		})
	})
	mux.HandleFunc("PUT /peer/v1/attachment-uploads/up-1", func(w http.ResponseWriter, r *http.Request) {
		off, _ := strconv.Atoi(r.URL.Query().Get("offset"))
		chunk, _ := io.ReadAll(r.Body)
		mu.Lock()
		defer mu.Unlock()
		if off == 0 && chunk1Failures == 0 {
			chunk1Failures++
			http.Error(w, "temporary failure", http.StatusInternalServerError)
			return
		}
		if off != received.Len() {
			http.Error(w, "offset mismatch", http.StatusConflict)
			return
		}
		received.Write(chunk)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]int{"offset": received.Len()})
	})
	mux.HandleFunc("POST /peer/v1/attachment-uploads/up-1/complete", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		sz := int64(received.Len())
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(model.Attachment{
			ID:        "att-1",
			ChatID:    "chat-1",
			Name:      "clip.mp4",
			MediaType: "video/mp4",
			Size:      sz,
		})
	})

	dir, hostID := newTestMobileDir(t, mux)
	srcData := bytes.Repeat([]byte("V1D3"), (1200<<10)/4)
	srcPath := filepath.Join(t.TempDir(), "clip.mp4")
	if err := os.WriteFile(srcPath, srcData, 0600); err != nil {
		t.Fatal(err)
	}

	var lastSent, lastTotal int64
	att, err := dir.UploadFileChunked(t.Context(), hostID, "chat-1", "", "clip.mp4", srcPath, func(sent, total int64) {
		lastSent, lastTotal = sent, total
	})
	if err != nil {
		t.Fatal(err)
	}
	if att.ID != "att-1" || !bytes.Equal(received.Bytes(), srcData) {
		t.Fatalf("uploaded content mismatch: id=%s got=%d want=%d", att.ID, received.Len(), len(srcData))
	}
	if chunk1Failures != 1 || lastSent != int64(len(srcData)) || lastTotal != int64(len(srcData)) {
		t.Fatalf("unexpected retry/progress state: failures=%d sent=%d total=%d", chunk1Failures, lastSent, lastTotal)
	}
}

func TestMobileDirectoryUploadFallbackAndErrors(t *testing.T) {
	t.Run("404 falls back to multipart for <=20MiB and returns 426 for >20MiB", func(t *testing.T) {
		var legacyName string
		mux := http.NewServeMux()
		mux.HandleFunc("POST /peer/v1/chats/c1/attachment-uploads", func(w http.ResponseWriter, r *http.Request) {
			http.NotFound(w, r)
		})
		mux.HandleFunc("POST /peer/v1/chats/c1/attachments", func(w http.ResponseWriter, r *http.Request) {
			f, hdr, err := r.FormFile("file")
			if err != nil {
				http.Error(w, err.Error(), 400)
				return
			}
			defer f.Close()
			legacyName = hdr.Filename
			data, _ := io.ReadAll(f)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(model.Attachment{ID: "legacy-1", Name: hdr.Filename, Size: int64(len(data))})
		})
		dir, hostID := newTestMobileDir(t, mux)

		small := filepath.Join(t.TempDir(), "small.mp4")
		_ = os.WriteFile(small, []byte("small-video"), 0600)
		att, err := dir.UploadFileChunked(t.Context(), hostID, "c1", "", "small.mp4", small, nil)
		if err != nil || att.ID != "legacy-1" || legacyName != "small.mp4" {
			t.Fatalf("legacy fallback failed: att=%+v name=%q err=%v", att, legacyName, err)
		}

		large := filepath.Join(t.TempDir(), "large.mp4")
		f, _ := os.Create(large)
		_ = f.Truncate(model.MaxSingleShotAttachmentBytes + 1)
		_ = f.Close()
		_, err = dir.UploadFileChunked(t.Context(), hostID, "c1", "", "large.mp4", large, nil)
		var httpErr *p.HTTPError
		if !errors.As(err, &httpErr) || httpErr.Status != http.StatusUpgradeRequired {
			t.Fatalf("expected 426 UpgradeRequired, got %v", err)
		}
	})

	t.Run("503 offline error for >20MiB", func(t *testing.T) {
		mux := http.NewServeMux()
		mux.HandleFunc("POST /peer/v1/chats/c1/attachment-uploads", func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "offline", http.StatusServiceUnavailable)
		})
		dir, hostID := newTestMobileDir(t, mux)
		large := filepath.Join(t.TempDir(), "large.mp4")
		f, _ := os.Create(large)
		_ = f.Truncate(model.MaxSingleShotAttachmentBytes + 1)
		_ = f.Close()
		_, err := dir.UploadFileChunked(t.Context(), hostID, "c1", "", "large.mp4", large, nil)
		var httpErr *p.HTTPError
		if !errors.As(err, &httpErr) || httpErr.Status != http.StatusServiceUnavailable {
			t.Fatalf("expected 503 ServiceUnavailable, got %v", err)
		}
	})
}

func TestMobileDirectoryDownloadToFile(t *testing.T) {
	payload := bytes.Repeat([]byte("MP4DATA!"), 32<<10) // 256 KiB
	mux := http.NewServeMux()
	mux.HandleFunc("GET /peer/v1/attachments/a1", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "video/mp4")
		w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
		_, _ = w.Write(payload)
	})
	dir, hostID := newTestMobileDir(t, mux)

	dest := filepath.Join(t.TempDir(), "downloaded.mp4")
	var finalDone, finalTotal int64
	ct, written, err := dir.DownloadToFile(t.Context(), hostID, "/attachments/a1", dest, int64(len(payload)), func(done, total int64) {
		finalDone, finalTotal = done, total
	})
	if err != nil {
		t.Fatal(err)
	}
	if ct != "video/mp4" || written != int64(len(payload)) || finalDone != written || finalTotal != written {
		t.Fatalf("unexpected download stats: ct=%q written=%d done=%d total=%d", ct, written, finalDone, finalTotal)
	}
	got, err := os.ReadFile(dest)
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("downloaded bytes mismatch: err=%v len=%d", err, len(got))
	}

	// Reject response exceeding maxBytes without leaving destination file.
	cappedDest := filepath.Join(t.TempDir(), "too-big.mp4")
	if _, _, err := dir.DownloadToFile(t.Context(), hostID, "/attachments/a1", cappedDest, 1024, nil); err == nil {
		t.Fatal("expected maxBytes rejection")
	}
	if _, err := os.Stat(cappedDest); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected no destination file after cap rejection, err=%v", err)
	}
}

func TestMobileUploadLostReceipt(t *testing.T) {
	for _, tc := range []struct {
		name     string
		oldHost  bool
		failures int
		status   int
	}{
		{"truncated response", false, 1, 200},
		{"manual confirmation", false, 3, 503},
		{"access denied", false, 1, 403},
		{"old host", true, 1, 500},
	} {
		t.Run(tc.name, func(t *testing.T) {
			id := p.NewID()
			var begins, puts, commits, deletes atomic.Int32
			mux := http.NewServeMux()
			mux.HandleFunc("POST /peer/v1/chats/c/attachment-uploads", func(w http.ResponseWriter, r *http.Request) {
				begins.Add(1)
				session := model.AttachmentUploadSession{UploadID: id}
				if !tc.oldHost {
					session.AttachmentID = id
				}
				_ = json.NewEncoder(w).Encode(session)
			})
			route := "/peer/v1/attachment-uploads/" + id
			mux.HandleFunc("PUT "+route, func(w http.ResponseWriter, r *http.Request) {
				puts.Add(1)
				_, _ = io.Copy(io.Discard, r.Body)
				_, _ = io.WriteString(w, `{"offset":1}`)
			})
			mux.HandleFunc("DELETE "+route, func(w http.ResponseWriter, r *http.Request) { deletes.Add(1) })
			mux.HandleFunc("POST "+route+"/complete", func(w http.ResponseWriter, r *http.Request) {
				if int(commits.Add(1)) <= tc.failures {
					w.WriteHeader(tc.status)
					_, _ = io.WriteString(w, `{"id":`)
					return
				}
				_ = json.NewEncoder(w).Encode(model.Attachment{ID: id, ChatID: "c", Name: "x.txt", Size: 1})
			})
			dir, host := newTestMobileDir(t, mux)
			path := filepath.Join(t.TempDir(), "x.txt")
			if err := os.WriteFile(path, []byte("x"), 0600); err != nil {
				t.Fatal(err)
			}
			saved, err := dir.UploadFileChunked(t.Context(), host, "c", "", "x.txt", path, nil)
			var pending *PendingUploadError
			if tc.oldHost || tc.status == 403 {
				if err == nil || errors.As(err, &pending) || commits.Load() != 1 || deletes.Load() != 1 {
					t.Fatalf("unexpected replay or cleanup: err=%v commits=%d deletes=%d", err, commits.Load(), deletes.Load())
				}
				return
			}
			if tc.failures == 3 {
				if !errors.As(err, &pending) || pending.UploadID != id || commits.Load() != 3 {
					t.Fatalf("missing pending ID: %v", err)
				}
				saved, err = dir.ConfirmUpload(t.Context(), host, pending.UploadID)
			}
			if err != nil || saved.ID != id || begins.Load() != 1 || puts.Load() != 1 || deletes.Load() != 0 || int(commits.Load()) != tc.failures+1 {
				t.Fatalf("saved=%+v err=%v begin=%d put=%d complete=%d delete=%d", saved, err, begins.Load(), puts.Load(), commits.Load(), deletes.Load())
			}
		})
	}
}

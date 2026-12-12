package hub

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"

	"lever/internal/lanclient"
	"lever/internal/model"
	"lever/internal/multinode"
	p "lever/internal/remoteproto"
	"lever/internal/tunnelmux"
)

func mountTunnelOwner(t *testing.T, handler http.Handler) (tunnelmux.Session, func()) {
	t.Helper()
	hubConn, ownerConn := net.Pipe()
	hubSess, err := tunnelmux.NewSMUXClient(hubConn)
	if err != nil {
		t.Fatal(err)
	}
	ownerSess, err := tunnelmux.NewSMUXServer(ownerConn)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: handler}
	go func() { _ = srv.Serve(ownerSess) }()
	cleanup := func() {
		_ = srv.Close()
		_ = ownerSess.Close()
		_ = hubSess.Close()
		_ = hubConn.Close()
		_ = ownerConn.Close()
	}
	return hubSess, cleanup
}

func setupHubParityFixture(t *testing.T) (*Hub, *httptest.Server, p.ClientState, deviceKey, p.Device) {
	t.Helper()
	h, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Close() })
	if err := h.Setup("owner", "a strong parity password"); err != nil {
		t.Fatal(err)
	}
	var space, user string
	if err := h.db.QueryRow("SELECT space_id,user_id FROM memberships").Scan(&space, &user); err != nil {
		t.Fatal(err)
	}
	api := httptest.NewServer(h.Handler(nil))
	t.Cleanup(api.Close)

	insertDevice := func(role p.Role, platform string, node *p.NodeDescriptor) (p.ClientState, []byte) {
		pub, priv, _ := ed25519.GenerateKey(rand.Reader)
		m := p.Membership{
			Hub:       h.identity,
			SpaceID:   space,
			SpaceKind: "personal",
			UserID:    user,
			Role:      role,
			DeviceID:  p.NewID(),
			Token:     p.Token(),
		}
		nodeJSON := ""
		if node != nil {
			node.NodeID = m.DeviceID
			node.PublicKey = pub
			raw, _ := json.Marshal(node)
			nodeJSON = string(raw)
		}
		_, err := h.db.Exec(
			"INSERT INTO devices(space_id,id,user_id,name,platform,role,pub,token,node,generation) VALUES(?,?,?,'fixture',?,?,?,?,?,1)",
			space, m.DeviceID, user, platform, role, []byte(pub), p.Digest([]byte(m.Token)), nodeJSON,
		)
		if err != nil {
			t.Fatal(err)
		}
		return p.ClientState{Membership: m, Key: priv, Origin: api.URL}, pub
	}

	phone, _ := insertDevice(p.Controller, "ios", nil)
	nodeDesc := &p.NodeDescriptor{
		Name:                  "MacBook",
		Platform:              "darwin",
		Online:                true,
		ProtocolVersion:       p.Version,
		MinCompatibleProtocol: p.Version,
		Features:              []string{p.FeaturePeer, p.FeaturePushNotices},
		AccessLevel:           p.AccessWorkspace,
	}
	host, hostPub := insertDevice(p.Workstation, "darwin", nodeDesc)
	dev := p.Device{
		Identity: p.Identity{ID: host.Membership.DeviceID, PublicKey: hostPub},
		SpaceID:  space,
		Name:     "MacBook",
		Platform: "darwin",
		Role:     p.Workstation,
		Online:   true,
		Node:     nodeDesc,
	}
	return h, api, phone, deviceKey{space: space, device: host.Membership.DeviceID}, dev
}

func TestHubMobileAttachmentUploadOverTunnel(t *testing.T) {
	h, _, phone, key, hostDev := setupHubParityFixture(t)

	wantBytes := []byte("\x89PNG\r\n\x1a\nfake-image-payload-over-hub")
	var gotPath, gotField, gotName string
	var gotData []byte

	tunnel, closeTunnel := mountTunnelOwner(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/peer/v1/health":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, "true")
		case "/peer/v1/chats/chat-1/attachments", "/peer/v1/agents/agent-1/attachments":
			gotPath = r.URL.Path
			mr, err := r.MultipartReader()
			if err != nil {
				http.Error(w, "Expected a file upload", http.StatusBadRequest)
				return
			}
			part, err := mr.NextPart()
			if err != nil {
				http.Error(w, "Expected one file", http.StatusBadRequest)
				return
			}
			gotField = part.FormName()
			gotName = part.FileName()
			gotData, _ = io.ReadAll(part)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(model.Attachment{
				ID:        "att-hub-1",
				ChatID:    "chat-1",
				Name:      gotName,
				MediaType: "image/png",
				Size:      int64(len(gotData)),
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer closeTunnel()

	h.mu.Lock()
	h.links[key] = &link{session: tunnel, ended: make(chan struct{}), generation: 1}
	h.mu.Unlock()
	t.Cleanup(func() {
		h.mu.Lock()
		delete(h.links, key)
		h.mu.Unlock()
	})

	accounts := multinode.Accounts{ClientState: phone}
	var dir multinode.MobileDirectory
	var lan lanclient.Client
	devices := dir.Refresh(t.Context(), accounts, &lan, []p.Device{hostDev})
	if len(devices) != 1 || !devices[0].Online {
		t.Fatalf("expected hub node online after refresh, got %+v", devices)
	}

	payload, _ := json.Marshal(map[string]string{
		"name": "IMG_001.png",
		"data": base64.StdEncoding.EncodeToString(wantBytes),
	})
	raw, _, handled, err := dir.Request(
		t.Context(),
		phone.SpacePath(),
		http.MethodPost,
		phone.SpacePath()+"/nodes/"+hostDev.ID+"/chats/chat-1/attachments",
		string(payload),
	)
	if !handled || err != nil {
		t.Fatalf("chat attachment upload over Hub failed: handled=%v err=%v", handled, err)
	}
	var att model.Attachment
	if err := json.Unmarshal(raw, &att); err != nil {
		t.Fatal(err)
	}
	if att.ID != "att-hub-1" || gotPath != "/peer/v1/chats/chat-1/attachments" || gotField != "file" || gotName != "IMG_001.png" || !bytes.Equal(gotData, wantBytes) {
		t.Fatalf("unexpected upload result: att=%+v path=%q field=%q name=%q len=%d", att, gotPath, gotField, gotName, len(gotData))
	}

	// Also verify draft attachment upload before a chat exists.
	raw, _, handled, err = dir.Request(
		t.Context(),
		phone.SpacePath(),
		http.MethodPost,
		phone.SpacePath()+"/nodes/"+hostDev.ID+"/agents/agent-1/attachments",
		string(payload),
	)
	if !handled || err != nil {
		t.Fatalf("agent draft attachment upload over Hub failed: handled=%v err=%v", handled, err)
	}
	if gotPath != "/peer/v1/agents/agent-1/attachments" || !bytes.Equal(gotData, wantBytes) {
		t.Fatalf("unexpected agent draft upload: path=%q len=%d", gotPath, len(gotData))
	}
}

package workspace

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"lever/internal/model"
)

func TestPeerFileBoundaries(t *testing.T) {
	root, err := Canonical(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	data := filepath.Join(root, "LeverData")
	for _, dir := range []string{data, filepath.Join(root, ".ssh"), filepath.Join(root, "home")} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"LeverData/state", ".ssh/config", "home/example.PEM", "home/.zshrc", "visible.txt"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("contents"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err = os.Link(filepath.Join(root, ".ssh/config"), filepath.Join(root, "linked.txt")); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink(filepath.Join(root, ".ssh"), filepath.Join(root, "alias")); err != nil {
		t.Skipf("creating a symlink: %v", err)
	}
	for _, name := range []string{"LeverData/state", ".ssh/config", "home/example.PEM", "linked.txt", "alias/config", "../secret"} {
		if _, err := PeerFile(root, name, data, nil); err == nil {
			t.Errorf("unexpected read permission for %s", name)
		}
	}
	content, err := PeerFile(root, "home/.zshrc", data, nil)
	if err == nil {
		if _, err = PeerFile(root, "home/.zshrc", data, &model.FileWrite{Content: "update", Version: content.Version, RootPath: root}); err == nil {
			t.Fatal("startup file writable")
		}
	}
	matches, err := PeerSearchFiles(t.Context(), model.Scope{Roots: []model.Root{{ID: "root", Path: root}}}, "linked", false, data)
	if err != nil || len(matches.Matches) != 0 {
		t.Fatal("file search disclosed a protected entry", matches, err)
	}
	list, err := PeerList(context.Background(), root, ".", data)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"LeverData", ".ssh", "linked.txt", "alias"} {
		if slices.ContainsFunc(list, func(e model.FileEntry) bool { return e.Name == name }) {
			t.Errorf("listed restricted file %s", name)
		}
	}
}

func TestPeerHostImageAllowed(t *testing.T) {
	allowed := []string{
		"/var/lib/lever/sessions/s1/generated-images/r1/out.png",
		"/opt/codex/generated_images/poster.png",
		"/opt/antigravity/brain/child-1/diagram.png",
		"/opt/project/src/dev/preview.png",
		"/opt/project/pkg/sys/diagram.png",
		"/opt/project/internal/proc/flow.png",
		"/opt/project/auth/credentials/schema.png",
		"/opt/example/Library/Mobile Documents/com~apple~CloudDocs/note.md",
		"/opt/example/Library/Mobile Documents/iCloud~md~obsidian/Documents/Notes/daily.md",
	}
	for _, p := range allowed {
		if !PeerHostImageAllowed(p) {
			t.Errorf("expected allowed path %q", p)
		}
	}
	blocked := []string{
		"/opt/example/.ssh/preview.png",
		"/opt/example/.aws/credentials",
		"/opt/example/repo/.git/logo.png",
		"/opt/example/.lever/generated.png",
		"/opt/example/keys/secret.key",
		"/opt/example/keys/cert.pem",
		"/opt/example/.ssh/id_ecdsa_sk",
		"/opt/example/profile/id_ed25519_sk",
		"/opt/example/profile/.pypirc",
		"/opt/example/profile/.pgpass",
		"/opt/example/profile/.local/share/keyrings/login.keyring",
		"/opt/example/Library/Mobile Documents/iCloud~md~obsidian/Documents/Notes/auth.p8",
		"/opt/example/Library/Mobile Documents/com~apple~CloudDocs/.ssh/id_rsa",
		"/proc/self/environ",
		"/sys/kernel/notes",
		"/dev/mem",
	}
	for _, p := range blocked {
		if PeerHostImageAllowed(p) {
			t.Errorf("expected blocked path %q", p)
		}
	}
}

func TestPeerReadAndListHost(t *testing.T) {
	dir, err := Canonical(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	okFile := filepath.Join(dir, "plan.md")
	hiddenFile := filepath.Join(dir, "settings.json")
	secretDir := filepath.Join(dir, ".ssh")
	if err := os.Mkdir(secretDir, 0o700); err != nil {
		t.Fatal(err)
	}
	secretFile := filepath.Join(secretDir, "id_rsa")
	for p, body := range map[string]string{
		okFile:     "# Plan\n",
		hiddenFile: `{"token":"secret"}`,
		secretFile: "private-key",
	} {
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	hardlink := filepath.Join(dir, "linked.md")
	if err := os.Link(secretFile, hardlink); err != nil {
		t.Fatal(err)
	}
	symlink := filepath.Join(dir, "sym.md")
	_ = os.Symlink(okFile, symlink)

	got, err := PeerReadHost(okFile)
	if err != nil || got.Content != "# Plan\n" || got.Path != filepath.ToSlash(okFile) {
		t.Fatalf("PeerReadHost(okFile) = %+v, %v", got, err)
	}
	if _, err := PeerReadHost(dir); err != ErrDirectory {
		t.Fatalf("PeerReadHost(dir) err = %v, want ErrDirectory", err)
	}
	if _, err := PeerReadHost(hardlink); err == nil {
		t.Fatal("expected hardlink to be rejected by PeerReadHost")
	}

	entries, err := PeerListHost(t.Context(), dir, func(entry string) bool {
		return filepath.Base(entry) != "settings.json"
	})
	if err != nil {
		t.Fatalf("PeerListHost failed: %v", err)
	}
	if len(entries) != 1 || entries[0].Name != "plan.md" || entries[0].Path != "plan.md" {
		t.Fatalf("unexpected PeerListHost entries: %+v", entries)
	}
	if _, err := PeerListHost(t.Context(), okFile, nil); err == nil {
		t.Fatal("expected PeerListHost on regular file to fail")
	}
}

func TestPeerAndHostFilesAllowICloudAndGuardCloudOnly(t *testing.T) {
	base, err := Canonical(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dataDir := filepath.Join(base, "LeverData")
	notesDir := filepath.Join(base, "Library", "Mobile Documents", "iCloud~md~obsidian", "Documents", "Notes")
	cloudSubDir := filepath.Join(notesDir, "Archive")
	if err := os.MkdirAll(cloudSubDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		t.Fatal(err)
	}

	localNote := filepath.Join(notesDir, "2026-12-12-daily.md")
	cloudNote := filepath.Join(notesDir, "2026-12-11-daily.md")
	secretKey := filepath.Join(notesDir, "key.p8")
	cloudHardlink := filepath.Join(notesDir, "cloud-link.md")
	for p, body := range map[string]string{
		localNote: "# Today\nneedle\n",
		cloudNote: "# Yesterday\nneedle\n",
		secretKey: "PRIVATE",
	} {
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Link(secretKey, cloudHardlink); err != nil {
		t.Fatal(err)
	}

	// Mark cloudNote, cloudHardlink, and cloudSubDir as cloud-only placeholders.
	// Also chmod cloudNote unreadable on Unix so any attempt to OpenFile would fail
	// with os.ErrPermission instead of ErrCloudOnly.
	stubCloudOnly(t, cloudNote, cloudHardlink, cloudSubDir)
	if runtime.GOOS != "windows" {
		if err := os.Chmod(cloudNote, 0); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(cloudNote, 0o600) })
	}

	if !PeerAllowsRoot(notesDir, dataDir) {
		t.Fatalf("expected PeerAllowsRoot(%q) to succeed", notesDir)
	}
	if PeerAllowsRoot(cloudSubDir, dataDir) {
		t.Fatalf("expected PeerAllowsRoot(%q) to reject cloud-only root", cloudSubDir)
	}

	// Materialized file inside Library/Mobile Documents is readable via peer & host APIs.
	got, err := PeerFile(notesDir, "2026-12-12-daily.md", dataDir, nil)
	if err != nil || got.Content != "# Today\nneedle\n" {
		t.Fatalf("PeerFile(localNote) = %+v, %v", got, err)
	}
	hostGot, err := PeerReadHost(localNote)
	if err != nil || hostGot.Content != "# Today\nneedle\n" {
		t.Fatalf("PeerReadHost(localNote) = %+v, %v", hostGot, err)
	}
	localHostGot, err := ReadHost(localNote)
	if err != nil || localHostGot.Content != "# Today\nneedle\n" {
		t.Fatalf("ReadHost(localNote) = %+v, %v", localHostGot, err)
	}

	// Sensitive key file inside Library/Mobile Documents stays blocked.
	if _, err := PeerFile(notesDir, "key.p8", dataDir, nil); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("PeerFile(secretKey) err = %v, want os.ErrPermission", err)
	}

	// Cloud-only file returns ErrCloudOnly without opening it.
	if _, err := PeerFile(notesDir, "2026-12-11-daily.md", dataDir, nil); !errors.Is(err, ErrCloudOnly) {
		t.Fatalf("PeerFile(cloudNote) err = %v, want ErrCloudOnly", err)
	}
	if _, _, err := OpenPeerAsset(notesDir, "2026-12-11-daily.md", dataDir); !errors.Is(err, ErrCloudOnly) {
		t.Fatalf("OpenPeerAsset(cloudNote) err = %v, want ErrCloudOnly", err)
	}
	if _, err := PeerReadHost(cloudNote); !errors.Is(err, ErrCloudOnly) {
		t.Fatalf("PeerReadHost(cloudNote) err = %v, want ErrCloudOnly", err)
	}
	if _, err := ReadHost(cloudNote); !errors.Is(err, ErrCloudOnly) {
		t.Fatalf("ReadHost(cloudNote) err = %v, want ErrCloudOnly", err)
	}
	if _, _, err := OpenHostAsset(cloudNote); !errors.Is(err, ErrCloudOnly) {
		t.Fatalf("OpenHostAsset(cloudNote) err = %v, want ErrCloudOnly", err)
	}
	if _, err := PeerChange(notesDir, "2026-12-11-daily.md", dataDir, "delete", ""); !errors.Is(err, ErrCloudOnly) {
		t.Fatalf("PeerChange(cloudNote) err = %v, want ErrCloudOnly", err)
	}

	// Cloud-only directory returns ErrCloudOnly instead of opening it.
	if _, err := PeerList(t.Context(), notesDir, "Archive", dataDir); !errors.Is(err, ErrCloudOnly) {
		t.Fatalf("PeerList(cloudSubDir) err = %v, want ErrCloudOnly", err)
	}
	if _, err := PeerListHost(t.Context(), cloudSubDir, nil); !errors.Is(err, ErrCloudOnly) {
		t.Fatalf("PeerListHost(cloudSubDir) err = %v, want ErrCloudOnly", err)
	}
	if _, err := ListHost(t.Context(), cloudSubDir, nil); !errors.Is(err, ErrCloudOnly) {
		t.Fatalf("ListHost(cloudSubDir) err = %v, want ErrCloudOnly", err)
	}

	// Listing materialized parent directory includes both local and single-link cloud-only
	// files without opening cloudNote, while hiding secrets and hardlinks.
	entries, err := PeerList(t.Context(), notesDir, ".", dataDir)
	if err != nil {
		t.Fatalf("PeerList(notesDir) failed: %v", err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name)
	}
	if !slices.Contains(names, "2026-12-12-daily.md") || !slices.Contains(names, "2026-12-11-daily.md") || !slices.Contains(names, "Archive") {
		t.Fatalf("expected materialized and cloud-only entries in PeerList: %v", names)
	}
	if slices.Contains(names, "key.p8") {
		t.Fatalf("secret key leaked in PeerList: %v", names)
	}
	if runtime.GOOS != "windows" && slices.Contains(names, "cloud-link.md") {
		t.Fatalf("cloud-only hardlink leaked in PeerList: %v", names)
	}

	// Content search skips cloud-only files without opening them, and finds local matches.
	scope := model.Scope{Roots: []model.Root{{ID: "r1", Path: notesDir}}}
	for _, tc := range []struct {
		name string
		run  func() (model.FileSearch, error)
	}{
		{"SearchFiles", func() (model.FileSearch, error) { return SearchFiles(t.Context(), scope, "needle", true) }},
		{"PeerSearchFiles", func() (model.FileSearch, error) { return PeerSearchFiles(t.Context(), scope, "needle", true, dataDir) }},
	} {
		res, err := tc.run()
		if err != nil {
			t.Fatalf("%s failed: %v", tc.name, err)
		}
		if len(res.Matches) != 1 || res.Matches[0].Path != "2026-12-12-daily.md" {
			t.Fatalf("%s matches = %+v, want only 2026-12-12-daily.md", tc.name, res.Matches)
		}
	}
}

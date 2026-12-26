package remoteproto

import (
	"encoding/json"
	"regexp"
	"strings"
)

// MailboxRequest is a Works change a controller made while the Owner was
// offline. The Hub stores it unread; the Owner replays it through its own
// peer API with the original actor and access checks.
type MailboxRequest struct {
	ID     string          `json:"id"`
	Method string          `json:"method"`
	Path   string          `json:"path"` // Below /peer/v1.
	Body   json.RawMessage `json:"body,omitempty"`
	// Assets are note attachment hashes uploaded before the request.
	Assets []string `json:"assets,omitempty"`
}

type MailboxItem struct {
	MailboxRequest
	Seq            int64          `json:"seq"`
	UserID         string         `json:"userId"`
	OriginDeviceID string         `json:"originDeviceId"`
	Status         string         `json:"status" tstype:"'queued' | 'applied' | 'conflict' | 'rejected'"`
	Result         *MailboxResult `json:"result,omitempty"`
	CreatedAt      int64          `json:"createdAt"`
}

type MailboxResult struct {
	Status int             `json:"status"`
	Body   json.RawMessage `json:"body,omitempty"`
	// CopyID is the note that keeps an offline edit which overlapped a newer one.
	CopyID string `json:"copyId,omitempty"`
}

type MailboxAsset struct {
	Name string `json:"name"`
	Data []byte `json:"data"`
}

const (
	MaxMailboxAsset = 20 << 20

	// HeaderAllowDropbox explicitly opts a stateful mailbox write into encrypted
	// offline Relay Dropbox queueing when the target Host is offline. Callers
	// setting this header must handle HTTP 202 / source="dropbox" queued replies
	// rather than decoding them as committed domain entities.
	HeaderAllowDropbox = "X-Lever-Allow-Dropbox"
	// HeaderDropboxQueued marks an HTTP 202 response produced by offline Relay
	// Dropbox queueing instead of a live Host commit.
	HeaderDropboxQueued = "X-Lever-Dropbox-Queued"
	// HeaderDropboxID supplies a stable client-generated idempotency ID written
	// into DropboxEnvelope.MessageID for Host-side deduplication.
	HeaderDropboxID = "X-Lever-Dropbox-Id"
	// HeaderDropboxReplaceKey supplies an opaque lowercase hex slot key so the
	// blind Relay can atomically supersede an un-drained blob for the same
	// sender and resource.
	HeaderDropboxReplaceKey = "X-Lever-Dropbox-Replace-Key"
)

var (
	mailboxID     = `[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`
	mailboxRoutes = []struct {
		methods string
		path    *regexp.Regexp
	}{
		{"POST", regexp.MustCompile(`^/tasks/notes$`)},
		{"PUT", regexp.MustCompile(`^/tasks/notes/bookmark$`)},
		{"PUT", regexp.MustCompile(`^/tasks/notes/draft$`)},
		{"PUT", regexp.MustCompile(`^/tasks/organization$`)},
		{"PUT PATCH", regexp.MustCompile(`^/tasks/notes/` + mailboxID + `$`)},
		{"PATCH", regexp.MustCompile(`^/tasks/notes/` + mailboxID + `/tasks/` + mailboxID + `$`)},
		{"PUT", regexp.MustCompile(`^/tasks/notes/` + mailboxID + `/handover$`)},
		{"POST", regexp.MustCompile(`^/tasks/issues$`)},
		{"PATCH DELETE", regexp.MustCompile(`^/tasks/issues/[^/]+$`)},
		{"POST", regexp.MustCompile(`^/tasks/issues/[^/]+/remind-snooze$`)},
		{"POST", regexp.MustCompile(`^/tasks/issues/batch$`)},
		{"PUT DELETE", regexp.MustCompile(`^/tasks/views/[^/]+$`)},
		{"POST", regexp.MustCompile(`^/tasks/automation-runs/batch$`)},
		{"PATCH", regexp.MustCompile(`^/tasks/automation-runs/[^/]+$`)},
	}
)

// MailboxAllows lists the changes that can wait for an offline Owner. They
// edit notes and board state; nothing that starts an Agent turn can wait.
func MailboxAllows(method, path string) bool {
	for _, route := range mailboxRoutes {
		if strings.Contains(route.methods, method) && route.path.MatchString(path) {
			return true
		}
	}
	return false
}

// MailboxWritesNotes reports requests that need a writable notes grant.
func MailboxWritesNotes(path string) bool { return strings.HasPrefix(path, "/tasks/notes") }

// MailboxReplaceSlot returns a canonical logical slot name for overwriteable
// offline mailbox mutations so repeated offline edits replace earlier un-drained
// Relay Dropbox blobs instead of stacking stale snapshots. Returns "" for
// append-only or non-overwriteable operations.
func MailboxReplaceSlot(method, path string, body []byte) string {
	clean := path
	if idx := strings.IndexByte(clean, '?'); idx >= 0 {
		clean = clean[:idx]
	}
	if !strings.HasPrefix(clean, "/") {
		clean = "/" + clean
	}
	switch {
	case method == "PUT" && clean == "/tasks/organization":
		return "org"
	case method == "PUT" && clean == "/tasks/notes/bookmark":
		return "bookmark"
	case method == "PUT" && clean == "/tasks/notes/draft":
		return "draft"
	case method == "POST" && clean == "/tasks/notes":
		// Never coalesce note creation: replacing an earlier create advances its
		// dropbox timestamp and could reorder creation after a queued PUT edit.
		return ""
	case method == "PUT" && strings.HasPrefix(clean, "/tasks/notes/"):
		rest := strings.TrimPrefix(clean, "/tasks/notes/")
		if rest != "" && !strings.Contains(rest, "/") {
			return "note-put:" + rest
		}
		if noteID, ok := strings.CutSuffix(rest, "/handover"); ok && noteID != "" && !strings.Contains(noteID, "/") {
			return "note-handover:" + noteID
		}
		return ""
	case method == "PATCH" && strings.HasPrefix(clean, "/tasks/notes/"):
		rest := strings.TrimPrefix(clean, "/tasks/notes/")
		if rest != "" && !strings.Contains(rest, "/") {
			return "note-state:" + rest
		}
		return ""
	case method == "PUT" && strings.HasPrefix(clean, "/tasks/views/"):
		rest := strings.TrimPrefix(clean, "/tasks/views/")
		if rest != "" && !strings.Contains(rest, "/") {
			return "view:" + rest
		}
		return ""
	case method == "PATCH" && strings.HasPrefix(clean, "/tasks/automation-runs/"):
		rest := strings.TrimPrefix(clean, "/tasks/automation-runs/")
		if rest != "" && !strings.Contains(rest, "/") {
			return "auto-run:" + rest
		}
		return ""
	default:
		return ""
	}
}

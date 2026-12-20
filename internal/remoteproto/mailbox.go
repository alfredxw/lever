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

const MaxMailboxAsset = 20 << 20

var (
	mailboxID     = `[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`
	mailboxRoutes = []struct {
		methods string
		path    *regexp.Regexp
	}{
		{"POST", regexp.MustCompile(`^/tasks/notes$`)},
		{"PUT", regexp.MustCompile(`^/tasks/notes/bookmark$`)},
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

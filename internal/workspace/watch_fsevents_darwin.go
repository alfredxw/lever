//go:build darwin && !ios && cgo

package workspace

/*
#cgo darwin LDFLAGS: -framework CoreServices
#include <CoreServices/CoreServices.h>
#include <dispatch/dispatch.h>
#include <stdint.h>
#include <stdlib.h>
#include <string.h>

extern void leverFSEventsCallback(
	uintptr_t handle,
	size_t numEvents,
	char **paths,
	uint32_t *flags
);

static void leverFSEventsTrampoline(
	ConstFSEventStreamRef streamRef,
	void *clientCallBackInfo,
	size_t numEvents,
	void *eventPaths,
	const FSEventStreamEventFlags eventFlags[],
	const FSEventStreamEventId eventIds[]
) {
	(void)streamRef;
	(void)eventIds;
	leverFSEventsCallback(
		(uintptr_t)clientCallBackInfo,
		numEvents,
		(char **)eventPaths,
		(uint32_t *)eventFlags
	);
}

static FSEventStreamRef leverFSEventStreamCreate(
	uintptr_t handle,
	CFArrayRef paths,
	CFTimeInterval latency,
	FSEventStreamCreateFlags flags
) {
	FSEventStreamContext ctx;
	memset(&ctx, 0, sizeof(ctx));
	ctx.info = (void *)handle;
	return FSEventStreamCreate(
		kCFAllocatorDefault,
		leverFSEventsTrampoline,
		&ctx,
		paths,
		kFSEventStreamEventIdSinceNow,
		latency,
		flags
	);
}

static int leverCFArrayAppendCString(CFMutableArrayRef arr, const char *s) {
	CFStringRef str = CFStringCreateWithCString(kCFAllocatorDefault, s, kCFStringEncodingUTF8);
	if (!str) {
		return 0;
	}
	CFArrayAppendValue(arr, str);
	CFRelease(str);
	return 1;
}

static dispatch_queue_t leverFSEventsQueueCreate(void) {
	return dispatch_queue_create("app.lever.workspace.fsevents", DISPATCH_QUEUE_SERIAL);
}

static void leverFSEventsNoop(void *ctx) {
	(void)ctx;
}

static void leverFSEventsDrainQueue(dispatch_queue_t q) {
	dispatch_sync_f(q, NULL, leverFSEventsNoop);
}

static void leverFSEventsQueueRelease(dispatch_queue_t q) {
	dispatch_release(q);
}
*/
import "C"

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime/cgo"
	"strings"
	"sync"
	"unsafe"
)

const (
	fseventsLatencySec = 0.05
	fseventsQueueCap   = 4096

	fsFlagMustScanSubDirs = uint32(C.kFSEventStreamEventFlagMustScanSubDirs)
	fsFlagKernelDropped   = uint32(C.kFSEventStreamEventFlagKernelDropped)
	fsFlagUserDropped     = uint32(C.kFSEventStreamEventFlagUserDropped)
	fsFlagHistoryDone     = uint32(C.kFSEventStreamEventFlagHistoryDone)
	fsFlagRootChanged     = uint32(C.kFSEventStreamEventFlagRootChanged)
	fsFlagMount           = uint32(C.kFSEventStreamEventFlagMount)
	fsFlagUnmount         = uint32(C.kFSEventStreamEventFlagUnmount)

	fsFlagItemCreated  = uint32(C.kFSEventStreamEventFlagItemCreated)
	fsFlagItemRemoved  = uint32(C.kFSEventStreamEventFlagItemRemoved)
	fsFlagItemRenamed  = uint32(C.kFSEventStreamEventFlagItemRenamed)
	fsFlagItemModified = uint32(C.kFSEventStreamEventFlagItemModified)

	fsFlagOverflowMask = fsFlagMustScanSubDirs | fsFlagKernelDropped | fsFlagUserDropped |
		fsFlagRootChanged | fsFlagMount | fsFlagUnmount
	fsFlagContentMask = fsFlagItemCreated | fsFlagItemRemoved | fsFlagItemRenamed | fsFlagItemModified
)

func defaultNewOSWatchBackend(initialPaths []string) (osWatchBackend, error) {
	return newFSEventsBackend(initialPaths)
}

type fsRawEvent struct {
	path  string
	flags uint32
}

type fsEventsStream struct {
	backend *fsEventsBackend
	roots   []string // immutable canonical roots watched by this stream
	stream  C.FSEventStreamRef
	queue   C.dispatch_queue_t
	handle  cgo.Handle
}

type fsEventsBackend struct {
	mu      sync.Mutex
	closed  bool
	roots   []string
	streams []*fsEventsStream

	evMu            sync.Mutex
	pending         []fsRawEvent
	pendingOverflow bool
	wakeup          chan struct{}

	stopCh   chan struct{}
	pumpDone chan struct{}
	events   chan osWatchEvent
	errors   chan error
}

func newFSEventsBackend(initialPaths []string) (osWatchBackend, error) {
	cleaned := dedupeWatchRoots(initialPaths)
	if len(cleaned) == 0 {
		return nil, errors.New("fsevents: no watch paths")
	}

	b := &fsEventsBackend{
		roots:    cleaned,
		wakeup:   make(chan struct{}, 1),
		stopCh:   make(chan struct{}),
		pumpDone: make(chan struct{}),
		events:   make(chan osWatchEvent, 64),
		errors:   make(chan error, 1),
	}

	stream, err := b.startStream(cleaned)
	if err != nil {
		return nil, err
	}
	b.streams = append(b.streams, stream)
	go b.pump()
	return b, nil
}

func (b *fsEventsBackend) startStream(paths []string) (*fsEventsStream, error) {
	cfPaths := C.CFArrayCreateMutable(C.kCFAllocatorDefault, C.CFIndex(len(paths)), &C.kCFTypeArrayCallBacks)
	if cfPaths == 0 {
		return nil, errors.New("fsevents: CFArrayCreateMutable failed")
	}
	defer C.CFRelease(C.CFTypeRef(cfPaths))

	for _, p := range paths {
		cs := C.CString(p)
		ok := C.leverCFArrayAppendCString(cfPaths, cs)
		C.free(unsafe.Pointer(cs))
		if ok == 0 {
			return nil, fmt.Errorf("fsevents: CFStringCreateWithCString failed for %q", p)
		}
	}

	s := &fsEventsStream{
		backend: b,
		roots:   append([]string(nil), paths...),
	}
	flags := C.FSEventStreamCreateFlags(
		C.kFSEventStreamCreateFlagFileEvents |
			C.kFSEventStreamCreateFlagNoDefer |
			C.kFSEventStreamCreateFlagWatchRoot,
	)
	h := cgo.NewHandle(s)
	stream := C.leverFSEventStreamCreate(
		C.uintptr_t(h),
		C.CFArrayRef(cfPaths),
		C.CFTimeInterval(fseventsLatencySec),
		flags,
	)
	if stream == nil {
		h.Delete()
		return nil, errors.New("fsevents: FSEventStreamCreate failed")
	}

	q := C.leverFSEventsQueueCreate()
	if q == nil {
		C.FSEventStreamRelease(stream)
		h.Delete()
		return nil, errors.New("fsevents: dispatch_queue_create failed")
	}

	C.FSEventStreamSetDispatchQueue(stream, q)
	if C.FSEventStreamStart(stream) == 0 {
		C.FSEventStreamInvalidate(stream)
		C.FSEventStreamRelease(stream)
		C.leverFSEventsQueueRelease(q)
		h.Delete()
		return nil, errors.New("fsevents: FSEventStreamStart failed")
	}

	s.stream = stream
	s.queue = q
	s.handle = h
	return s, nil
}

func stopFSEventsStream(s *fsEventsStream) {
	if s == nil {
		return
	}
	C.FSEventStreamStop(s.stream)
	C.FSEventStreamInvalidate(s.stream)
	// Drain any callback already executing on this serial queue before
	// deleting the cgo.Handle or releasing the stream and queue.
	C.leverFSEventsDrainQueue(s.queue)
	C.FSEventStreamRelease(s.stream)
	C.leverFSEventsQueueRelease(s.queue)
	s.handle.Delete()
}

//export leverFSEventsCallback
func leverFSEventsCallback(
	handle C.uintptr_t,
	numEvents C.size_t,
	cpaths **C.char,
	cflags *C.uint32_t,
) {
	n := int(numEvents)
	if n <= 0 || handle == 0 {
		return
	}
	s, ok := cgo.Handle(handle).Value().(*fsEventsStream)
	if !ok || s == nil || s.backend == nil {
		return
	}
	b := s.backend

	paths := unsafe.Slice(cpaths, n)
	flags := unsafe.Slice(cflags, n)

	batch := make([]fsRawEvent, 0, n)
	for i := range n {
		fl := uint32(flags[i])
		if fl&fsFlagHistoryDone != 0 {
			continue
		}
		if fl&(fsFlagOverflowMask|fsFlagContentMask) == 0 {
			continue
		}
		p := C.GoString(paths[i])
		if p == "" {
			continue
		}
		if fl&fsFlagOverflowMask == 0 && shouldPreFilterFSEventPath(s.roots, p) {
			continue
		}
		batch = append(batch, fsRawEvent{path: p, flags: fl})
	}
	if len(batch) == 0 {
		return
	}

	b.evMu.Lock()
	if b.pendingOverflow {
		// Overflow already queued; no need to accumulate more paths until drained.
	} else if len(b.pending)+len(batch) > fseventsQueueCap {
		b.pending = b.pending[:0]
		b.pendingOverflow = true
	} else {
		b.pending = append(b.pending, batch...)
	}
	b.evMu.Unlock()

	select {
	case b.wakeup <- struct{}{}:
	default:
	}
}

func (b *fsEventsBackend) pump() {
	defer close(b.pumpDone)
	defer close(b.events)
	defer close(b.errors)

	for {
		select {
		case <-b.stopCh:
			return
		case <-b.wakeup:
		}

		for {
			b.evMu.Lock()
			overflow := b.pendingOverflow
			b.pendingOverflow = false
			batch := b.pending
			b.pending = nil
			b.evMu.Unlock()

			if overflow {
				select {
				case b.events <- osWatchEvent{overflow: true}:
				case <-b.stopCh:
					return
				}
			}

			if len(batch) == 0 {
				break
			}

			for _, raw := range batch {
				ev, ok := translateFSEvent(raw)
				if !ok {
					continue
				}
				select {
				case b.events <- ev:
				case <-b.stopCh:
					return
				}
			}
		}
	}
}

func translateFSEvent(raw fsRawEvent) (osWatchEvent, bool) {
	cleanPath := filepath.Clean(raw.path)
	if raw.flags&fsFlagOverflowMask != 0 {
		return osWatchEvent{
			path:     cleanPath,
			overflow: true,
		}, true
	}

	if raw.flags&(fsFlagItemRemoved|fsFlagItemRenamed) != 0 {
		// FSEvents commonly coalesces prior lifecycle flags (e.g. ItemCreated |
		// ItemModified | ItemRemoved) onto a single event, and marks both source
		// and destination of a move with ItemRenamed. Probe existence to report
		// removal vs update accurately without false positives.
		_, err := os.Lstat(cleanPath)
		if errors.Is(err, os.ErrNotExist) {
			return osWatchEvent{
				path:   cleanPath,
				remove: true,
				rename: raw.flags&fsFlagItemRenamed != 0,
			}, true
		}
		return osWatchEvent{
			path:   cleanPath,
			create: raw.flags&fsFlagItemCreated != 0,
			write:  true,
		}, true
	}

	if raw.flags&(fsFlagItemCreated|fsFlagItemModified) != 0 {
		return osWatchEvent{
			path:   cleanPath,
			create: raw.flags&fsFlagItemCreated != 0,
			write:  raw.flags&fsFlagItemModified != 0,
		}, true
	}
	return osWatchEvent{}, false
}

// shouldPreFilterFSEventPath drops obviously high-volume ignored subtrees
// (such as node_modules or .git/objects) relative to the watched root before
// enqueueing into the backend buffer so package installs or git gc do not
// trigger false overflows, while never filtering out ancestor directories of
// the watched root itself (e.g. a workspace located under ~/build/).
func shouldPreFilterFSEventPath(roots []string, p string) bool {
	rel := ""
	rootIsGit := false
	for _, root := range roots {
		if p == root {
			return false
		}
		prefix := root
		if !strings.HasSuffix(prefix, "/") {
			prefix += "/"
		}
		if strings.HasPrefix(p, prefix) {
			rel = p[len(prefix):]
			rootIsGit = filepath.Base(root) == ".git"
			break
		}
	}
	if rel == "" {
		return false
	}
	if rootIsGit && (strings.HasPrefix(rel, "objects/") || rel == "objects" ||
		strings.HasPrefix(rel, "logs/") || rel == "logs") {
		return true
	}
	if strings.HasPrefix(rel, ".git/objects/") || rel == ".git/objects" ||
		strings.HasPrefix(rel, ".git/logs/") || rel == ".git/logs" ||
		strings.Contains(rel, "/.git/objects/") || strings.Contains(rel, "/.git/logs/") {
		return true
	}
	for part := range strings.SplitSeq(rel, "/") {
		if part == "" || part == ".git" {
			continue
		}
		if defaultWatchSkipDirs[part] || strings.HasPrefix(part, ".lever-save-") {
			return true
		}
	}
	base := filepath.Base(rel)
	return base == ".DS_Store" || base == "Thumbs.db" ||
		strings.HasSuffix(base, ".swp") || strings.HasSuffix(base, ".swx") || strings.HasSuffix(base, "~")
}

func dedupeWatchRoots(paths []string) []string {
	out := make([]string, 0, len(paths))
	for _, raw := range paths {
		clean := filepath.Clean(strings.TrimSpace(raw))
		if clean == "" || clean == "." {
			continue
		}
		covered := false
		for _, existing := range out {
			if existing == clean || Contains(existing, clean) {
				covered = true
				break
			}
		}
		if !covered {
			out = append(out, clean)
		}
	}
	return out
}

func (b *fsEventsBackend) Events() <-chan osWatchEvent { return b.events }
func (b *fsEventsBackend) Errors() <-chan error        { return b.errors }
func (b *fsEventsBackend) Recursive() bool             { return true }
func (b *fsEventsBackend) RemovePath(string) error     { return nil }

func (b *fsEventsBackend) AddPath(dir string) error {
	clean := filepath.Clean(strings.TrimSpace(dir))
	if clean == "" || clean == "." {
		return nil
	}

	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return errors.New("fsevents: watcher closed")
	}
	for _, root := range b.roots {
		if root == clean || Contains(root, clean) {
			b.mu.Unlock()
			return nil
		}
	}
	b.mu.Unlock()

	stream, err := b.startStream([]string{clean})
	if err != nil {
		return err
	}

	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		stopFSEventsStream(stream)
		return errors.New("fsevents: watcher closed")
	}
	b.roots = append(b.roots, clean)
	b.streams = append(b.streams, stream)
	b.mu.Unlock()
	return nil
}

func (b *fsEventsBackend) Close() error {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil
	}
	b.closed = true
	streams := b.streams
	b.streams = nil
	b.mu.Unlock()

	for _, s := range streams {
		stopFSEventsStream(s)
	}
	close(b.stopCh)
	<-b.pumpDone
	return nil
}

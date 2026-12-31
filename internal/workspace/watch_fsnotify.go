package workspace

import (
	"sync"

	"github.com/fsnotify/fsnotify"
)

type osWatchEvent struct {
	path     string
	create   bool
	write    bool
	remove   bool
	rename   bool
	overflow bool
}

type osWatchBackend interface {
	Events() <-chan osWatchEvent
	Errors() <-chan error
	// Recursive reports whether the backend natively watches subdirectories
	// under each registered root without per-directory registration.
	Recursive() bool
	AddPath(dir string) error
	RemovePath(dir string) error
	Close() error
}

type fsnotifyBackend struct {
	w         *fsnotify.Watcher
	events    chan osWatchEvent
	errors    chan error
	stopCh    chan struct{}
	done      chan struct{}
	closeOnce sync.Once
}

func newFSNotifyBackend(_ []string) (osWatchBackend, error) {
	w, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, err
	}
	b := &fsnotifyBackend{
		w:      w,
		events: make(chan osWatchEvent, 64),
		errors: make(chan error, 8),
		stopCh: make(chan struct{}),
		done:   make(chan struct{}),
	}
	go b.pump()
	return b, nil
}

func (b *fsnotifyBackend) pump() {
	defer close(b.done)
	defer close(b.events)
	defer close(b.errors)

	wEvents := b.w.Events
	wErrors := b.w.Errors
	for wEvents != nil || wErrors != nil {
		select {
		case <-b.stopCh:
			return
		case ev, ok := <-wEvents:
			if !ok {
				wEvents = nil
				continue
			}
			if ev.Op == 0 || ev.Op == fsnotify.Chmod {
				continue
			}
			select {
			case b.events <- osWatchEvent{
				path:   ev.Name,
				create: ev.Op.Has(fsnotify.Create),
				write:  ev.Op.Has(fsnotify.Write),
				remove: ev.Op.Has(fsnotify.Remove),
				rename: ev.Op.Has(fsnotify.Rename),
			}:
			case <-b.stopCh:
				return
			}
		case err, ok := <-wErrors:
			if !ok {
				wErrors = nil
				continue
			}
			if err != nil {
				select {
				case b.errors <- err:
				case <-b.stopCh:
					return
				}
			}
		}
	}
}

func (b *fsnotifyBackend) Events() <-chan osWatchEvent { return b.events }
func (b *fsnotifyBackend) Errors() <-chan error        { return b.errors }
func (b *fsnotifyBackend) Recursive() bool             { return false }
func (b *fsnotifyBackend) AddPath(dir string) error    { return b.w.Add(dir) }
func (b *fsnotifyBackend) RemovePath(dir string) error { return b.w.Remove(dir) }

func (b *fsnotifyBackend) Close() error {
	var err error
	b.closeOnce.Do(func() {
		close(b.stopCh)
		err = b.w.Close()
		<-b.done
	})
	return err
}

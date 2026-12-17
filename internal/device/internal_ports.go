package device

import (
	"net"
	"net/url"
	"sort"
	"strconv"
	"sync"
)

var (
	internalPortsMu sync.RWMutex
	internalPorts   = map[int]int{}
)

// RegisterInternalPort marks a Lever-owned internal TCP listener port so it is
// excluded from port discovery, probing, port tunneling, and remote preview.
// The returned closure is idempotent and releases this registration when the
// listener shuts down.
func RegisterInternalPort(port int) func() {
	if port < 1 || port > 65535 {
		return func() {}
	}
	internalPortsMu.Lock()
	internalPorts[port]++
	internalPortsMu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			internalPortsMu.Lock()
			if count := internalPorts[port]; count <= 1 {
				delete(internalPorts, port)
			} else {
				internalPorts[port] = count - 1
			}
			internalPortsMu.Unlock()
		})
	}
}

// RegisterInternalAddr registers the TCP port of addr as an internal Lever port.
func RegisterInternalAddr(addr net.Addr) func() {
	if addr == nil {
		return func() {}
	}
	if ta, ok := addr.(*net.TCPAddr); ok {
		return RegisterInternalPort(ta.Port)
	}
	_, portStr, err := net.SplitHostPort(addr.String())
	if err != nil {
		return func() {}
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		return func() {}
	}
	return RegisterInternalPort(port)
}

// RegisterInternalURL registers the port of rawURL as an internal Lever port.
func RegisterInternalURL(rawURL string) func() {
	u, err := url.Parse(rawURL)
	if err != nil {
		return func() {}
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil {
		return func() {}
	}
	return RegisterInternalPort(port)
}

// IsInternalPort reports whether port is currently registered as a Lever
// internal listener or managed helper port.
func IsInternalPort(port int) bool {
	if port < 1 || port > 65535 {
		return false
	}
	internalPortsMu.RLock()
	_, ok := internalPorts[port]
	internalPortsMu.RUnlock()
	return ok
}

// InternalPorts returns a sorted snapshot of all currently registered internal
// Lever listener ports.
func InternalPorts() []int {
	internalPortsMu.RLock()
	out := make([]int, 0, len(internalPorts))
	for port := range internalPorts {
		out = append(out, port)
	}
	internalPortsMu.RUnlock()
	sort.Ints(out)
	return out
}

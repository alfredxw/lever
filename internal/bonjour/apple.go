//go:build (darwin || ios) && cgo

// Package bonjour advertises and resolves the Lever service on the local link.
// Apple platforms use the system daemon so discovery observes Local Network
// permission and does not compete with mDNSResponder for multicast packets.
package bonjour

/*
#include <dns_sd.h>
#include <arpa/inet.h>
#include <errno.h>
#include <netinet/in.h>
#include <poll.h>
#include <stdlib.h>
#include <string.h>
#include <time.h>

static int lever_poll_wait(int dns_fd, int cancel_fd, int wait_ms) {
    struct pollfd fds[2];
    fds[0].fd = dns_fd;
    fds[0].events = POLLIN;
    fds[0].revents = 0;
    nfds_t nfds = 1;
    if (cancel_fd >= 0) {
        fds[1].fd = cancel_fd;
        fds[1].events = POLLIN;
        fds[1].revents = 0;
        nfds = 2;
    }
    int rc;
    do {
        rc = poll(fds, nfds, wait_ms);
    } while (rc < 0 && errno == EINTR);
    if (rc <= 0) return rc;
    if (nfds == 2 && (fds[1].revents & (POLLIN | POLLHUP | POLLERR | POLLNVAL))) {
        return -2;
    }
    if (fds[0].revents & (POLLHUP | POLLERR | POLLNVAL)) {
        return -1;
    }
    if (fds[0].revents & POLLIN) {
        return 1;
    }
    return 0;
}

struct lever_service_entry {
    char host[kDNSServiceMaxDomainName];
    int port;
    uint32_t iface;
};

struct lever_service {
    struct lever_service_entry entries[8];
    int count;
    unsigned char txt[512];
    int txt_len;
    DNSServiceErrorType error;
    int settled;
};

static void resolved(DNSServiceRef ref, DNSServiceFlags flags, uint32_t iface,
        DNSServiceErrorType error, const char *name, const char *host, uint16_t port,
        uint16_t txtLen, const unsigned char *txt, void *context) {
    struct lever_service *reply = context;
    if (error) {
        if (reply->count == 0) {
            reply->error = error;
            reply->settled = 1;
        }
        return;
    }
    if (host && host[0] != '\0') {
        int host_port = ntohs(port);
        int dup = 0;
        for (int i = 0; i < reply->count; i++) {
            if (reply->entries[i].port == host_port &&
                reply->entries[i].iface == iface &&
                !strcmp(reply->entries[i].host, host)) {
                dup = 1;
                break;
            }
        }
        if (!dup && reply->count < 8) {
            struct lever_service_entry *e = &reply->entries[reply->count++];
            strlcpy(e->host, host, sizeof(e->host));
            e->port = host_port;
            e->iface = iface;
        }
        if (reply->txt_len == 0 && txt && txtLen > 0) {
            int copy_len = txtLen < (int)sizeof(reply->txt) ? (int)txtLen : (int)sizeof(reply->txt);
            memcpy(reply->txt, txt, copy_len);
            reply->txt_len = copy_len;
        }
    }
    if (!(flags & kDNSServiceFlagsMoreComing) && reply->count > 0) {
        reply->settled = 1;
    }
}

static DNSServiceErrorType lever_resolve(const char *name, int milliseconds, int cancel_fd, struct lever_service *reply) {
    DNSServiceRef ref;
    DNSServiceErrorType error = DNSServiceResolve(&ref, 0, 0, name, "_lever._tcp", "local.", resolved, reply);
    if (error) return error;
    int dns_fd = DNSServiceRefSockFD(ref);
    uint64_t end = clock_gettime_nsec_np(CLOCK_MONOTONIC) + (uint64_t)(milliseconds > 0 ? milliseconds : 1) * 1000000ULL;
    while (reply->count < 8) {
        if (reply->settled && reply->count == 0) break;
        uint64_t now = clock_gettime_nsec_np(CLOCK_MONOTONIC);
        if (now >= end) {
            if (reply->count == 0) error = kDNSServiceErr_Timeout;
            break;
        }
        int wait_ms = (int)((end - now) / 1000000ULL);
        if (wait_ms <= 0) wait_ms = 1;
        if (reply->settled && wait_ms > 15) wait_ms = 15;
        int rc = lever_poll_wait(dns_fd, cancel_fd, wait_ms);
        if (rc == -2) {
            error = kDNSServiceErr_Timeout;
            break;
        }
        if (rc <= 0) {
            if (reply->count == 0) error = kDNSServiceErr_Timeout;
            break;
        }
        error = DNSServiceProcessResult(ref);
        if (error) break;
    }
    DNSServiceRefDeallocate(ref);
    if (reply->count > 0) return kDNSServiceErr_NoError;
    return error ? error : (reply->error ? reply->error : kDNSServiceErr_Timeout);
}

struct lever_addrs {
    uint32_t v4[16];
    int count;
    DNSServiceErrorType error;
    int settled;
    int done;
};

static void addr_resolved(DNSServiceRef ref, DNSServiceFlags flags, uint32_t iface,
        DNSServiceErrorType error, const char *hostname, const struct sockaddr *address,
        uint32_t ttl, void *context) {
    struct lever_addrs *out = context;
    if (error != kDNSServiceErr_NoError) {
        if (out->count == 0 && (error != kDNSServiceErr_NoSuchRecord || !(flags & kDNSServiceFlagsMoreComing))) {
            out->error = error;
            out->done = 1;
        }
        return;
    }
    if ((flags & kDNSServiceFlagsAdd) && address != NULL && address->sa_family == AF_INET && out->count < 16) {
        uint32_t addr = ((const struct sockaddr_in *)address)->sin_addr.s_addr;
        int dup = 0;
        for (int i = 0; i < out->count; i++) {
            if (out->v4[i] == addr) {
                dup = 1;
                break;
            }
        }
        if (!dup) {
            out->v4[out->count++] = addr;
        }
    }
    if (!(flags & kDNSServiceFlagsMoreComing) && out->count > 0) {
        out->settled = 1;
    }
}

static DNSServiceErrorType lever_getaddrinfo(const char *host, uint32_t iface, int milliseconds, int cancel_fd, struct lever_addrs *out) {
    DNSServiceRef ref;
    DNSServiceErrorType error = DNSServiceGetAddrInfo(&ref, 0, iface, kDNSServiceProtocol_IPv4, host, addr_resolved, out);
    if (error) return error;
    int dns_fd = DNSServiceRefSockFD(ref);
    uint64_t end = clock_gettime_nsec_np(CLOCK_MONOTONIC) + (uint64_t)(milliseconds > 0 ? milliseconds : 1) * 1000000ULL;
    while (!out->done && out->count < 16) {
        uint64_t now = clock_gettime_nsec_np(CLOCK_MONOTONIC);
        if (now >= end) {
            if (out->count == 0) error = kDNSServiceErr_Timeout;
            break;
        }
        int wait_ms = (int)((end - now) / 1000000ULL);
        if (wait_ms <= 0) wait_ms = 1;
        if (out->settled && wait_ms > 15) wait_ms = 15;
        int rc = lever_poll_wait(dns_fd, cancel_fd, wait_ms);
        if (rc == -2) {
            error = kDNSServiceErr_Timeout;
            break;
        }
        if (rc <= 0) {
            if (out->count == 0) error = kDNSServiceErr_Timeout;
            break;
        }
        error = DNSServiceProcessResult(ref);
        if (error) break;
    }
    DNSServiceRefDeallocate(ref);
    if (out->count > 0) return kDNSServiceErr_NoError;
    return error ? error : (out->error ? out->error : kDNSServiceErr_Timeout);
}

struct lever_instances {
    char names[64][37];
    int count;
    int settled;
};
static void browsed(DNSServiceRef ref, DNSServiceFlags flags, uint32_t iface, DNSServiceErrorType err,
        const char *name, const char *type, const char *domain, void *context) {
    struct lever_instances *out = context;
    if (err) return;
    if ((flags & kDNSServiceFlagsAdd) && strlen(name) == 36 && out->count < 64) {
        int dup = 0;
        for (int i = 0; i < out->count; i++) {
            if (!strcmp(out->names[i], name)) { dup = 1; break; }
        }
        if (!dup) strlcpy(out->names[out->count++], name, 37);
    }
    if (!(flags & kDNSServiceFlagsMoreComing) && out->count > 0) {
        out->settled = 1;
    }
}
static DNSServiceErrorType lever_browse(int timeout, int cancel_fd, struct lever_instances *out) {
    DNSServiceRef ref;
    DNSServiceErrorType err = DNSServiceBrowse(&ref, 0, 0, "_lever._tcp", "local.", browsed, out);
    if (err) return err;
    int dns_fd = DNSServiceRefSockFD(ref);
    uint64_t end = clock_gettime_nsec_np(CLOCK_MONOTONIC) + (uint64_t)(timeout > 0 ? timeout : 1) * 1000000ULL;
    while (out->count < 64) {
        uint64_t now = clock_gettime_nsec_np(CLOCK_MONOTONIC);
        if (now >= end) break;
        int wait_ms = (int)((end - now) / 1000000ULL);
        if (wait_ms <= 0) wait_ms = 1;
        if (out->settled && wait_ms > 150) wait_ms = 150;
        int rc = lever_poll_wait(dns_fd, cancel_fd, wait_ms);
        if (rc <= 0) break;
        if ((err = DNSServiceProcessResult(ref))) break;
    }
    DNSServiceRefDeallocate(ref);
    return err;
}
static void registered(DNSServiceRef ref, DNSServiceFlags flags, DNSServiceErrorType err,
        const char *name, const char *regtype, const char *domain, void *context) {
    (void)ref; (void)flags; (void)err; (void)name; (void)regtype; (void)domain; (void)context;
}
static DNSServiceErrorType lever_register(const char *name, int port, const void *txt, uint16_t len, DNSServiceRef *ref) {
    return DNSServiceRegister(ref, 0, 0, name, "_lever._tcp", "local.", NULL, htons(port), len, txt, registered, NULL);
}
static int lever_service_alive(DNSServiceRef ref) {
    if (!ref) return 0;
    int fd = DNSServiceRefSockFD(ref);
    if (fd < 0) return 0;
    struct pollfd pfd = {fd, POLLIN, 0};
    int rc;
    do {
        rc = poll(&pfd, 1, 0);
    } while (rc < 0 && errno == EINTR);
    if (rc < 0) return 0;
    if (rc == 0) return 1;
    if (pfd.revents & (POLLHUP | POLLERR | POLLNVAL)) return 0;
    if (pfd.revents & POLLIN) {
        if (DNSServiceProcessResult(ref) != kDNSServiceErr_NoError) {
            return 0;
        }
    }
    return 1;
}
*/
import "C"

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"slices"
	"strings"
	"sync"
	"time"
	"unsafe"
)

type advertisement struct {
	mu     sync.Mutex
	ref    C.DNSServiceRef
	closed bool
}

func (a *advertisement) Close() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.closed && a.ref != nil {
		C.DNSServiceRefDeallocate(a.ref)
		a.ref = nil
		a.closed = true
	}
	return nil
}

func (a *advertisement) Alive() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed || a.ref == nil {
		return false
	}
	return C.lever_service_alive(a.ref) != 0
}

func Advertise(id string, port int, _ []net.IP) (io.Closer, error) {
	name := C.CString(id)
	defer C.free(unsafe.Pointer(name))
	a := &advertisement{}
	var txt []byte
	for _, item := range serviceTXT(id) {
		txt = append(txt, byte(len(item)))
		txt = append(txt, item...)
	}
	if status := C.lever_register(name, C.int(port), unsafe.Pointer(&txt[0]), C.uint16_t(len(txt)), &a.ref); status != 0 {
		return nil, fmt.Errorf("Bonjour registration failed (%d)", status)
	}
	return a, nil
}

func cancelPipe(ctx context.Context) (C.int, func()) {
	r, w, err := os.Pipe()
	if err != nil {
		return -1, func() {}
	}
	stop := context.AfterFunc(ctx, func() { _ = w.Close() })
	return C.int(r.Fd()), func() {
		stop()
		_ = w.Close()
		_ = r.Close()
	}
}

func lookupIPv4ViaBonjour(ctx context.Context, host string, iface C.uint32_t, cancelFD C.int) []net.IP {
	if ctx.Err() != nil {
		return nil
	}
	deadline, ok := ctx.Deadline()
	timeout := 900 * time.Millisecond
	if ok {
		if rem := time.Until(deadline); rem < timeout {
			timeout = rem
		}
	}
	if timeout <= 0 {
		return nil
	}
	chost := C.CString(host)
	defer C.free(unsafe.Pointer(chost))
	var out C.struct_lever_addrs
	if C.lever_getaddrinfo(chost, iface, C.int(timeout.Milliseconds()), cancelFD, &out) != 0 || out.count == 0 {
		return nil
	}
	ips := make([]net.IP, 0, int(out.count))
	for i := 0; i < int(out.count); i++ {
		var b [4]byte
		binary.NativeEndian.PutUint32(b[:], uint32(out.v4[i]))
		ips = append(ips, net.IPv4(b[0], b[1], b[2], b[3]))
	}
	return ips
}

func resolveService(ctx context.Context, id string) (PeerHint, []string, error) {
	hint := PeerHint{ID: id}
	ctx, cancel := context.WithTimeout(ctx, 1800*time.Millisecond)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return hint, nil, err
	}
	cancelFD, closeCancel := cancelPipe(ctx)
	defer closeCancel()

	deadline, _ := ctx.Deadline()
	resolveBudget := time.Until(deadline)
	if resolveBudget > 1200*time.Millisecond {
		resolveBudget = 1200 * time.Millisecond
	}
	name := C.CString(id)
	defer C.free(unsafe.Pointer(name))
	var reply C.struct_lever_service
	if status := C.lever_resolve(name, C.int(resolveBudget.Milliseconds()), cancelFD, &reply); status != 0 {
		if err := ctx.Err(); err != nil {
			return hint, nil, err
		}
		return hint, nil, fmt.Errorf("Bonjour could not resolve Host (%d)", status)
	}
	if reply.txt_len > 0 {
		raw := C.GoBytes(unsafe.Pointer(&reply.txt[0]), reply.txt_len)
		hint.Name, hint.Platform = parseTXTBytes(raw)
	}

	type resolvedEntry struct {
		host  string
		port  int
		iface C.uint32_t
	}
	entries := make([]resolvedEntry, 0, int(reply.count))
	firstHost := ""
	for i := 0; i < int(reply.count); i++ {
		host := C.GoString(&reply.entries[i].host[0])
		if firstHost == "" {
			firstHost = host
		}
		entries = append(entries, resolvedEntry{
			host:  host,
			port:  int(reply.entries[i].port),
			iface: reply.entries[i].iface,
		})
	}

	var (
		candMu     sync.Mutex
		candidates []ipPort
		wg         sync.WaitGroup
	)
	for _, entry := range entries {
		wg.Add(1)
		go func(e resolvedEntry) {
			defer wg.Done()
			ips := lookupIPv4ViaBonjour(ctx, e.host, e.iface, cancelFD)
			if len(ips) == 0 {
				return
			}
			candMu.Lock()
			for _, ip := range ips {
				candidates = append(candidates, ipPort{ip: ip, port: e.port})
			}
			candMu.Unlock()
		}(entry)
	}
	wg.Wait()

	hasRoutable := false
	for _, c := range candidates {
		if IsLocalAddr(c.ip) && !c.ip.IsLoopback() {
			hasRoutable = true
			break
		}
	}
	if !hasRoutable && firstHost != "" && ctx.Err() == nil {
		for _, ip := range lookupIPv4ViaBonjour(ctx, firstHost, 0, cancelFD) {
			candidates = append(candidates, ipPort{ip: ip, port: entries[0].port})
		}
	}
	addrs := rankLocalAddrs(candidates)
	if len(addrs) == 0 && firstHost != "" && ctx.Err() == nil {
		// Safety net if DNSServiceGetAddrInfo returned no IPv4 records.
		if ips, err := net.DefaultResolver.LookupIP(ctx, "ip4", firstHost); err == nil {
			port := int(reply.entries[0].port)
			for _, ip := range ips {
				candidates = append(candidates, ipPort{ip: ip, port: port})
			}
			addrs = rankLocalAddrs(candidates)
		}
	}
	if len(addrs) == 0 {
		if err := ctx.Err(); err != nil {
			return hint, nil, err
		}
		return hint, nil, errors.New("Host has no local IPv4 address")
	}
	hint.Address = addrs[0]
	if hint.Name == "" && firstHost != "" {
		hint.Name = strings.TrimSuffix(firstHost, ".local.")
	}
	return hint, addrs, nil
}

func DiscoverAddrs(ctx context.Context, id string) ([]string, error) {
	_, addrs, err := resolveService(ctx, id)
	return addrs, err
}

func Discover(ctx context.Context, id string) (string, error) {
	_, addrs, err := resolveService(ctx, id)
	if err != nil || len(addrs) == 0 {
		return "", err
	}
	return addrs[0], nil
}

func Browse(ctx context.Context) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, 1000*time.Millisecond)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	cancelFD, closeCancel := cancelPipe(ctx)
	defer closeCancel()
	end, _ := ctx.Deadline()
	var records C.struct_lever_instances
	if err := C.lever_browse(C.int(time.Until(end).Milliseconds()), cancelFD, &records); err != 0 {
		return nil, fmt.Errorf("Bonjour browse failed (%d)", err)
	}
	out := []string{}
	for i := 0; i < int(records.count); i++ {
		if id := C.GoString(&records.names[i][0]); validInstance(id) {
			out = append(out, id)
		}
	}
	slices.Sort(out)
	return out, nil
}

func BrowsePeers(ctx context.Context) ([]PeerHint, error) {
	ids, err := Browse(ctx)
	if err != nil || len(ids) == 0 {
		return []PeerHint{}, err
	}
	hints := make([]PeerHint, len(ids))
	var wg sync.WaitGroup
	resolveCtx, cancel := context.WithTimeout(ctx, 900*time.Millisecond)
	defer cancel()
	for i, id := range ids {
		hints[i] = PeerHint{ID: id}
		wg.Add(1)
		go func(idx int, peerID string) {
			defer wg.Done()
			if resolved, _, rerr := resolveService(resolveCtx, peerID); rerr == nil {
				hints[idx] = resolved
			}
		}(i, id)
	}
	wg.Wait()
	slices.SortFunc(hints, func(a, b PeerHint) int {
		if c := strings.Compare(a.Name, b.Name); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return hints, nil
}

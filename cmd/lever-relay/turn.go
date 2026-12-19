package main

import (
	"crypto/rand"
	"errors"
	"net"
	"strconv"
	"sync"
	"time"

	"github.com/pion/turn/v5"
	"lever/internal/relay"
)

const turnRealm = "lever"

// Only relay-to-relay candidate pairs between the two different roles
// of the same session are permitted. No allocation can send a packet to an arbitrary IP or service.
type desktopTURN struct {
	server   *turn.Server
	ip       net.IP
	endpoint string
	mu       sync.Mutex
	users    map[string]turnUser
}

type turnUser struct {
	room   *turnRoom
	key    []byte
	viewer bool
}

type turnRoom struct {
	lease        relay.TURNLease
	host, viewer string
	deadline     time.Time
	ports        map[int]*turnSocket
}

type turnSocket struct {
	*net.UDPConn
	service *desktopTURN
	room    *turnRoom
	port    int
	viewer  bool
}

func (service *desktopTURN) start(publicIP, listen string) error {
	ip := net.ParseIP(publicIP).To4()
	if ip == nil || ip.IsUnspecified() || ip.IsMulticast() {
		return errors.New("TURN requires an advertised IPv4 address")
	}
	if listen == "" {
		listen = ":3478"
	}
	udp, err := net.ListenPacket("udp4", listen)
	if err != nil {
		return err
	}
	tcp, err := net.Listen("tcp4", udp.LocalAddr().String())
	if err != nil {
		udp.Close()
		return err
	}
	service.ip = ip
	service.endpoint = net.JoinHostPort(ip.String(), strconv.Itoa(udp.LocalAddr().(*net.UDPAddr).Port))
	service.users = map[string]turnUser{}
	permit := func(_ net.Addr, peer net.IP) bool { return peer.Equal(ip) }
	service.server, err = turn.NewServer(turn.ServerConfig{
		Realm:             turnRealm,
		AuthHandler:       service.auth,
		PacketConnConfigs: []turn.PacketConnConfig{{PacketConn: udp, RelayAddressGenerator: service, PermissionHandler: permit}},
		ListenerConfigs:   []turn.ListenerConfig{{Listener: tcp, RelayAddressGenerator: service, PermissionHandler: permit}},
	})
	if err != nil {
		udp.Close()
		tcp.Close()
		return err
	}

	return nil
}

func (s *desktopTURN) auth(a *turn.RequestAttributes) (string, []byte, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	user, ok := s.users[a.Username]
	if a.Realm != turnRealm || !ok || !user.room.lease.Active() {
		return "", nil, false
	}
	return a.Username, user.key, true
}

func (s *desktopTURN) issue(lease relay.TURNLease) *relay.TURNCredentials {
	host := relay.TURNUser{Username: rand.Text(), Credential: rand.Text()}
	viewer := relay.TURNUser{Username: rand.Text(), Credential: rand.Text()}
	room := &turnRoom{lease: lease, host: host.Username, viewer: viewer.Username, deadline: time.Now().Add(90 * time.Second), ports: map[int]*turnSocket{}}
	s.mu.Lock()
	if len(s.users) >= 8192 {
		s.mu.Unlock()
		return nil
	}
	s.users[host.Username] = turnUser{room: room, key: turn.GenerateAuthKey(host.Username, turnRealm, host.Credential)}
	s.users[viewer.Username] = turnUser{room: room, key: turn.GenerateAuthKey(viewer.Username, turnRealm, viewer.Credential), viewer: true}
	s.mu.Unlock()
	time.AfterFunc(time.Until(room.deadline), func() {
		s.mu.Lock()
		s.dropIdleLocked(room)
		s.mu.Unlock()
	})
	return &relay.TURNCredentials{Endpoint: s.endpoint, Host: host, Viewer: viewer}
}

func (s *desktopTURN) dropIdleLocked(room *turnRoom) {
	if len(room.ports) == 0 && time.Now().After(room.deadline) && s.users[room.host].room == room {
		delete(s.users, room.host)
		delete(s.users, room.viewer)
		room.lease.Release()
	}
}

func (s *desktopTURN) Validate() error { return nil }
func (s *desktopTURN) AllocateListener(turn.AllocateListenerConfig) (net.Listener, net.Addr, error) {
	return nil, nil, net.ErrClosed
}
func (s *desktopTURN) AllocateConn(turn.AllocateConnConfig) (net.Conn, error) {
	return nil, net.ErrClosed
}

// TCP and UDP clients both request UDP allocations. The advertised address
// identifies the candidate to ICE. The actual sockets stay on loopback.
func (s *desktopTURN) AllocatePacketConn(c turn.AllocateListenerConfig) (net.PacketConn, net.Addr, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	user := s.users[c.UserID]
	room := user.room
	if room == nil || c.Network != "udp4" || len(room.ports) >= 12 || c.RequestedPort != 0 || time.Now().After(room.deadline) || !room.lease.Active() {
		return nil, nil, net.ErrClosed
	}
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		return nil, nil, err
	}
	port := conn.LocalAddr().(*net.UDPAddr).Port
	socket := &turnSocket{UDPConn: conn, room: room, service: s, port: port, viewer: user.viewer}
	room.ports[port] = socket
	return socket, &net.UDPAddr{IP: s.ip, Port: port}, nil
}

func (c *turnSocket) Close() error {
	s := c.service
	s.mu.Lock()
	if c.room.ports[c.port] == c {
		delete(c.room.ports, c.port)
	}
	s.dropIdleLocked(c.room)
	s.mu.Unlock()
	return c.UDPConn.Close()
}

func (c *turnSocket) WriteTo(payload []byte, addr net.Addr) (int, error) {
	s := c.service
	dst, ok := addr.(*net.UDPAddr)
	if !ok || !dst.IP.Equal(s.ip) {
		return 0, net.ErrClosed
	}
	s.mu.Lock()
	target := c.room.ports[dst.Port]
	valid := target != nil && target.viewer != c.viewer && c.room.ports[c.port] == c
	s.mu.Unlock()
	if !valid {
		return 0, net.ErrClosed
	}
	if !c.room.lease.Charge(len(payload), c.viewer) {
		return 0, net.ErrClosed
	}
	return c.UDPConn.WriteTo(payload, target.LocalAddr())
}
func (c *turnSocket) ReadFrom(payload []byte) (int, net.Addr, error) {
	for {
		n, from, err := c.UDPConn.ReadFromUDP(payload)
		if err != nil {
			return 0, nil, err
		}
		s := c.service
		s.mu.Lock()
		peer := c.room.ports[from.Port]
		s.mu.Unlock()
		if peer != nil && peer.viewer != c.viewer && from.IP.IsLoopback() && c.room.lease.Active() {
			return n, &net.UDPAddr{IP: s.ip, Port: from.Port}, nil
		}
	}
}

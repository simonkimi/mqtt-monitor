package main

import (
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"fmt"
	"io"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	mqtt "github.com/mochi-mqtt/server/v2"
	"github.com/mochi-mqtt/server/v2/listeners"
	"github.com/mochi-mqtt/server/v2/packets"
)

type ServerState string

const (
	stateStopped  ServerState = "已停止"
	stateStarting ServerState = "启动中"
	stateRunning  ServerState = "监听中"
	stateStopping ServerState = "停止中"
	stateError    ServerState = "错误"
)

type ClientInfo struct {
	ID, Remote, Username string
	ConnectedAt          time.Time
	Interface            InterfaceInfo
}

// Message and its payload are immutable after publication to the manager.
type Message struct {
	ID                        uint64
	ReceivedAt                time.Time
	ServerID, ClientID, Topic string
	QoS                       byte
	Retain                    bool
	Payload                   []byte
}

// ServerSnapshot intentionally excludes passwords and private key paths.
type ServerSnapshot struct {
	ID, Name, Address string
	TLS, Auth         bool
	HistoryLimit      int
	State             ServerState
	Error             string
	Clients           []ClientInfo
	Messages          []*Message // newest first
}

type connectedClient struct {
	info  ClientInfo
	token *mqtt.Client
}

type brokerRuntime struct {
	opMu       sync.Mutex // serializes start, stop, and shutdown
	config     ServerConfig
	broker     *mqtt.Server
	state      ServerState
	err        string
	generation uint64
	clients    map[string]connectedClient
	history    []*Message
	head       int
	nextID     uint64
}

type Manager struct {
	mu      sync.Mutex
	servers map[string]*brokerRuntime
	ids     []string
	closed  bool
	updates chan struct{}
}

func newManager(cfg Config) *Manager {
	m := &Manager{servers: make(map[string]*brokerRuntime), ids: cfg.ids(), updates: make(chan struct{}, 1)}
	for _, id := range m.ids {
		c := cfg.Servers[id]
		c.Auth.Users = append([]UserConfig(nil), c.Auth.Users...)
		m.servers[id] = &brokerRuntime{config: c, state: stateStopped, clients: make(map[string]connectedClient)}
	}
	return m
}

func (m *Manager) changed() {
	select {
	case m.updates <- struct{}{}:
	default:
	}
}

// Start and Stop do network work and must be called outside the UI thread.
func (m *Manager) Start(id string) error {
	r, ok := m.servers[id]
	if !ok {
		return fmt.Errorf("未知服务 %s", id)
	}
	r.opMu.Lock()
	defer r.opMu.Unlock()
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return fmt.Errorf("应用正在关闭")
	}
	if r.state == stateRunning {
		m.mu.Unlock()
		return nil
	}
	r.state, r.err = stateStarting, ""
	r.generation++
	gen := r.generation
	m.mu.Unlock()
	m.changed()

	fail := func(err error) error {
		m.mu.Lock()
		r.state, r.err = stateError, err.Error()
		m.mu.Unlock()
		m.changed()
		return err
	}
	var tlsConfig *tls.Config
	if r.config.TLS.Enabled {
		cert, err := tls.LoadX509KeyPair(r.config.TLS.CertFile, r.config.TLS.KeyFile)
		if err != nil {
			return fail(fmt.Errorf("加载 TLS 证书: %w", err))
		}
		tlsConfig = &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{cert}}
	}
	broker := mqtt.New(&mqtt.Options{Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	hook := &monitorHook{manager: m, serverID: id, generation: gen, users: make(map[string][32]byte), auth: r.config.Auth.Enabled}
	for _, user := range r.config.Auth.Users {
		hook.users[user.Username] = sha256.Sum256([]byte(user.Password))
	}
	if err := broker.AddHook(hook, nil); err != nil {
		_ = broker.Close()
		return fail(err)
	}
	listener := listeners.NewTCP(listeners.Config{ID: id, Address: r.config.address(), TLSConfig: tlsConfig})
	if err := broker.AddListener(listener); err != nil {
		_ = broker.Close()
		return fail(fmt.Errorf("监听 %s: %w", r.config.address(), err))
	}
	if err := broker.Serve(); err != nil {
		_ = broker.Close()
		return fail(err)
	}
	m.mu.Lock()
	r.broker, r.state = broker, stateRunning
	m.mu.Unlock()
	m.changed()
	return nil
}

func (m *Manager) Stop(id string) error {
	r, ok := m.servers[id]
	if !ok {
		return fmt.Errorf("未知服务 %s", id)
	}
	r.opMu.Lock()
	defer r.opMu.Unlock()
	m.mu.Lock()
	broker := r.broker
	r.state, r.err = stateStopping, ""
	r.generation++ // invalidates callbacks from connections being closed
	r.broker = nil
	clear(r.clients)
	m.mu.Unlock()
	m.changed()
	var err error
	if broker != nil {
		err = broker.Close()
	}
	m.mu.Lock()
	r.state = stateStopped
	if err != nil {
		r.state, r.err = stateError, err.Error()
	}
	m.mu.Unlock()
	m.changed()
	return err
}

func (m *Manager) Close() {
	m.mu.Lock()
	m.closed = true
	m.mu.Unlock()
	for _, id := range m.ids {
		_ = m.Stop(id)
	}
}

func (m *Manager) Snapshot() []ServerSnapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]ServerSnapshot, 0, len(m.ids))
	for _, id := range m.ids {
		r := m.servers[id]
		s := ServerSnapshot{ID: id, Name: r.config.Name, Address: r.config.address(), TLS: r.config.TLS.Enabled,
			Auth: r.config.Auth.Enabled, HistoryLimit: r.config.HistoryLimit, State: r.state, Error: r.err}
		for _, client := range r.clients {
			s.Clients = append(s.Clients, client.info)
		}
		sort.Slice(s.Clients, func(i, j int) bool { return s.Clients[i].ID < s.Clients[j].ID })
		for i := len(r.history) - 1; i >= 0; i-- {
			s.Messages = append(s.Messages, r.history[(r.head+i)%len(r.history)])
		}
		out = append(out, s)
	}
	return out
}

// ClearTopic removes recorded history for a topic and its descendants.
func (m *Manager) ClearTopic(id, topic string) {
	m.mu.Lock()
	r := m.servers[id]
	if r == nil {
		m.mu.Unlock()
		return
	}
	kept := make([]*Message, 0, len(r.history))
	for i := range r.history {
		msg := r.history[(r.head+i)%len(r.history)]
		if msg.Topic != topic && !strings.HasPrefix(msg.Topic, topic+"/") {
			kept = append(kept, msg)
		}
	}
	r.history, r.head = kept, 0
	m.mu.Unlock()
	m.changed()
}

func (m *Manager) record(id string, gen uint64, clientID string, pk packets.Packet) {
	m.mu.Lock()
	r := m.servers[id]
	if m.closed || r.generation != gen {
		m.mu.Unlock()
		return
	}
	r.nextID++
	msg := &Message{ID: r.nextID, ReceivedAt: time.Now(), ServerID: id, ClientID: clientID, Topic: pk.TopicName,
		QoS: pk.FixedHeader.Qos, Retain: pk.FixedHeader.Retain, Payload: append([]byte(nil), pk.Payload...)}
	if len(r.history) < r.config.HistoryLimit {
		r.history = append(r.history, msg)
	} else {
		r.history[r.head] = msg
		r.head = (r.head + 1) % len(r.history)
	}
	m.mu.Unlock()
	m.changed()
}

type monitorHook struct {
	mqtt.HookBase
	manager    *Manager
	serverID   string
	generation uint64
	auth       bool
	users      map[string][32]byte
}

func (h *monitorHook) ID() string { return "monitor" }

func (h *monitorHook) Provides(b byte) bool {
	switch b {
	case mqtt.OnConnectAuthenticate, mqtt.OnACLCheck, mqtt.OnSessionEstablished, mqtt.OnDisconnect, mqtt.OnPublished:
		return true
	}
	return false
}

func (h *monitorHook) OnConnectAuthenticate(_ *mqtt.Client, pk packets.Packet) bool {
	if !h.auth {
		return true
	}
	want, ok := h.users[string(pk.Connect.Username)]
	got := sha256.Sum256(pk.Connect.Password)
	return subtle.ConstantTimeCompare(want[:], got[:]) == 1 && ok
}

func (h *monitorHook) OnACLCheck(_ *mqtt.Client, _ string, _ bool) bool { return true }

func (h *monitorHook) OnSessionEstablished(cl *mqtt.Client, _ packets.Packet) {
	// Interface enumeration is OS work; keep it outside the manager lock.
	iface := connectionInterface(cl.Net.Conn)
	m := h.manager
	m.mu.Lock()
	r := m.servers[h.serverID]
	if !m.closed && r.generation == h.generation {
		r.clients[cl.ID] = connectedClient{token: cl, info: ClientInfo{ID: cl.ID, Remote: cl.Net.Remote,
			Username: string(cl.Properties.Username), ConnectedAt: time.Now(), Interface: iface}}
	}
	m.mu.Unlock()
	m.changed()
}

func (h *monitorHook) OnDisconnect(cl *mqtt.Client, _ error, _ bool) {
	m := h.manager
	m.mu.Lock()
	r := m.servers[h.serverID]
	if r.generation == h.generation && r.clients[cl.ID].token == cl {
		delete(r.clients, cl.ID)
	}
	m.mu.Unlock()
	m.changed()
}

func (h *monitorHook) OnPublished(cl *mqtt.Client, pk packets.Packet) {
	if !cl.Net.Inline {
		h.manager.record(h.serverID, h.generation, cl.ID, pk)
	}
}

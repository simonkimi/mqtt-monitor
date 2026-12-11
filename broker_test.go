package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	mqtt "github.com/mochi-mqtt/server/v2"
	"github.com/mochi-mqtt/server/v2/packets"
)

func TestClearTopicHistory(t *testing.T) {
	for _, tc := range []struct {
		topic string
		want  []uint64
	}{
		{"a", []uint64{8, 7, 6}},
		{"a/", []uint64{8, 7, 6, 3, 2}},
		{"", []uint64{7, 6, 5, 4, 3, 2}},
	} {
		t.Run(tc.topic, func(t *testing.T) {
			m := testManager(t, Config{Servers: map[string]ServerConfig{
				"a": {Port: 1883, HistoryLimit: 7}, "b": {Port: 1884},
			}})
			// Fill and wrap the history ring before deleting from it.
			for _, topic := range []string{"expired", "a", "a/b", "a/", "a//b", "ab", "a1", "/a"} {
				fixtureMessage(m, "a", topic, `{}`)
			}
			fixtureMessage(m, "b", "a", `{}`)
			before := m.Snapshot()
			m.ClearTopic("a", tc.topic)
			after := m.Snapshot()
			var ids []uint64
			for _, msg := range after[0].Messages {
				ids = append(ids, msg.ID)
			}
			if !slices.Equal(ids, tc.want) {
				t.Fatalf("remaining history: %v, want %v", ids, tc.want)
			}
			if len(before[0].Messages) != 7 || before[0].Messages[0].ID != 8 || len(after[1].Messages) != 1 {
				t.Fatal("clear changed an earlier snapshot or another server")
			}
			// New records must keep increasing IDs and retain receive order
			// through another rollover after the ring has been compacted.
			for range 8 {
				fixtureMessage(m, "a", "a/new", `{}`)
			}
			for i, msg := range m.Snapshot()[0].Messages {
				if msg.ID != uint64(16-i) {
					t.Fatalf("wrong message after clear and rollover: %d", msg.ID)
				}
			}
			m.ClearTopic("a", "a")
			if len(m.Snapshot()[0].Messages) != 0 {
				t.Fatal("clear all matching history left messages")
			}
			m.ClearTopic("a", "a")
			fixtureMessage(m, "a", "a", `{}`)
			if got := m.Snapshot()[0].Messages; len(got) != 1 || got[0].ID != 17 {
				t.Fatal("record after clearing all history failed")
			}
		})
	}
}

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()
	return port
}

func testManager(t *testing.T, cfg Config) *Manager {
	t.Helper()
	if err := cfg.normalize(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	m := newManager(cfg)
	t.Cleanup(m.Close)
	return m
}

func eventually(t *testing.T, ready func() bool) {
	t.Helper()
	deadline := time.NewTimer(3 * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	for {
		if ready() {
			return
		}
		select {
		case <-deadline.C:
			t.Fatal("timed out waiting for broker state")
		case <-tick.C:
		}
	}
}

// A small wire client deliberately independent of the broker's packet encoder.
// It uses actual TCP/TLS connections and supports MQTT 3.1.1 and MQTT 5.
type wireClient struct {
	net.Conn
	version byte
}

func mqttString(s string) []byte {
	return append([]byte{byte(len(s) >> 8), byte(len(s))}, []byte(s)...)
}

func (c *wireClient) send(header byte, body []byte) error {
	packet := []byte{header}
	for n := len(body); ; {
		b := byte(n % 128)
		n /= 128
		if n > 0 {
			b |= 128
		}
		packet = append(packet, b)
		if n == 0 {
			break
		}
	}
	_, err := io.Copy(c.Conn, bytes.NewReader(append(packet, body...)))
	return err
}

func (c *wireClient) read() (byte, []byte, error) {
	var b [1]byte
	if _, err := io.ReadFull(c, b[:]); err != nil {
		return 0, nil, err
	}
	header := b[0]
	n, multiplier := 0, 1
	for i := 0; i < 4; i++ {
		if _, err := io.ReadFull(c, b[:]); err != nil {
			return 0, nil, err
		}
		n += int(b[0]&127) * multiplier
		if b[0]&128 == 0 {
			body := make([]byte, n)
			_, err := io.ReadFull(c, body)
			return header, body, err
		}
		multiplier *= 128
	}
	return 0, nil, fmt.Errorf("invalid remaining length")
}

func connectWire(address, id, username, password string, version byte, tlsConfig *tls.Config) (*wireClient, error) {
	dialer := &net.Dialer{Timeout: time.Second}
	var conn net.Conn
	var err error
	if tlsConfig != nil {
		conn, err = tls.DialWithDialer(dialer, "tcp", address, tlsConfig)
	} else {
		conn, err = dialer.Dial("tcp", address)
	}
	if err != nil {
		return nil, err
	}
	c := &wireClient{Conn: conn, version: version}
	c.SetDeadline(time.Now().Add(3 * time.Second))
	flags := byte(2) // clean session / clean start
	if username != "" {
		flags |= 0xc0
	}
	body := append(mqttString("MQTT"), version, flags, 0, 60)
	if version == 5 {
		body = append(body, 0)
	} // CONNECT properties
	body = append(body, mqttString(id)...)
	if username != "" {
		body = append(body, mqttString(username)...)
		body = append(body, mqttString(password)...)
	}
	if err := c.send(0x10, body); err != nil {
		c.Close()
		return nil, err
	}
	h, response, err := c.read()
	if err != nil {
		c.Close()
		return nil, err
	}
	if h != 0x20 || len(response) < 2 || response[1] != 0 {
		c.Close()
		return nil, fmt.Errorf("CONNECT rejected: %x %x", h, response)
	}
	return c, nil
}

func mustConnect(t *testing.T, cfg ServerConfig, id, user, password string, version byte, tc *tls.Config) *wireClient {
	t.Helper()
	c, err := connectWire(cfg.address(), id, user, password, version, tc)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

func (c *wireClient) publish(topic, payload string, qos byte, retain bool) error {
	body := mqttString(topic)
	if qos > 0 {
		body = append(body, 0, 7)
	}
	if c.version == 5 {
		body = append(body, 0)
	}
	body = append(body, payload...)
	header := byte(0x30) | qos<<1
	if retain {
		header |= 1
	}
	if err := c.send(header, body); err != nil {
		return err
	}
	if qos > 0 {
		h, _, err := c.read()
		if err != nil {
			return err
		}
		if qos == 1 && h != 0x40 || qos == 2 && h != 0x50 {
			return fmt.Errorf("unexpected publish ack %x", h)
		}
		if qos == 2 {
			if err := c.send(0x62, []byte{0, 7}); err != nil {
				return err
			}
			h, _, err = c.read()
			if err != nil || h != 0x70 {
				return fmt.Errorf("PUBCOMP %x: %v", h, err)
			}
		}
	}
	return nil
}

func (c *wireClient) subscribe(topic string) error {
	body := []byte{0, 1}
	if c.version == 5 {
		body = append(body, 0)
	}
	body = append(body, mqttString(topic)...)
	body = append(body, 0) // subscribe at QoS 0
	if err := c.send(0x82, body); err != nil {
		return err
	}
	h, response, err := c.read()
	if err != nil || h != 0x90 || len(response) < 3 || response[len(response)-1] != 0 {
		return fmt.Errorf("SUBACK %x %x: %v", h, response, err)
	}
	return nil
}

func (c *wireClient) receive() (string, string, error) {
	h, body, err := c.read()
	if err != nil {
		return "", "", err
	}
	if h>>4 != 3 || len(body) < 2 {
		return "", "", fmt.Errorf("expected PUBLISH, got %x", h)
	}
	n := int(binary.BigEndian.Uint16(body[:2]))
	if len(body) < n+2 {
		return "", "", io.ErrUnexpectedEOF
	}
	topic := string(body[2 : n+2])
	body = body[n+2:]
	if (h>>1)&3 > 0 {
		body = body[2:]
	}
	if c.version == 5 {
		properties, multiplier, used := 0, 1, 0
		for {
			if used >= len(body) || used == 4 {
				return "", "", io.ErrUnexpectedEOF
			}
			b := body[used]
			used++
			properties += int(b&127) * multiplier
			if b&128 == 0 {
				break
			}
			multiplier *= 128
		}
		if used+properties > len(body) {
			return "", "", io.ErrUnexpectedEOF
		}
		body = body[used+properties:]
	}
	return topic, string(body), nil
}

func makeCertificate(t *testing.T, name string) (TLSConfig, *tls.Config) {
	t.Helper()
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: name},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), DNSNames: []string{"localhost"}, IPAddresses: []net.IP{net.ParseIP("127.0.0.1")},
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, template, template, pub, key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	cfg := TLSConfig{Enabled: true, CertFile: filepath.Join(dir, "server.crt"), KeyFile: filepath.Join(dir, "server.key")}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	if err := os.WriteFile(cfg.CertFile, certPEM, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg.KeyFile, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}), 0600); err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(certPEM)
	return cfg, &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
}

func TestIndependentBrokers(t *testing.T) {
	a := ServerConfig{Host: "127.0.0.1", Port: freePort(t), Auth: AuthConfig{Enabled: true, Users: []UserConfig{{"same", "password-a"}, {"extra", "extra-a"}}}}
	b := ServerConfig{Host: "127.0.0.1", Port: freePort(t), Auth: AuthConfig{Enabled: true, Users: []UserConfig{{"same", "password-b"}}}}
	m := testManager(t, Config{Servers: map[string]ServerConfig{"a": a, "b": b}})
	var wg sync.WaitGroup
	for _, id := range []string{"a", "b"} {
		wg.Go(func() {
			if err := m.Start(id); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	for _, attempt := range []struct {
		cfg            ServerConfig
		user, password string
	}{{a, "same", "password-b"}, {b, "same", "password-a"}, {b, "extra", "extra-a"}, {a, "", ""}} {
		if c, err := connectWire(attempt.cfg.address(), "bad", attempt.user, attempt.password, 4, nil); err == nil {
			c.Close()
			t.Fatal("cross-server or anonymous credentials accepted")
		}
	}
	ca := mustConnect(t, a, "same-client", "same", "password-a", 4, nil)
	cb := mustConnect(t, b, "same-client", "same", "password-b", 5, nil)
	extra := mustConnect(t, a, "extra-client", "extra", "extra-a", 4, nil)
	extra.Close()
	if err := ca.publish("device/status", `{"server":"a"}`, 1, true); err != nil {
		t.Fatal(err)
	}
	if err := cb.publish("device/status", `{"server":"b"}`, 2, false); err != nil {
		t.Fatal(err)
	}
	eventually(t, func() bool {
		s := m.Snapshot()
		return len(s[0].Messages) == 1 && len(s[1].Messages) == 1 && len(s[0].Clients) == 1 && len(s[1].Clients) == 1
	})
	snap := m.Snapshot()
	if string(snap[0].Messages[0].Payload) != `{"server":"a"}` || string(snap[1].Messages[0].Payload) != `{"server":"b"}` {
		t.Fatal("history crossed broker boundary")
	}
	sa := mustConnect(t, a, "subscriber", "same", "password-a", 4, nil)
	sb := mustConnect(t, b, "subscriber", "same", "password-b", 5, nil)
	if err := sa.subscribe("device/#"); err != nil {
		t.Fatal(err)
	}
	if topic, payload, err := sa.receive(); err != nil || topic != "device/status" || payload != `{"server":"a"}` {
		t.Fatalf("retained: %s %s %v", topic, payload, err)
	}
	if err := sb.subscribe("device/#"); err != nil {
		t.Fatal(err)
	}
	if err := ca.publish("device/status", `{"a":2}`, 0, false); err != nil {
		t.Fatal(err)
	}
	if _, payload, err := sa.receive(); err != nil || payload != `{"a":2}` {
		t.Fatalf("delivery: %s %v", payload, err)
	}
	sb.SetReadDeadline(time.Now().Add(80 * time.Millisecond))
	if _, _, err := sb.receive(); err == nil {
		t.Fatal("subscription received other broker's message")
	}
	sb.SetReadDeadline(time.Now().Add(3 * time.Second))
	if err := cb.publish("device/status", `{"b":2}`, 1, false); err != nil {
		t.Fatal(err)
	}
	if _, payload, err := sb.receive(); err != nil || payload != `{"b":2}` {
		t.Fatalf("independent subscription: %s %v", payload, err)
	}
	eventually(t, func() bool { s := m.Snapshot(); return len(s[0].Messages) == 2 && len(s[1].Messages) == 2 })
	if err := m.Stop("a"); err != nil {
		t.Fatal(err)
	}
	if m.Snapshot()[1].State != stateRunning || len(m.Snapshot()[0].Messages) != 2 {
		t.Fatal("stop affected other server or lost history")
	}
	listener, err := net.Listen("tcp", a.address())
	if err != nil {
		t.Fatalf("port was not released: %v", err)
	}
	listener.Close()
	if err := m.Start("a"); err != nil {
		t.Fatal(err)
	}
	ca2 := mustConnect(t, a, "same-client", "same", "password-a", 4, nil)
	if err := ca2.publish("other", `null`, 0, false); err != nil {
		t.Fatal(err)
	}
	if err := cb.publish("other", `true`, 0, false); err != nil {
		t.Fatal(err)
	}
	eventually(t, func() bool { s := m.Snapshot(); return len(s[0].Messages) == 3 && len(s[1].Messages) == 3 })
	if m.Snapshot()[0].Messages[0].ID != 3 {
		t.Fatal("message IDs reused after restart")
	}
}

func TestTLSAndAuthenticationCombinations(t *testing.T) {
	certA, trustA := makeCertificate(t, "A")
	certB, trustB := makeCertificate(t, "B")
	for _, tlsOn := range []bool{false, true} {
		for _, authOn := range []bool{false, true} {
			t.Run(fmt.Sprintf("tls=%t/auth=%t", tlsOn, authOn), func(t *testing.T) {
				cfg := ServerConfig{Host: "127.0.0.1", Port: freePort(t), TLS: certA, Auth: AuthConfig{Enabled: authOn, Users: []UserConfig{{"user", "secret"}}}}
				cfg.TLS.Enabled = tlsOn
				m := testManager(t, Config{Servers: map[string]ServerConfig{"a": cfg}})
				if err := m.Start("a"); err != nil {
					t.Fatal(err)
				}
				var trust *tls.Config
				if tlsOn {
					trust = trustA
				}
				user, password := "", ""
				if authOn {
					user, password = "user", "secret"
				}
				c := mustConnect(t, cfg, "device", user, password, 5, trust)
				if err := c.publish("json", `{"id":9007199254740993}`, 1, false); err != nil {
					t.Fatal(err)
				}
				eventually(t, func() bool { return len(m.Snapshot()[0].Messages) == 1 })
				clients := m.Snapshot()[0].Clients
				if len(clients) != 1 || clients[0].Interface != (InterfaceInfo{Type: "本机回环", LocalIP: "127.0.0.1"}) {
					t.Fatalf("TCP/TLS connection interface: %+v", clients)
				}
				if authOn {
					if bad, err := connectWire(cfg.address(), "bad", "user", "wrong", 4, trust); err == nil {
						bad.Close()
						t.Fatal("wrong password accepted")
					}
				}
			})
		}
	}
	m := testManager(t, Config{Servers: map[string]ServerConfig{
		"a": {Host: "127.0.0.1", Port: freePort(t), TLS: certA}, "b": {Host: "127.0.0.1", Port: freePort(t), TLS: certB},
	}})
	for _, id := range m.ids {
		if err := m.Start(id); err != nil {
			t.Fatal(err)
		}
	}
	mustConnect(t, m.servers["a"].config, "a", "", "", 4, trustA)
	mustConnect(t, m.servers["b"].config, "b", "", "", 4, trustB)
	if c, err := connectWire(m.servers["b"].config.address(), "wrong-trust", "", "", 4, trustA); err == nil {
		c.Close()
		t.Fatal("B accepted A's trust root")
	}
}

func TestStartFailuresAndRetry(t *testing.T) {
	occupied, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer occupied.Close()
	m := testManager(t, Config{Servers: map[string]ServerConfig{
		"a": {Host: "127.0.0.1", Port: freePort(t)},
		"b": {Host: "127.0.0.1", Port: occupied.Addr().(*net.TCPAddr).Port},
		"c": {Host: "127.0.0.1", Port: freePort(t), TLS: TLSConfig{Enabled: true, CertFile: "missing.crt", KeyFile: "missing.key"}},
	}})
	if err := m.Start("a"); err != nil {
		t.Fatal(err)
	}
	if err := m.Start("b"); err == nil {
		t.Fatal("occupied port accepted")
	}
	if err := m.Start("c"); err == nil {
		t.Fatal("missing certificate accepted")
	}
	s := m.Snapshot()
	if s[0].State != stateRunning || s[1].State != stateError || s[2].State != stateError {
		t.Fatalf("states: %+v", s)
	}
	occupied.Close()
	if err := m.Start("b"); err != nil {
		t.Fatalf("retry: %v", err)
	}
	m.Close()
	m.Close()
	if err := m.Start("a"); err == nil {
		t.Fatal("start after shutdown accepted")
	}
}

func TestReconnectHistoryAndStaleEvents(t *testing.T) {
	m := testManager(t, Config{Servers: map[string]ServerConfig{"a": {Host: "127.0.0.1", Port: freePort(t), HistoryLimit: 2}}})
	if err := m.Start("a"); err != nil {
		t.Fatal(err)
	}
	cfg := m.servers["a"].config
	old := mustConnect(t, cfg, "same", "", "", 4, nil)
	newer := mustConnect(t, cfg, "same", "", "", 4, nil)
	old.Close()
	for i := range 3 {
		if err := newer.publish("topic", fmt.Sprint(i), 1, false); err != nil {
			t.Fatal(err)
		}
	}
	eventually(t, func() bool {
		s := m.Snapshot()[0]
		return len(s.Clients) == 1 && len(s.Messages) == 2 && s.Messages[0].ID == 3
	})
	before := m.Snapshot()[0]
	if before.Messages[1].ID != 2 || before.Clients[0].ID != "same" {
		t.Fatalf("history/client state: %+v", before)
	}
	m.mu.Lock()
	gen := m.servers["a"].generation
	m.mu.Unlock()
	if err := m.Stop("a"); err != nil {
		t.Fatal(err)
	}
	if err := m.Start("a"); err != nil {
		t.Fatal(err)
	}
	h := &monitorHook{manager: m, serverID: "a", generation: gen}
	h.OnSessionEstablished(&mqtt.Client{ID: "stale"}, packets.Packet{})
	m.record("a", gen, "stale", packets.Packet{TopicName: "stale", Payload: []byte("stale")})
	if s := m.Snapshot()[0]; len(s.Clients) != 0 || s.Messages[0].ID != 3 {
		t.Fatal("stale generation modified current state")
	}
}

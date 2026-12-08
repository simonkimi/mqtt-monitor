package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeConfig(t *testing.T, source string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoadConfigIndependentSettings(t *testing.T) {
	path := writeConfig(t, `servers:
  a:
    port: 1883
    tls:
      enabled: true
      cert_file: certs/a.crt
      key_file: certs/a.key
    auth:
      enabled: true
      users:
        - username: same
          password: a-password
        - username: extra
          password: extra-password
  b:
    port: 8883
    auth:
      enabled: true
      users:
        - username: same
          password: b-password
`)
	cfg, err := loadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	a, b := cfg.Servers["a"], cfg.Servers["b"]
	if a.TLS.CertFile != filepath.Join(filepath.Dir(path), "certs", "a.crt") || a.TLS.KeyFile != filepath.Join(filepath.Dir(path), "certs", "a.key") {
		t.Fatalf("relative TLS paths: %+v", a.TLS)
	}
	if b.TLS.Enabled || a.Auth.Users[0].Password == b.Auth.Users[0].Password || len(b.Auth.Users) != 1 {
		t.Fatal("server settings were shared")
	}
	if b.Name != "b" || b.Host != "0.0.0.0" || b.HistoryLimit != 10000 {
		t.Fatalf("defaults: %+v", b)
	}
	if cfg.ids()[0] != "a" {
		t.Fatal("IDs not sorted")
	}
}

func TestConfigErrors(t *testing.T) {
	for name, source := range map[string]string{
		"empty":              "servers: {}",
		"duplicate-port":     "servers: {a: {port: 1883}, b: {port: 1883}}",
		"duplicate-id":       "servers:\n  a: {port: 1883}\n  a: {port: 1884}",
		"unknown":            "servers: {a: {port: 1883, autth: {enabled: true}}}",
		"invalid-port":       "servers: {a: {port: 65536}}",
		"invalid-limit":      "servers: {a: {port: 1883, history_limit: -1}}",
		"no-users":           "servers: {a: {port: 1883, auth: {enabled: true}}}",
		"empty-password":     "servers: {a: {port: 1883, auth: {enabled: true, users: [{username: a, password: ''}]}}}",
		"duplicate-user":     "servers: {a: {port: 1883, auth: {enabled: true, users: [{username: a, password: x}, {username: a, password: y}]}}}",
		"missing-key":        "servers: {a: {port: 1883, tls: {enabled: true, cert_file: a.crt}}}",
		"multiple-documents": "servers: {a: {port: 1883}}\n---\nservers: {b: {port: 1884}}",
		"malformed":          "servers: [",
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := loadConfig(writeConfig(t, source)); err == nil {
				t.Fatal("expected configuration error")
			}
		})
	}
	_, err := loadConfig(writeConfig(t, "servers: {a: {port: secret-password}}"))
	if err == nil || strings.Contains(err.Error(), "secret-password") {
		t.Fatalf("decoder exposed a source value: %v", err)
	}
	if _, err := loadConfig(filepath.Join(t.TempDir(), "missing.yaml")); err == nil {
		t.Fatal("missing file accepted")
	}
}

func TestExampleConfig(t *testing.T) {
	cfg, err := loadConfig("config.yaml")
	if err != nil || len(cfg.Servers) != 2 {
		t.Fatalf("example: %v", err)
	}
}

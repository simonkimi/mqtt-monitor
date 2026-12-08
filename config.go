package main

import (
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

type Config struct {
	Servers map[string]ServerConfig `yaml:"servers"`
}

type ServerConfig struct {
	Name         string     `yaml:"name"`
	Host         string     `yaml:"host"`
	Port         int        `yaml:"port"`
	HistoryLimit int        `yaml:"history_limit"`
	TLS          TLSConfig  `yaml:"tls"`
	Auth         AuthConfig `yaml:"auth"`
}

type TLSConfig struct {
	Enabled  bool   `yaml:"enabled"`
	CertFile string `yaml:"cert_file"`
	KeyFile  string `yaml:"key_file"`
}

type AuthConfig struct {
	Enabled bool         `yaml:"enabled"`
	Users   []UserConfig `yaml:"users"`
}

type UserConfig struct {
	Username string `yaml:"username"`
	Password string `yaml:"password"`
}

func loadConfig(path string) (Config, error) {
	f, err := os.Open(path)
	if err != nil {
		return Config{}, fmt.Errorf("读取配置 %s: %w", path, err)
	}
	defer f.Close()
	decoder := yaml.NewDecoder(f)
	decoder.KnownFields(true)
	var cfg Config
	if err := decoder.Decode(&cfg); err != nil {
		// YAML decoder errors can contain source values, including passwords.
		return Config{}, fmt.Errorf("配置格式错误，请检查 YAML 语法、重复键和字段名称")
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return Config{}, fmt.Errorf("配置只能包含一个 YAML 文档")
	}
	base, err := filepath.Abs(filepath.Dir(path))
	if err != nil {
		return Config{}, err
	}
	if err := cfg.normalize(base); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func (c *Config) normalize(base string) error {
	if len(c.Servers) == 0 {
		return fmt.Errorf("配置中至少需要一个 MQTT 服务")
	}
	ports := make(map[int]string)
	for _, id := range c.ids() {
		cfg := c.Servers[id]
		if strings.TrimSpace(id) == "" {
			return fmt.Errorf("服务 ID 不能为空")
		}
		if cfg.Name == "" {
			cfg.Name = id
		}
		if cfg.Host == "" {
			cfg.Host = "0.0.0.0"
		}
		if cfg.Port < 1 || cfg.Port > 65535 {
			return fmt.Errorf("服务 %s: port 必须在 1–65535 之间", id)
		}
		if other, ok := ports[cfg.Port]; ok {
			return fmt.Errorf("服务 %s 与 %s 使用了相同端口 %d", id, other, cfg.Port)
		}
		ports[cfg.Port] = id
		if cfg.HistoryLimit == 0 {
			cfg.HistoryLimit = 10000
		}
		if cfg.HistoryLimit < 1 {
			return fmt.Errorf("服务 %s: history_limit 必须大于零", id)
		}
		if cfg.TLS.Enabled {
			if cfg.TLS.CertFile == "" || cfg.TLS.KeyFile == "" {
				return fmt.Errorf("服务 %s: TLS 需要 cert_file 和 key_file", id)
			}
			if !filepath.IsAbs(cfg.TLS.CertFile) {
				cfg.TLS.CertFile = filepath.Join(base, cfg.TLS.CertFile)
			}
			if !filepath.IsAbs(cfg.TLS.KeyFile) {
				cfg.TLS.KeyFile = filepath.Join(base, cfg.TLS.KeyFile)
			}
		}
		if cfg.Auth.Enabled {
			if len(cfg.Auth.Users) == 0 {
				return fmt.Errorf("服务 %s: 认证已开启，但未配置账号", id)
			}
			seen := make(map[string]bool)
			for _, user := range cfg.Auth.Users {
				if user.Username == "" || user.Password == "" || seen[user.Username] {
					return fmt.Errorf("服务 %s: 账号和密码不能为空，用户名不能重复", id)
				}
				seen[user.Username] = true
			}
		}
		c.Servers[id] = cfg
	}
	return nil
}

func (c Config) ids() []string {
	ids := make([]string, 0, len(c.Servers))
	for id := range c.Servers {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

func (c ServerConfig) address() string {
	return net.JoinHostPort(c.Host, strconv.Itoa(c.Port))
}

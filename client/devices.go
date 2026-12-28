package main

import (
	"context"
	"crypto/ed25519"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"sync"

	"agentworkspace/client/shell"
	"github.com/egoist/mygo"
)

type secretStore interface {
	Get(string) ([]byte, error)
	Set(string, []byte, ...mygo.SecretOptions) error
	Delete(string) error
}

type host struct {
	Root        []byte `json:"root"`
	Certificate []byte `json:"certificate"`
	Device      string `json:"device"`
	Address     string `json:"address"`
}

type registry struct {
	Active string          `json:"active"`
	Hosts  map[string]host `json:"hosts"`
}

type client struct {
	dir    string
	keys   secretStore
	links  network
	assets fs.FS
	show   func(*shell.View, context.CancelFunc) error
	scan   func(context.Context) (string, error)
	decode func(context.Context, []byte) (string, error)

	switching sync.Mutex
	mu        sync.Mutex
	book      registry
	warning   string
	finding   chan struct{}
}

func (c *client) restore() error {
	c.book.Hosts = make(map[string]host)
	body, err := os.ReadFile(filepath.Join(c.dir, "hosts.json"))
	if !errors.Is(err, os.ErrNotExist) {
		var saved registry
		if err != nil || json.Unmarshal(body, &saved) != nil || saved.Hosts == nil {
			c.warning = "无法读取主机记录，请重新配对"
		} else {
			c.book = saved
			for id, h := range c.book.Hosts {
				if id != fingerprint(h.Root) || h.Device == "" {
					delete(c.book.Hosts, id)
				}
			}
		}
	}
	if id := c.book.Active; id != "" {
		if h, ok := c.book.Hosts[id]; ok {
			if err := c.open(context.Background(), h, nil); err == nil {
				return nil
			}
		}
		c.warning = "无法恢复已配对的身份，请检查系统安全存储或重新扫码"
		c.book.Active = ""
	}
	return c.open(context.Background(), host{}, nil)
}

func (c *client) save() error {
	return shell.SaveJSON(filepath.Join(c.dir, "hosts.json"), c.book)
}

func (h host) key() string { return "device-" + fingerprint(h.Root) + "-" + h.Device }

func (c *client) profile(life context.Context, h host, private ed25519.PrivateKey) (*shell.Profile, error) {
	root, err := x509.ParseCertificate(h.Root)
	if err != nil {
		return nil, invalidCode
	}
	leaf, err := x509.ParseCertificate(h.Certificate)
	if err != nil || fingerprint(leaf.RawSubjectPublicKeyInfo) != h.Device {
		return nil, invalidCode
	}
	if private == nil {
		seed, err := c.keys.Get(h.key())
		if err != nil || len(seed) != ed25519.SeedSize {
			return nil, errors.New("无法从系统安全存储恢复设备身份，请重新配对")
		}
		private = ed25519.NewKeyFromSeed(seed)
	}
	return &shell.Profile{
		Root: root, Device: tls.Certificate{Certificate: [][]byte{h.Certificate}, PrivateKey: private}, DataDir: c.dir,
		DialTLSContext: func(ctx context.Context, cfg *tls.Config) (net.Conn, error) {
			ctx, cancel := context.WithCancel(ctx)
			defer cancel()
			stop := context.AfterFunc(life, cancel)
			defer stop()
			return c.dial(ctx, cfg, h)
		},
	}, nil
}

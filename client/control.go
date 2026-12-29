package main

import (
	"context"
	"crypto/ed25519"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"agentworkspace/client/shell"
	"github.com/egoist/mygo"
)

type label struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type status struct {
	Active    string  `json:"active,omitempty"`
	Hosts     []label `json:"hosts"`
	Pending   *label  `json:"pending,omitempty"`
	Error     string  `json:"error,omitempty"`
	Camera    bool    `json:"camera"`
	Path      string  `json:"path,omitempty"`
	PathError string  `json:"path_error,omitempty"`
}

type operation struct {
	cancel  context.CancelFunc
	pending *label
}

type control struct {
	*client
	life   context.Context
	active string
	device string
	tls    *tls.Config
	watch  *pathWatch
	lock   sync.Mutex
	busy   *operation
}

func (s *control) status() status {
	s.lock.Lock()
	s.mu.Lock()
	out := status{Active: s.active, Hosts: []label{}, Error: s.warning, Camera: runtime.GOOS == "ios" || runtime.GOOS == "android"}
	if s.busy != nil {
		out.Pending = s.busy.pending
	}
	for id, h := range s.book.Hosts {
		name := "主机 " + id[:12]
		if address, err := netip.ParseAddrPort(h.Address); err == nil {
			name += " · " + address.Addr().String()
		}
		out.Hosts = append(out.Hosts, label{ID: id, Name: name})
	}
	s.mu.Unlock()
	s.lock.Unlock()
	if s.active != "" {
		out.Path, out.PathError = s.pathStatus()
	}
	sort.Slice(out.Hosts, func(i, j int) bool { return out.Hosts[i].ID < out.Hosts[j].ID })
	return out
}

func (s *control) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	fail := func(code int, message string) {
		w.WriteHeader(code)
		json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"code": "invalid", "message": message}})
	}
	action := strings.TrimPrefix(r.URL.Path, "/_client/control/")
	if s.life.Err() != nil {
		fail(403, "此窗口已失效")
		return
	}
	if action == "status" && r.Method == http.MethodGet {
		json.NewEncoder(w).Encode(s.status())
		return
	}
	if r.Method != http.MethodPost {
		fail(405, "此操作不可用")
		return
	}
	if action == "visibility" {
		var in struct {
			Visible *bool `json:"visible"`
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 128))
		dec.DisallowUnknownFields()
		if dec.Decode(&in) != nil || dec.Decode(new(any)) != io.EOF || in.Visible == nil {
			fail(400, "请求内容无效")
			return
		}
		s.visibility(*in.Visible)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	s.lock.Lock()
	if action == "cancel" {
		if s.busy != nil && s.busy.pending != nil {
			s.busy.cancel()
			s.busy = nil
		}
		s.lock.Unlock()
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if s.busy != nil || s.life.Err() != nil {
		s.lock.Unlock()
		fail(409, "请先完成当前操作")
		return
	}
	ctx, cancel := context.WithCancel(s.life)
	op := &operation{cancel: cancel}
	s.busy = op
	s.lock.Unlock()
	var in struct {
		Name string `json:"name"`
		ID   string `json:"id"`
	}
	var raw string
	var err error
	switch action {
	case "scan", "switch":
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
		dec.DisallowUnknownFields()
		if dec.Decode(&in) != nil || dec.Decode(new(any)) != io.EOF {
			err = errors.New("请求内容无效")
		} else if action == "scan" {
			raw, err = s.scan(r.Context())
		}
	case "import":
		var data []byte
		in.Name, err = url.PathUnescape(r.Header.Get("X-Device-Name"))
		if err == nil {
			data, err = io.ReadAll(http.MaxBytesReader(w, r.Body, maxCodePhoto))
		}
		if err != nil {
			err = errors.New("请输入设备名称并选择不超过 16 MiB 的图片")
		} else {
			raw, err = s.decode(r.Context(), data)
		}
	default:
		err = errors.New("此操作不可用")
	}
	var e *enrollment
	var h host
	if err == nil {
		if action == "switch" {
			s.mu.Lock()
			h = s.book.Hosts[in.ID]
			if h.Device == "" || in.ID == s.active {
				err = errors.New("请选择其他已配对的主机")
			}
			s.mu.Unlock()
		} else {
			e, err = s.links.prepare(raw, in.Name)
		}
	}
	if err != nil || r.Context().Err() != nil {
		cancel()
		s.lock.Lock()
		s.busy = nil
		s.lock.Unlock()
		if err != nil {
			fail(400, err.Error())
		}
		return
	}
	s.mu.Lock()
	s.warning = ""
	s.mu.Unlock()
	if e != nil {
		s.lock.Lock()
		op.pending = &e.device
		s.lock.Unlock()
		w.WriteHeader(http.StatusAccepted)
	} else {
		w.WriteHeader(http.StatusNoContent)
	}
	http.NewResponseController(w).Flush()
	go s.complete(ctx, op, e, h)
}

func (s *control) complete(ctx context.Context, op *operation, e *enrollment, h host) {
	defer op.cancel()
	var err error
	var private ed25519.PrivateKey
	if e != nil {
		pairCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
		h, err = s.links.enroll(pairCtx, e)
		if errors.Is(pairCtx.Err(), context.DeadlineExceeded) {
			err = errors.New("配对已过期，请在主机重新生成二维码")
		}
		private = e.private
	}
	s.lock.Lock()
	defer s.lock.Unlock()
	if s.busy != op || s.life.Err() != nil {
		return
	}
	if err == nil {
		err = s.open(ctx, h, private)
	}
	if err != nil {
		s.mu.Lock()
		s.warning = err.Error()
		s.mu.Unlock()
		s.busy = nil
	}
}

func (c *client) newControl(h host) (*control, context.CancelFunc) {
	life, cancel := context.WithCancel(context.Background())
	s := &control{client: c, life: life}
	if h.Device != "" {
		s.active = fingerprint(h.Root)
		s.device = h.Device
	}
	return s, func() { cancel(); s.visibility(false) }
}

func (c *client) open(ctx context.Context, h host, private ed25519.PrivateKey) error {
	c.switching.Lock()
	defer c.switching.Unlock()
	s, cancel := c.newControl(h)
	var profile *shell.Profile
	var err error
	if h.Device != "" {
		profile, err = s.profile(h, private)
		if err != nil {
			cancel()
			return err
		}
	}
	view, err := shell.Open(c.assets, profile, s)
	if err != nil {
		cancel()
		return err
	}
	if ctx.Err() == nil && h.Device != "" {
		err = c.activate(h, private)
	}
	if err == nil {
		err = ctx.Err()
	}
	if err == nil {
		s.visibility(true)
		err = c.show(view, cancel)
	}
	if err != nil {
		cancel()
		view.Close()
	}
	return err
}

func secretOptions() mygo.SecretOptions {
	return mygo.SecretOptions{ThisDeviceOnly: runtime.GOOS == "ios" || runtime.GOOS == "android"}
}

func (c *client) activate(h host, private ed25519.PrivateKey) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if private != nil {
		if err := c.keys.Set(h.key(), private.Seed(), secretOptions()); err != nil {
			return errors.New("无法保存到系统安全存储，请在主机移除此设备后重试")
		}
	}
	id := fingerprint(h.Root)
	old, had := c.book.Hosts[id]
	active := c.book.Active
	if private == nil {
		if active == id {
			return nil
		}
		h = old
	}
	c.book.Active = id
	c.book.Hosts[id] = h
	err := c.save()
	if err != nil {
		c.book.Active = active
		if had {
			c.book.Hosts[id] = old
		} else {
			delete(c.book.Hosts, id)
		}
	}
	if err != nil {
		if private != nil {
			c.keys.Delete(h.key())
		}
		return errors.New("无法保存主机记录，请检查本地数据目录")
	}
	if private != nil && had && old.Device != h.Device {
		c.keys.Delete(old.key())
		c.keys.Delete(old.networkKey())
	}
	return nil
}

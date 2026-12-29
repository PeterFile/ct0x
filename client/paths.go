package main

import (
	"context"
	"encoding/json"
	"net"
	"time"

	"agentworkspace/client/shell"
	"agentworkspace/internal/remote/mesh"
)

type activePath struct {
	endpoint
	pool  *shell.Route
	stale bool
}

type pathWatch struct {
	*control
	ctx    context.Context
	cancel context.CancelFunc
	ready  chan struct{}
	wake   chan struct{}
	route  *activePath
	issue  error
	node   meshNode
	grant  mesh.Grant
}

func (s *control) startWatch() {
	ctx, cancel := context.WithCancel(s.life)
	s.watch = &pathWatch{control: s, ctx: ctx, cancel: cancel, ready: make(chan struct{}), wake: make(chan struct{}, 1)}
	go s.watch.run()
}

func (s *control) visibility(visible bool) {
	s.mu.Lock()
	w := s.watch
	if visible {
		if w == nil && s.active != "" && s.life.Err() == nil && s.book.Active == s.active && s.book.Hosts[s.active].Device == s.device {
			s.startWatch()
		}
		s.mu.Unlock()
		return
	}
	s.watch = nil
	s.mu.Unlock()
	if w != nil {
		w.close()
	}
}

func (w *pathWatch) current() bool {
	return w.watch == w && w.ctx.Err() == nil && w.book.Active == w.active && w.book.Hosts[w.active].Device == w.device
}

func (w *pathWatch) usable(active *activePath) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.current() && w.route == active && !active.stale
}

func (w *pathWatch) close() {
	w.cancel()
	if w.route != nil {
		w.route.pool.Close()
	}
	if w.node != nil {
		w.node.Close()
	}
}

func (s *control) selected(ctx context.Context, wait bool) (*activePath, error) {
	s.mu.Lock()
	w := s.watch
	if w == nil || !w.current() {
		s.mu.Unlock()
		return nil, nil
	}
	ready := w.ready
	s.mu.Unlock()
	if wait && ready != nil {
		select {
		case <-ctx.Done():
			return nil, nil
		case <-w.ctx.Done():
			return nil, nil
		case <-ready:
		}
	}
	s.mu.Lock()
	active, issue := w.route, w.issue
	if !w.current() {
		s.mu.Unlock()
		return nil, nil
	}
	if active != nil && active.stale {
		s.mu.Unlock()
		return nil, issue
	}
	s.mu.Unlock()
	if active != nil {
		var failure error
		if active.node != nil {
			if active.meshPath(ctx) != active.path {
				failure = active.mode.offline()
			}
		} else if !s.links.valid(active.address) {
			failure = unreachable
		}
		if !w.usable(active) {
			return nil, nil
		}
		if failure != nil {
			if ctx.Err() == nil {
				w.retry(active, failure)
			}
			return nil, failure
		}
	}
	return active, issue
}

func (s *control) pathStatus() (string, string) {
	active, err := s.selected(s.life, false)
	var message string
	if err == unreachable {
		message = "无法连接已配对的主机，请回到同一局域网同步配置"
	} else if err != nil {
		message = err.Error()
	}
	switch {
	case active != nil:
		return active.path, message
	case err != nil:
		return "unreachable", message
	default:
		return "connecting", ""
	}
}

func (s *control) route(ctx context.Context, read bool) *shell.Route {
	active, _ := s.selected(ctx, read)
	if active == nil {
		return nil
	}
	return active.pool
}

func (w *pathWatch) retry(active *activePath, err error) {
	w.mu.Lock()
	if !w.current() || w.route != active {
		w.mu.Unlock()
		return
	}
	if authenticationError(err) {
		w.remember("", mesh.Grant{})
		w.startWatch()
		w.mu.Unlock()
		w.close()
		return
	}
	if err == directFailure || err == relayFailure || err == unreachable {
		active.stale = true
		w.issue = err
	}
	select {
	case w.wake <- struct{}{}:
	default:
	}
	w.mu.Unlock()
}

func (h host) networkKey() string { return "network-" + h.key() }

func (w *pathWatch) remember(address string, grant mesh.Grant) error {
	id := w.active
	h := w.book.Hosts[id]
	next := h
	var warning error
	if address != "" {
		next.Address = address
	}
	if grant != (mesh.Grant{}) && w.grant != grant {
		data, _ := json.Marshal(grant)
		if w.keys.Set(h.networkKey(), data, secretOptions()) != nil {
			grant = mesh.Grant{}
			warning = grantFailure
		}
	}
	next.Public = grant != (mesh.Grant{})
	if h.Public && !next.Public && w.keys.Delete(h.networkKey()) != nil {
		warning = grantFailure
	}
	w.grant = grant
	if next.Address != h.Address || next.Public != h.Public {
		w.book.Hosts[id] = next
		if w.save() != nil {
			w.warning = "未能保存主机连接记录，下次请在局域网重新连接"
		}
	}
	return warning
}

func (w *pathWatch) publish(e endpoint, grant mesh.Grant, issue error) {
	w.mu.Lock()
	if !w.current() {
		w.mu.Unlock()
		return
	}
	var retired meshNode
	if e.address != "" || issue == identityFailure || issue == grantFailure {
		if warning := w.remember(e.address, grant); warning != nil && issue == nil {
			issue = warning
		}
		retired, w.node = w.node, nil
	}
	old := w.route
	if e.address == "" && e.node == nil {
		w.route = nil
	} else if old == nil || old.stale || old.address != e.address || old.path != e.path || old.mode != e.mode {
		active := &activePath{endpoint: e}
		active.pool = shell.NewRoute(w.ctx, func(ctx context.Context) (net.Conn, error) {
			conn, err := w.dial(ctx, e)
			if err == nil && !w.usable(active) {
				conn.Close()
				return nil, unreachable
			}
			return conn, err
		}, func(err error) { w.retry(active, err) })
		w.route = active
	}
	if old == w.route {
		old = nil
	}
	w.issue = issue
	if w.ready != nil {
		close(w.ready)
		w.ready = nil
	}
	w.mu.Unlock()
	if old != nil {
		old.pool.Close()
	}
	if retired != nil {
		retired.Close()
	}
}

func (w *pathWatch) open(grant mesh.Grant) (meshNode, error) {
	if grant.Direct != "" {
		if !validGrant(grant) {
			return nil, grantFailure
		}
		dial := w.links.dialDirect
		if dial == nil {
			dial = (&net.Dialer{Timeout: 3 * time.Second}).DialContext
		}
		return directPeer{address: grant.Direct, dial: dial}, nil
	}
	ctx, cancel := context.WithTimeout(w.ctx, 40*time.Second)
	defer cancel()
	if w.links.open != nil {
		return w.links.open(ctx, grant)
	}
	return mesh.Open(ctx, grant)
}

func (w *pathWatch) run() {
	w.mu.Lock()
	if !w.current() {
		w.mu.Unlock()
		return
	}
	h := w.book.Hosts[w.active]
	if h.Public {
		data, err := w.keys.Get(h.networkKey())
		if err != nil || json.Unmarshal(data, &w.grant) != nil || !validGrant(w.grant) {
			w.grant = mesh.Grant{}
			w.issue = grantFailure
		}
	}
	w.mu.Unlock()
	for w.ctx.Err() == nil {
		delay := w.check()
		if delay == 0 {
			return
		}
		select {
		case <-w.ctx.Done():
			return
		case <-w.wake:
		case <-time.After(delay):
		}
	}
}

func (w *pathWatch) check() time.Duration {
	w.mu.Lock()
	if !w.current() {
		w.mu.Unlock()
		return 0
	}
	h := w.book.Hosts[w.active]
	mode := publicMode{epoch: w.grant.Epoch, relay: w.grant.Relay}
	w.mu.Unlock()
	e, g, err := w.findLAN(w.ctx, h, mode)
	if err != unreachable {
		e.mode = publicMode{}
		w.publish(e, g, err)
		return 10 * time.Second
	}
	w.mu.Lock()
	if !w.current() {
		w.mu.Unlock()
		return 0
	}
	node, grant, issue := w.node, w.grant, w.issue
	w.mu.Unlock()
	if grant == (mesh.Grant{}) {
		if h.Public {
			err = grantFailure
		} else if issue == grantFailure || issue == identityFailure {
			err = issue
		}
		w.publish(endpoint{}, grant, err)
		return 5 * time.Second
	}
	if node == nil {
		node, err = w.open(grant)
		if err != nil {
			w.publish(endpoint{}, grant, mode.offline())
			return 10 * time.Second
		}
		w.mu.Lock()
		if !w.current() {
			w.mu.Unlock()
			node.Close()
			return 0
		}
		w.node = node
		w.mu.Unlock()
	}
	e = endpoint{node: node, mode: mode}
	ctx, cancel := context.WithTimeout(w.ctx, 5*time.Second)
	defer cancel()
	for {
		e.path = e.meshPath(ctx)
		w.mu.Lock()
		if w.current() && w.route != nil && w.route.node != nil && w.route.path != e.path {
			w.route.stale = true
			w.issue = mode.offline()
		}
		w.mu.Unlock()
		if e.path == "direct" || e.path == "relay" && mode.relay {
			break
		}
		if e.path != "" {
			w.publish(endpoint{}, mesh.Grant{}, grantFailure)
			return 5 * time.Second
		}
		select {
		case <-ctx.Done():
			w.publish(endpoint{}, grant, mode.offline())
			return time.Second
		case <-time.After(500 * time.Millisecond):
		}
	}
	if _, err = w.probe(w.ctx, e); err != nil {
		if err != identityFailure && err != grantFailure {
			err = mode.offline()
		}
		w.publish(endpoint{}, mesh.Grant{}, err)
		return 5 * time.Second
	}
	w.publish(e, grant, nil)
	return 10 * time.Second
}

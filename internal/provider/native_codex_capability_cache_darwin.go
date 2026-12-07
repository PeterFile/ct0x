package provider

import (
	"context"
	"errors"
	"sync"
)

type darwinCodexProofCache struct {
	mu      sync.Mutex
	entries map[string]*darwinCodexProofEntry
}

type darwinCodexProofEntry struct {
	key   darwinCodexProbeKey
	proof darwinCodexProof
	err   error
	done  chan struct{}
}

func (c *darwinCodexProofCache) lookup(key darwinCodexProbeKey) (darwinCodexProof, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry := c.entries[key.binary.path]
	if entry == nil || entry.key != key {
		return darwinCodexProof{}, false
	}
	select {
	case <-entry.done:
		return entry.proof, entry.err == nil
	default:
		return darwinCodexProof{}, false
	}
}

func (c *darwinCodexProofCache) check(ctx context.Context, key darwinCodexProbeKey, probe func(context.Context) (darwinCodexProof, error)) (darwinCodexProof, error) {
	if err := ctx.Err(); err != nil {
		return darwinCodexProof{}, err
	}
	path := key.binary.path
	c.mu.Lock()
	if entry := c.entries[path]; entry != nil && entry.key == key {
		c.mu.Unlock()
		select {
		case <-ctx.Done():
			return darwinCodexProof{}, ctx.Err()
		case <-entry.done:
			if err := ctx.Err(); err != nil {
				return darwinCodexProof{}, err
			}
			return entry.proof, entry.err
		}
	}
	if c.entries == nil {
		c.entries = make(map[string]*darwinCodexProofEntry)
	}
	entry := &darwinCodexProofEntry{key: key, done: make(chan struct{})}
	c.entries[path] = entry
	c.mu.Unlock()

	proof, err := probe(ctx)
	if ctx.Err() != nil {
		proof, err = darwinCodexProof{}, errors.Join(ctx.Err(), err)
	}
	c.mu.Lock()
	if err != nil && c.entries[path] == entry {
		delete(c.entries, path)
	}
	entry.proof, entry.err = proof, err
	close(entry.done)
	c.mu.Unlock()
	return proof, err
}

package provider

import (
	"crypto/rand"
	"encoding/json"
	"io"
	"os"
	"syscall"
)

const (
	piPromptCacheBinding   = "prompt-cache-binding.json"
	piPromptCacheApplied   = "prompt-cache-applied"
	piPromptCacheUnchanged = "prompt-cache-unchanged"
)

type piPromptCache struct {
	root  *os.Root
	nonce string
}

func (r *piRun) armPromptCache(key string) *piPromptCache {
	if key == "" {
		return nil
	}
	dir := r.dir
	if r.kernel != nil {
		dir = r.bindingDir
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil
	}
	nonce := rand.Text()
	binding, err := root.OpenFile(piPromptCacheBinding, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0400)
	if err != nil {
		root.Close()
		return nil
	}
	err = json.NewEncoder(binding).Encode(struct {
		Key   string `json:"key"`
		Nonce string `json:"nonce"`
	}{Key: key, Nonce: nonce})
	closeErr := binding.Close()
	if err != nil || closeErr != nil {
		root.Remove(piPromptCacheBinding)
		root.Close()
		return nil
	}
	return &piPromptCache{root: root, nonce: nonce}
}

func (c *piPromptCache) finish() (applied *bool, clean bool) {
	if c == nil {
		return nil, true
	}
	defer c.root.Close()
	if c.matches(piPromptCacheApplied) {
		applied = new(true)
	} else if c.matches(piPromptCacheUnchanged) {
		applied = new(false)
	}
	clean = true
	for _, name := range []string{piPromptCacheBinding, piPromptCacheApplied, piPromptCacheUnchanged} {
		if err := c.root.Remove(name); err != nil && !os.IsNotExist(err) {
			clean = false
		}
	}
	return applied, clean
}

func (c *piPromptCache) matches(name string) bool {
	f, err := c.root.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return false
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() != int64(len(c.nonce)) {
		return false
	}
	data := make([]byte, len(c.nonce))
	_, err = io.ReadFull(f, data)
	return err == nil && string(data) == c.nonce
}

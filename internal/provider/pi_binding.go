package provider

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"slices"

	"agentworkspace/internal/domain"
)

type piBinding struct {
	account piAccountBinding
	models  []domain.ModelCandidate
	assets  [3]piNativeAsset
}

func (b *executableBinding) pi() *piBinding {
	return b.driver.(*piBinding)
}

func (p *piBinding) equal(other driverBinding) bool {
	o, ok := other.(*piBinding)
	return ok && p.account == o.account && p.assets == o.assets && slices.Equal(p.models, o.models)
}

func (p *piBinding) current() bool {
	for _, asset := range p.assets {
		if !asset.current() {
			return false
		}
	}
	return true
}

func (p *piBinding) identitySuffix() string {
	if p.assets[0].file.path == "" {
		return ""
	}
	digest := sha256.New()
	for _, asset := range p.assets {
		fmt.Fprintln(digest, asset.file.path, asset.file.fingerprint(), hex.EncodeToString(asset.digest[:]))
	}
	return "/pi-assets:" + hex.EncodeToString(digest.Sum(nil))
}

func nativePiCandidate(binding *executableBinding) bool {
	path := binding.selection.Path
	return binding.fromMetadata && filepath.Base(path) == "pi" &&
		len(binding.files) == 2 && binding.files[1].path == filepath.Join(filepath.Dir(path), "package.json")
}

type piNativeAsset struct {
	file   executableFile
	digest [32]byte
}

func (a piNativeAsset) current() bool {
	path := a.file.path
	if path == "" {
		return true
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil || real != path {
		return false
	}
	current, err := executableStat(path)
	return err == nil && current == a.file
}

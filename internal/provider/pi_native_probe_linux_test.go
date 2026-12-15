package provider

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestLinuxPiAssetReplacementInvalidatesBinding(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "resource")
	if err := os.WriteFile(path, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	asset, _, err := readLinuxPiAsset(path)
	if err != nil {
		t.Fatal(err)
	}
	binding := &executableBinding{piNative: piNativeBinding{assets: [3]piNativeAsset{asset, asset}, candidate: true, ready: true}}
	if !binding.current() {
		t.Fatal("original resource did not match its binding")
	}
	if err := os.Rename(path, path+".replaced"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(path+".replaced", path); err != nil {
		t.Fatal(err)
	}
	if binding.current() {
		t.Fatal("symlink replacement preserved the resource identity")
	}
	if _, err := checkedLinuxPiArtifacts(context.Background(), binding); err == nil {
		t.Fatal("replaced Linux Pi resource was admitted")
	}
}

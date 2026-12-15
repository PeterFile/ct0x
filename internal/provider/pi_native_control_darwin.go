package provider

import (
	"os"
	"path/filepath"
	"syscall"

	"agentworkspace/internal/domain"
)

func prepareDarwinNativePiHome(control, source string, local bool) (home, auth, alias string, cleanup func(), _ error) {
	canonical, err := filepath.EvalSymlinks(filepath.Join(source, "auth.json"))
	if local && os.IsNotExist(err) {
		home = filepath.Join(control, "pi-home")
		auth = filepath.Join(home, "auth.json")
		if err := os.Mkdir(home, 0700); err != nil {
			return "", "", "", nil, err
		}
		if err := os.WriteFile(auth, []byte("{}"), 0400); err != nil {
			return "", "", "", nil, err
		}
		return home, auth, auth, func() { _ = os.RemoveAll(home) }, nil
	}
	if err != nil {
		return "", "", "", nil, piAccountUnavailable
	}
	before, err := os.Lstat(canonical)
	if err != nil || !privateDarwinPiAuth(before) {
		return "", "", "", nil, piAccountUnavailable
	}
	home, auth, cleanup, err = preparePiHome(control, source)
	if err != nil {
		return "", "", "", nil, domain.Problem{Code: domain.Unavailable, Message: "无法建立同卷只读 Pi 登录凭据视图"}
	}
	alias = filepath.Join(home, "auth.json")
	view, aliasErr := os.Lstat(alias)
	original, authErr := os.Lstat(auth)
	if auth != canonical || aliasErr != nil || authErr != nil || !privateDarwinPiAuth(view) || !privateDarwinPiAuth(original) ||
		!os.SameFile(before, original) || !os.SameFile(original, view) {
		cleanup()
		return "", "", "", nil, piAccountUnavailable
	}
	return home, auth, alias, cleanup, nil
}

func privateDarwinPiAuth(info os.FileInfo) bool {
	if info == nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return false
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Uid == uint32(os.Geteuid())
}

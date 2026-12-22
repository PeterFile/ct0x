//go:build darwin

package provider

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"agentworkspace/internal/domain"
)

const darwinSandbox = "/usr/bin/sandbox-exec"

type darwinNativeProfile struct {
	terminal           string
	readTrees          []string
	readFiles          []string
	metadataTrees      []string
	writeTrees         []string
	denyWrites         []string
	execFiles          []string
	loopback           []string
	loopbackBind       []string
	workerRelay        string
	managedPreferences bool
	cfprefsRead        bool
	keychainRead       bool
}

func (profile darwinNativeProfile) writeTo(path string) error {
	read := []string{"/System", "/usr/lib", "/usr/bin", "/bin", "/private/etc", "/dev", "/usr/share/icu", "/Library/Apple/System/Library", "/private/var/db/timezone"}
	read = append(read, profile.readTrees...)
	files := append([]string{"/", "/System/Volumes/Data", "/etc", "/var", "/tmp", "/private/tmp", "/private/var/select", "/private/var/select/sh"}, profile.readFiles...)
	ancestors := append(slices.Clone(read), files...)
	ancestors = append(ancestors, profile.metadataTrees...)
	for _, root := range ancestors {
		if root == "" {
			continue
		}
		for parent := filepath.Dir(root); parent != "/" && parent != "."; parent = filepath.Dir(parent) {
			files = append(files, parent)
		}
	}
	for _, timezone := range []string{"/private/var/db/timezone/zoneinfo", "/private/etc/localtime"} {
		real, err := filepath.EvalSymlinks(timezone)
		if err == nil {
			files = append(files, timezone)
			for parent := filepath.Dir(real); parent != "/" && parent != "."; parent = filepath.Dir(parent) {
				files = append(files, parent)
			}
			if info, err := os.Stat(real); err == nil && info.IsDir() {
				read = append(read, real)
			} else {
				files = append(files, real)
			}
		}
	}
	builder := strings.Builder{}
	builder.WriteString("(version 1)\n(deny default)\n(deny network*)\n")
	builder.WriteString("(allow sysctl-read)\n")
	builder.WriteString("(allow process-fork)\n")
	builder.WriteString("(allow file-read-metadata)\n")
	if profile.managedPreferences {
		builder.WriteString("(allow mach-lookup (global-name \"com.apple.cfprefsd.daemon\") " +
			"(global-name \"com.apple.cfprefsd.agent\") (local-name \"com.apple.cfprefsd.agent\"))\n")
		builder.WriteString("(allow ipc-posix-shm-read* (ipc-posix-name-prefix \"apple.cfprefs.\"))\n")
		builder.WriteString("(allow user-preference-read (preference-domain \"com.openai.codex\"))\n")
	} else if profile.cfprefsRead {
		builder.WriteString("(allow mach-lookup (global-name \"com.apple.cfprefsd.daemon\") " +
			"(global-name \"com.apple.cfprefsd.agent\") (local-name \"com.apple.cfprefsd.agent\"))\n")
		builder.WriteString("(allow ipc-posix-shm-read* (ipc-posix-name-prefix \"apple.cfprefs.\"))\n")
	}
	if profile.keychainRead {
		builder.WriteString("(allow mach-lookup (global-name \"com.apple.SecurityServer\") " +
			"(global-name \"com.apple.securityd\") (global-name \"com.apple.security.agent\"))\n")
	}
	builder.WriteString("(allow signal (target same-sandbox))\n")
	builder.WriteString("(allow process-info* (target same-sandbox))\n")
	if len(profile.execFiles) != 0 {
		darwinFileRule(&builder, "allow", "process-exec", "literal", profile.execFiles)
	} else {
		execTrees := append(slices.Clone(read), profile.writeTrees...)
		darwinFileRule(&builder, "allow", "process-exec", "subpath", execTrees)
		darwinFileRule(&builder, "allow", "process-exec", "literal", files)
	}
	if profile.terminal != "" {
		darwinFileRule(&builder, "allow", "file-ioctl", "literal", []string{profile.terminal})
	}
	darwinFileRule(&builder, "allow", "file-read*", "subpath", read)
	darwinFileRule(&builder, "allow", "file-read*", "literal", files)
	darwinFileRule(&builder, "allow", "file-read-metadata", "subpath", profile.metadataTrees)
	darwinFileRule(&builder, "allow", "file-write*", "subpath", profile.writeTrees)
	darwinFileRule(&builder, "allow", "file-write*", "literal", []string{"/dev/null"})
	darwinFileRule(&builder, "deny", "file-write*", "subpath", profile.denyWrites)
	if len(profile.loopback) != 0 || len(profile.loopbackBind) != 0 {
		builder.WriteString("(allow system-socket (socket-domain AF_INET))\n")
	}
	if len(profile.loopback) != 0 {
		builder.WriteString("(allow network-outbound")
		for _, address := range profile.loopback {
			host, port, err := net.SplitHostPort(address)
			if err != nil || host != "127.0.0.1" || port == "" || port == "0" {
				return domain.PreconditionFailed
			}
			builder.WriteString(" (require-all (remote tcp " + strconv.Quote("localhost:"+port) + ") (socket-domain AF_INET))")
		}
		builder.WriteString(")\n")
	}
	if len(profile.loopbackBind) != 0 {
		builder.WriteString("(allow network-bind network-inbound")
		for _, address := range profile.loopbackBind {
			host, port, err := net.SplitHostPort(address)
			if err != nil || host != "127.0.0.1" || port == "" || port == "0" {
				return domain.PreconditionFailed
			}
			builder.WriteString(" (require-all (local ip " + strconv.Quote("localhost:"+port) + ") (socket-domain AF_INET))")
		}
		builder.WriteString(")\n")
	}
	if profile.workerRelay != "" {
		builder.WriteString("(allow system-socket (socket-domain AF_UNIX))\n")
		builder.WriteString("(allow network-outbound (remote unix-socket (path " +
			strconv.Quote(profile.workerRelay) + ")))\n")
	}
	return os.WriteFile(path, []byte(builder.String()), 0400)
}

func darwinFileRule(writer *strings.Builder, verdict, operation, filter string, paths []string) {
	if len(paths) == 0 {
		return
	}
	paths = slices.Clone(paths)
	slices.Sort(paths)
	writer.WriteString("(" + verdict + " " + operation)
	for _, path := range slices.Compact(paths) {
		writer.WriteString(" (" + filter + " " + strconv.Quote(path) + ")")
	}
	writer.WriteString(")\n")
}

func (profile darwinNativeProfile) sandboxedCommand(policy, binary, directory string, env, args []string) (*exec.Cmd, error) {
	if _, err := os.Stat(darwinSandbox); err != nil {
		return nil, domain.Problem{Code: domain.Unavailable, Message: "macOS 原生执行需要系统 Seatbelt 启动器"}
	}
	if err := profile.writeTo(policy); err != nil {
		return nil, err
	}
	cmd := exec.Command(darwinSandbox, append([]string{"-f", policy, binary}, args...)...)
	cmd.Dir, cmd.Env = directory, env
	return cmd, nil
}

func darwinNativeModelPath(path string) (string, error) {
	real, err := filepath.EvalSymlinks(path)
	if err != nil || !filepath.IsAbs(real) {
		return "", errors.Join(domain.PreconditionFailed, err)
	}
	info, err := os.Lstat(real)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
		return "", fmt.Errorf("Codex 可执行路径不可验证: %w", errors.Join(domain.PreconditionFailed, err))
	}
	return real, nil
}

func startDarwinModelEgress(ctx context.Context, caPath string, extraCA []byte, scope nativeModelEgressScope, dial nativeModelDial) (*nativeModelEgress, error) {
	listener, err := newDarwinTLSLoopback(ctx, caPath, extraCA)
	if err != nil {
		return nil, err
	}
	return nativeModelEgressOnListener(ctx, listener, "", scope, dial), nil
}

func newDarwinTLSLoopback(ctx context.Context, caPath string, extraCA []byte) (net.Listener, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	cert, ca, err := nativeControlTLS()
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(caPath, append(ca, extraCA...), 0400); err != nil {
		return nil, err
	}
	bound, err := newDarwinLoopbackListener()
	if err != nil {
		return nil, err
	}
	return tls.NewListener(bound, &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}), nil
}

type darwinLoopbackListener struct {
	net.Listener
	ipv6 net.Listener
}

func (listener darwinLoopbackListener) Close() error {
	v4Err := listener.Listener.Close()
	v6Err := listener.ipv6.Close()
	if errors.Is(v6Err, net.ErrClosed) {
		v6Err = nil
	}
	return errors.Join(v4Err, v6Err)
}

func newDarwinLoopbackListener() (net.Listener, error) {
	for range 4 {
		v4, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			return nil, err
		}
		port := strconv.Itoa(v4.Addr().(*net.TCPAddr).Port)
		v6, err := net.Listen("tcp6", net.JoinHostPort("::1", port))
		if err == nil {
			go func() {
				for {
					client, err := v6.Accept()
					if err != nil {
						return
					}
					_ = client.Close()
				}
			}()
			return darwinLoopbackListener{Listener: v4, ipv6: v6}, nil
		}
		if errors.Is(err, syscall.EADDRNOTAVAIL) || errors.Is(err, syscall.EAFNOSUPPORT) {
			return v4, nil
		}
		_ = v4.Close()
		if !errors.Is(err, syscall.EADDRINUSE) {
			return nil, err
		}
	}
	return nil, errors.New("无法独占本机模型出口端口")
}

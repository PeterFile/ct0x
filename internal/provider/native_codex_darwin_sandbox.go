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
	readTrees          []string
	readFiles          []string
	metadataTrees      []string
	writeTrees         []string
	denyWrites         []string
	execFiles          []string
	loopback           []string
	workerRelay        string
	managedPreferences bool
}

func (profile darwinNativeProfile) writeTo(path string) error {
	read := []string{"/System", "/usr/lib", "/usr/bin", "/bin", "/private/etc", "/dev", "/usr/share/icu"}
	read = append(read, profile.readTrees...)
	files := append([]string{"/", "/etc", "/var", "/private/var/select", "/private/var/select/sh"}, profile.readFiles...)
	ancestors := append(slices.Clone(read), files...)
	ancestors = append(ancestors, profile.metadataTrees...)
	for _, root := range ancestors {
		for parent := filepath.Dir(root); parent != "/"; parent = filepath.Dir(parent) {
			files = append(files, parent)
		}
	}
	for _, timezone := range []string{"/private/var/db/timezone/zoneinfo", "/private/etc/localtime"} {
		real, err := filepath.EvalSymlinks(timezone)
		if err == nil {
			files = append(files, timezone)
			for parent := filepath.Dir(real); parent != "/"; parent = filepath.Dir(parent) {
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
	builder.WriteString("(version 1)\n(allow default)\n")
	builder.WriteString("(deny network*)\n(deny mach-lookup mach-register appleevent-send job-creation)\n")
	builder.WriteString("(deny file-mount file-unmount file-issue-extension)\n")
	builder.WriteString("(deny user-preference-read user-preference-write)\n")
	if profile.managedPreferences {
		builder.WriteString("(allow mach-lookup (global-name \"com.apple.cfprefsd.daemon\") " +
			"(global-name \"com.apple.cfprefsd.agent\") (local-name \"com.apple.cfprefsd.agent\"))\n")
		builder.WriteString("(allow user-preference-read (preference-domain \"com.openai.codex\"))\n")
	}
	builder.WriteString("(deny signal)(allow signal (target same-sandbox))\n")
	builder.WriteString("(deny process-info*)(allow process-info* (target same-sandbox))\n")
	if len(profile.execFiles) != 0 {
		builder.WriteString("(deny process-exec)\n")
		darwinFileRule(&builder, "allow", "process-exec", "literal", profile.execFiles)
	}
	builder.WriteString("(deny file-read*)\n")
	darwinFileRule(&builder, "allow", "file-read*", "subpath", read)
	darwinFileRule(&builder, "allow", "file-read*", "literal", files)
	darwinFileRule(&builder, "allow", "file-read-metadata", "subpath", profile.metadataTrees)
	builder.WriteString("(deny file-write*)\n")
	darwinFileRule(&builder, "allow", "file-write*", "subpath", profile.writeTrees)
	darwinFileRule(&builder, "allow", "file-write*", "literal", []string{"/dev/null"})
	darwinFileRule(&builder, "deny", "file-write*", "subpath", profile.denyWrites)
	if len(profile.loopback) != 0 {
		builder.WriteString("(allow network-outbound")
		for _, address := range profile.loopback {
			host, port, err := net.SplitHostPort(address)
			if err != nil || host != "127.0.0.1" || port == "" || port == "0" {
				return domain.PreconditionFailed
			}
			builder.WriteString(" (remote ip " + strconv.Quote("localhost:"+port) + ")")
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

func darwinNativeToolchainRoots() ([]string, string) {
	roots := make([]string, 0, 4)
	path := []string{"/usr/bin", "/bin", "/usr/sbin", "/sbin"}
	for _, candidate := range []string{"/usr/local/bin/go", "/opt/homebrew/bin/go", "/usr/local/go/bin/go"} {
		real, err := filepath.EvalSymlinks(candidate)
		if err != nil || filepath.Base(real) != "go" || filepath.Base(filepath.Dir(real)) != "bin" {
			continue
		}
		root := filepath.Dir(filepath.Dir(real))
		for _, expected := range []string{"/usr/local/Cellar/go/", "/opt/homebrew/Cellar/go/", "/usr/local/go"} {
			if root == expected || strings.HasPrefix(root, expected) {
				roots = append(roots, root)
				path = append(path, filepath.Join(root, "bin"))
				break
			}
		}
	}
	if info, err := os.Stat("/Library/Developer/CommandLineTools"); err == nil && info.IsDir() {
		roots = append(roots, "/Library/Developer/CommandLineTools")
	}
	return roots, strings.Join(path, ":")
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
	listener := tls.NewListener(bound, &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12})
	return nativeModelEgressOnListener(ctx, listener, "", scope, dial), nil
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

//go:build darwin && cgo

package provider

/*
#include <libproc.h>
#include <sys/proc_info.h>
#include <stdlib.h>
*/
import "C"

import (
	"bufio"
	"context"
	"encoding/base64"
	"net"
	"net/http"
	"strconv"
	"time"
	"unsafe"

	"agentworkspace/internal/domain"
)

func tcp4TupleBelongsToPID(pid int, laddr, raddr *net.TCPAddr) (bool, error) {
	wantLIP, okL := ipv4Bytes(laddr.IP)
	wantRIP, okR := ipv4Bytes(raddr.IP)
	if !okL || !okR || pid <= 0 {
		return false, nil
	}
	bufSize := C.proc_pidinfo(C.int(pid), C.PROC_PIDLISTFDS, 0, nil, 0)
	if bufSize <= 0 {
		return false, domain.Unavailable
	}
	allocSize := bufSize + C.int(32*C.sizeof_struct_proc_fdinfo)
	buf := C.malloc(C.size_t(allocSize))
	if buf == nil {
		return false, domain.Unavailable
	}
	defer C.free(buf)
	n := C.proc_pidinfo(C.int(pid), C.PROC_PIDLISTFDS, 0, buf, allocSize)
	if n <= 0 {
		return false, domain.Unavailable
	}
	count := int(n) / int(C.sizeof_struct_proc_fdinfo)
	fds := unsafe.Slice((*C.struct_proc_fdinfo)(buf), count)

	for _, fd := range fds {
		if fd.proc_fdtype != C.PROX_FDTYPE_SOCKET {
			continue
		}
		var si C.struct_socket_fdinfo
		sn := C.proc_pidfdinfo(C.int(pid), fd.proc_fd, C.PROC_PIDFDSOCKETINFO, unsafe.Pointer(&si), C.int(C.sizeof_struct_socket_fdinfo))
		if sn != C.int(C.sizeof_struct_socket_fdinfo) {
			continue
		}
		if si.psi.soi_family != C.AF_INET || si.psi.soi_kind != C.SOCKINFO_TCP {
			continue
		}
		in := (*C.struct_in_sockinfo)(unsafe.Pointer(&si.psi.soi_proto))
		procLPort := int(ntohs16(uint16(in.insi_lport)))
		procFPort := int(ntohs16(uint16(in.insi_fport)))
		procLIP := [4]byte(in.insi_laddr[12:16])
		procFIP := [4]byte(in.insi_faddr[12:16])
		if procLPort == raddr.Port && procFPort == laddr.Port && procLIP == wantRIP && procFIP == wantLIP {
			return true, nil
		}
	}
	return false, nil
}

func ipv4Bytes(ip net.IP) ([4]byte, bool) {
	v4 := ip.To4()
	if v4 == nil {
		return [4]byte{}, false
	}
	return [4]byte{v4[0], v4[1], v4[2], v4[3]}, true
}

func ntohs16(v uint16) uint16 {
	return (v >> 8) | (v << 8)
}

func verifyOpenCodeServerOwnership(ctx context.Context, pid int, port int, password string) error {
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	conn, err := (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, "tcp4", addr)
	if err != nil {
		return domain.Problem{Code: domain.Unavailable, Message: "无法连接本地 OpenCode 服务"}
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	laddr, okL := conn.LocalAddr().(*net.TCPAddr)
	raddr, okR := conn.RemoteAddr().(*net.TCPAddr)
	if !okL || !okR {
		return domain.Problem{Code: domain.Unavailable, Message: "OpenCode 监听地址类型不受支持"}
	}
	deadline := time.Now().Add(2 * time.Second)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}
	matched := false
	for {
		ok, _ := tcp4TupleBelongsToPID(pid, laddr, raddr)
		if ok {
			matched = true
			break
		}
		if ctx.Err() != nil || !time.Now().Before(deadline) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !matched {
		return domain.Problem{Code: domain.Unavailable, Message: "无法通过内核套接字归属核验确认 OpenCode 服务身份"}
	}
	if err := conn.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+"/session", nil)
	if err != nil {
		return err
	}
	req.Host = addr
	req.Header.Set("Connection", "close")
	req.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte("opencode:"+password)))
	if err := req.Write(conn); err != nil {
		return domain.Problem{Code: domain.Unavailable, Message: "OpenCode 服务归属握手请求失败"}
	}
	resp, err := http.ReadResponse(bufio.NewReader(conn), req)
	if err != nil {
		return domain.Problem{Code: domain.Unavailable, Message: "OpenCode 服务归属握手未返回有效响应"}
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return domain.Problem{Code: domain.Unavailable, Message: "OpenCode 服务拒绝受控凭据核验"}
	}
	return nil
}

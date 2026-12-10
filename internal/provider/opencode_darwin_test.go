//go:build darwin && cgo

package provider

import (
	"net"
	"os"
	"testing"
	"time"
)

func TestOpenCodeDarwin4TupleOwnership(t *testing.T) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	accepted := make(chan net.Conn, 1)
	go func() {
		conn, err := ln.Accept()
		if err == nil {
			accepted <- conn
		}
	}()

	client, err := net.DialTimeout("tcp4", ln.Addr().String(), 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	srvConn := <-accepted
	defer srvConn.Close()

	laddr := client.LocalAddr().(*net.TCPAddr)
	raddr := client.RemoteAddr().(*net.TCPAddr)
	matched, err := tcp4TupleBelongsToPID(os.Getpid(), laddr, raddr)
	if err != nil || !matched {
		t.Fatalf("self PID 4-tuple check failed: matched=%t err=%v", matched, err)
	}
	wrongMatched, _ := tcp4TupleBelongsToPID(1, laddr, raddr)
	if wrongMatched {
		t.Fatal("unrelated PID 1 falsely matched self listener 4-tuple")
	}
}

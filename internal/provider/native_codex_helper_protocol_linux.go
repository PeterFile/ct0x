package provider

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"net"
	"net/http"
	"sync/atomic"
)

const linuxCodexProbeService = "http://codex-helper.invalid/codex.code_mode.v1.CodeModeHost/"
const linuxCodexProbeMessageLimit = 4096

func probeLinuxCodexHelperRPC(ctx context.Context, conn net.Conn) error {
	var dialed atomic.Bool
	var protocols http.Protocols
	protocols.SetUnencryptedHTTP2(true)
	transport := &http.Transport{
		Protocols: &protocols, MaxResponseHeaderBytes: 2 * linuxCodexProbeMessageLimit,
		DialContext: func(context.Context, string, string) (net.Conn, error) {
			if !dialed.CompareAndSwap(false, true) {
				return nil, protocolError
			}
			return conn, nil
		},
	}
	defer transport.CloseIdleConnections()
	opened, err := linuxCodexProbeRPC(ctx, transport, "OpenSession", nil)
	if err != nil {
		return err
	}
	defer opened.Body.Close()
	frame, err := readLinuxCodexProbeFrame(opened.Body)
	if err != nil {
		return err
	}
	lease := firstLinuxCodexProbeField(firstLinuxCodexProbeField(frame))
	if !nativeID.Match(lease) {
		return protocolError
	}
	leaseField := appendLinuxCodexProbeField(nil, 1, lease)
	if err := finishLinuxCodexProbeRPC(ctx, transport, "CloseSession", leaseField, "0"); err != nil {
		return err
	}
	if err := linuxCodexProbeStatus(opened, "0"); err != nil {
		return err
	}
	rejected := appendLinuxCodexProbeField(leaseField, 2, []byte("aw-probe"))
	rejected = appendLinuxCodexProbeField(rejected, 3, []byte("closed-lease"))
	rejected = appendLinuxCodexProbeField(rejected, 4, []byte("text(1)"))
	return finishLinuxCodexProbeRPC(ctx, transport, "Execute", rejected, "5")
}

func linuxCodexProbeRPC(ctx context.Context, transport *http.Transport, method string, body []byte) (*http.Response, error) {
	frame := make([]byte, 5, 5+len(body))
	binary.BigEndian.PutUint32(frame[1:], uint32(len(body)))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, linuxCodexProbeService+method,
		bytes.NewReader(append(frame, body...)))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/grpc")
	req.Header.Set("TE", "trailers")
	res, err := transport.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	if res.ProtoMajor != 2 || res.StatusCode != http.StatusOK || res.Header.Get("Content-Type") != "application/grpc" {
		_ = res.Body.Close()
		return nil, protocolError
	}
	return res, nil
}

func readLinuxCodexProbeFrame(r io.Reader) ([]byte, error) {
	var prefix [5]byte
	if _, err := io.ReadFull(r, prefix[:]); err != nil {
		return nil, err
	}
	size := binary.BigEndian.Uint32(prefix[1:])
	if prefix[0] != 0 || size > linuxCodexProbeMessageLimit {
		return nil, protocolError
	}
	frame := make([]byte, size)
	_, err := io.ReadFull(r, frame)
	return frame, err
}

func appendLinuxCodexProbeField(dst []byte, field byte, value []byte) []byte {
	dst = append(dst, field<<3|2)
	dst = binary.AppendUvarint(dst, uint64(len(value)))
	return append(dst, value...)
}

func firstLinuxCodexProbeField(frame []byte) []byte {
	if len(frame) < 2 || frame[0] != 10 {
		return nil
	}
	size, width := binary.Uvarint(frame[1:])
	if width <= 0 || size > uint64(len(frame)-1-width) {
		return nil
	}
	return frame[1+width : 1+width+int(size)]
}

func finishLinuxCodexProbeRPC(ctx context.Context, transport *http.Transport, method string, body []byte, status string) error {
	res, err := linuxCodexProbeRPC(ctx, transport, method, body)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	return linuxCodexProbeStatus(res, status)
}

func linuxCodexProbeStatus(res *http.Response, expected string) error {
	if size, err := io.Copy(io.Discard, io.LimitReader(res.Body, linuxCodexProbeMessageLimit+1)); err != nil || size > linuxCodexProbeMessageLimit {
		return protocolError
	}
	header, trailer := res.Header.Get("Grpc-Status"), res.Trailer.Get("Grpc-Status")
	if trailer == "" {
		trailer = header
	}
	if trailer != expected || (header != "" && header != trailer) {
		return protocolError
	}
	return nil
}

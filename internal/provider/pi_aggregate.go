package provider

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
)

func scanPiFrames(w *wire) error {
	reader := bufio.NewReaderSize(w.output, 64<<10)
	var prefix bytes.Buffer
	for {
		chunk, err := reader.ReadSlice('\n')
		if err == bufio.ErrBufferFull {
			prefix.Write(chunk)
			if prefix.Len() < maxWireFrame {
				continue
			}
			frame, err := piAggregate(io.MultiReader(&prefix, &piLineTail{reader: reader}), maxWireFrame)
			if err != nil {
				return err
			}
			if !w.enqueue(frame) {
				return nil
			}
			prefix = bytes.Buffer{}
			continue
		}
		if err != nil && err != io.EOF {
			return err
		}
		if prefix.Len() != 0 {
			prefix.Write(chunk)
			chunk = prefix.Bytes()
		}
		if len(chunk) != 0 && !w.enqueue(bytes.TrimSuffix(bytes.TrimSuffix(chunk, []byte("\n")), []byte("\r"))) {
			return nil
		}
		if err == io.EOF {
			return nil
		}
		prefix.Reset()
	}
}

type piLineTail struct {
	reader *bufio.Reader
	done   bool
}

func (t *piLineTail) Read(p []byte) (int, error) {
	if t.done {
		return 0, io.EOF
	}
	if _, err := t.reader.Peek(1); err != nil {
		return 0, err
	}
	buf, _ := t.reader.Peek(min(len(p), t.reader.Buffered()))
	if end := bytes.IndexByte(buf, '\n'); end >= 0 {
		buf = buf[:end+1]
		t.done = true
	}
	n := copy(p, buf)
	_, err := t.reader.Discard(n)
	return n, err
}

func piAggregate(r io.Reader, limit int64) ([]byte, error) {
	bounded := &io.LimitedReader{R: r, N: limit}
	dec := json.NewDecoder(bounded)
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return nil, protocolError
	}
	readMessage := func() bool {
		start := dec.InputOffset()
		var item *struct{}
		if dec.Decode(&item) != nil || item == nil {
			return false
		}
		bounded.N += dec.InputOffset() - start
		return true
	}
	var kind string
	seen := make(map[string]bool)
	for dec.More() {
		tok, err := dec.Token()
		key, ok := tok.(string)
		if err != nil || !ok || seen[key] {
			return nil, protocolError
		}
		seen[key] = true
		switch key {
		case "type":
			if dec.Decode(&kind) != nil {
				return nil, protocolError
			}
		case "willRetry":
			var retry *bool
			if dec.Decode(&retry) != nil || retry == nil {
				return nil, protocolError
			}
		case "message":
			if !readMessage() {
				return nil, protocolError
			}
		case "messages", "toolResults":
			if tok, err := dec.Token(); err != nil || tok != json.Delim('[') {
				return nil, protocolError
			}
			for dec.More() {
				if !readMessage() {
					return nil, protocolError
				}
			}
			if tok, err := dec.Token(); err != nil || tok != json.Delim(']') {
				return nil, protocolError
			}
		default:
			return nil, protocolError
		}
	}
	if tok, err := dec.Token(); err != nil || tok != json.Delim('}') {
		return nil, protocolError
	}
	if _, err := dec.Token(); err != io.EOF || bounded.N == 0 {
		return nil, protocolError
	}
	switch {
	case kind == "agent_end" && seen["messages"] && !seen["message"] && !seen["toolResults"]:
		return []byte(`{"type":"agent_end"}`), nil
	case kind == "turn_end" && seen["message"] && seen["toolResults"] && !seen["messages"] && !seen["willRetry"]:
		return []byte(`{"type":"turn_end"}`), nil
	}
	return nil, protocolError
}

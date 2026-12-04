package localsandbox

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
)

type TerminalSize struct{ Rows, Cols uint16 }

func (size TerminalSize) valid() bool {
	return size.Rows > 0 && size.Rows <= 512 && size.Cols > 0 && size.Cols <= 512
}

type TerminalCommand struct {
	Kind     string       `json:"kind"`
	Sequence uint64       `json:"sequence"`
	Size     TerminalSize `json:"size,omitempty"`
	Data     []byte       `json:"data,omitempty"`
}

type TerminalEvent struct {
	Kind      string `json:"kind"`
	Sequence  uint64 `json:"sequence,omitempty"`
	Data      []byte `json:"data,omitempty"`
	Failed    bool   `json:"failed,omitempty"`
	Code      *int   `json:"code,omitempty"`
	Signal    int    `json:"signal,omitempty"`
	Cancelled bool   `json:"cancelled,omitempty"`
}

func TerminalFrames(input io.Reader) *bufio.Scanner {
	frames := bufio.NewScanner(input)
	frames.Buffer(make([]byte, 8192), 8192)
	return frames
}

func DecodeTerminalFrame(raw []byte, frame any) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(frame); err != nil {
		return err
	}
	if decoder.Decode(new(any)) != io.EOF {
		return fmt.Errorf("终端控制帧包含额外数据")
	}
	return nil
}

//go:build !linux

package localsandbox

import (
	"context"
	"os/exec"
)

type Attestation struct{}

func command(string, []string, Spec, *PrivateLoopback) (*exec.Cmd, error) {
	return nil, ErrUnavailable
}
func Attach(*exec.Cmd) (*Attestation, error) { return nil, ErrUnavailable }
func (*Attestation) Ready(context.Context) (Receipt, error) {
	return Receipt{}, ErrUnavailable
}
func (*Attestation) Permit() error                 { return ErrUnavailable }
func (*Attestation) Stop() error                   { return ErrUnavailable }
func (*Attestation) Drained(context.Context) error { return ErrUnavailable }
func (*Attestation) Close() error                  { return nil }

func (*Attestation) Alive() (bool, error) { return false, ErrUnavailable }

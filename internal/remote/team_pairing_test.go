package remote

import (
	"net/http"
	"testing"
)

func PairTeamDevices(t *testing.T, business http.Handler) (reader, writer, peer *http.Client, revokeWriter func()) {
	t.Helper()
	f := setup(t)
	f.business = business
	f.terminals, _ = business.(TerminalControl)
	if f.snapshot().Enabled {
		t.Fatal("团队模式不应自动打开远程访问")
	}
	f.enable()
	first, second, third := phone(t), phone(t), phone(t)
	readOnly := f.approve(first)
	writable := f.approveAs(second, "approve_workspace")
	other := f.approveAs(third, "approve_workspace")
	if f.snapshot().TerminalControl {
		t.Fatal("批准工作区访问不应自动允许终端控制")
	}
	addr := f.host.api.Addr().String()
	return client(t, f.state.Root, addr, &readOnly), client(t, f.state.Root, addr, &writable), client(t, f.state.Root, addr, &other), func() {
		f.call(command{Action: "remove", ID: second.id}, 204)
	}
}

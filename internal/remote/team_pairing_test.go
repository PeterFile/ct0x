package remote

import (
	"net/http"
	"testing"
)

func PairTeamDevices(t *testing.T, business http.Handler, teamHostID string) (reader, writer, peer *http.Client, revokeWriter func()) {
	t.Helper()
	f := setupHost(t, teamHostID)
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

func TestTeamWorkspaceDeviceBinding(t *testing.T) {
	for _, tc := range []struct{ name, original, replacement string }{
		{"其他团队", "team-a", "team-b"},
		{"团队登记移到个人主机", "team-a", ""},
		{"旧个人登记移到团队主机", "", "team-b"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := setupHost(t, tc.original)
			f.enable()
			writer := phone(t)
			cert := f.approveAs(writer, "approve_workspace")
			f.teamHostID = tc.replacement
			f.restart()
			if s := f.snapshot(); s.Enabled || s.Error == "" || len(s.Devices) != 0 || f.active.Load() != 0 {
				t.Fatal("错配登记仍能恢复设备或开启访问")
			}
			f.call(command{Action: "enable", Interface: "test"}, 409)
			f.teamHostID = tc.original
			f.restart()
			if s := f.snapshot(); !s.Enabled || len(s.Devices) != 1 || !s.Devices[0].Workspace {
				t.Fatal("恢复原主机后无法读取原登记")
			}
			read(t, client(t, f.state.Root, f.host.api.Addr().String(), &cert), writer.id+":workspace")
		})
	}
}

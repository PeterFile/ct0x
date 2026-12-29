import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { RemoteAccess } from "./RemoteAccess";

const interfaces = [{ name: "en0", address: "192.168.0.8" }, { name: "en1", address: "10.0.0.5" }];
const device = { name: "随身电脑", id: "b".repeat(64) };
const invitation = { invitation_id: "first", expires_at: new Date(Date.now() + 120000).toISOString() };
const enabled = { enabled: true, interfaces, interface: "en1", devices: [] };
const idle = { enabled: false, interfaces, interface: "", devices: [] };
const button = (name: string) => screen.getByRole("button", { name });
const click = (name: string) => fireEvent.click(button(name));
const confirmed = () => new Response(null, { status: 204 });

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
  localStorage.clear();
});

it("先选择网络，再开启、生成和取消一次性邀请，不把管理请求写到本机日志", async () => {
  const issued = { ...invitation, qr: "data:image/png;base64,AA==" };
  const send = vi.fn().mockResolvedValueOnce(Response.json(idle)).mockResolvedValueOnce(confirmed())
    .mockResolvedValueOnce(Response.json(enabled)).mockResolvedValueOnce(Response.json(issued))
    .mockResolvedValueOnce(Response.json({ ...enabled, ...invitation })).mockResolvedValueOnce(confirmed())
    .mockResolvedValueOnce(Response.json(enabled));
  vi.stubGlobal("fetch", send);
  render(<RemoteAccess />);
  const toggle = await screen.findByRole("switch", { name: "局域网访问" });
  expect(toggle).toBeDisabled();
  fireEvent.change(screen.getByRole("combobox"), { target: { value: "en1" } });
  fireEvent.click(toggle);
  fireEvent.click(await screen.findByRole("button", { name: "添加设备" }));
  expect(await screen.findByAltText("设备配对二维码")).toHaveAttribute("src", issued.qr);
  expect(screen.getByRole("link", { name: "保存二维码图片" })).toHaveAttribute("download", "ct0x-pair.png");
  click("取消邀请");
  await screen.findByRole("button", { name: "添加设备" });
  expect(screen.queryByAltText("设备配对二维码")).toBeNull();
  for (const [path, init] of send.mock.calls) {
    expect(path).toBe("/api/v1/remote");
    expect(init).toMatchObject({ mode: "same-origin", cache: "no-store", redirect: "error", headers: { "X-CT0X-Settings": "1" } });
  }
  expect(send.mock.calls.filter(([, init]) => init.method === "POST").map(([, init]) => JSON.parse(init.body)))
    .toEqual([{ action: "enable", interface: "en1" }, { action: "invite" }, { action: "cancel", invitation_id: "first" }]);
  expect(localStorage.length).toBe(0);
});

it("同名申请替换旧邀请时撤销勾选，确认只绑定当前指纹与邀请", async () => {
  const next = { ...device, id: "c".repeat(64) };
  const send = vi.fn().mockResolvedValueOnce(Response.json({ ...enabled, ...invitation, pending: device }))
    .mockResolvedValueOnce(Response.json({ ...enabled, ...invitation, invitation_id: "next", pending: next }))
    .mockResolvedValueOnce(confirmed()).mockResolvedValueOnce(Response.json({ ...enabled, devices: [next] }));
  vi.stubGlobal("fetch", send);
  render(<RemoteAccess />);
  await screen.findByText(device.id);
  expect(button("允许只读访问")).toBeDisabled();
  fireEvent.click(screen.getByRole("checkbox"));
  expect(button("允许只读访问")).toBeEnabled();
  click("刷新");
  await screen.findByText(next.id);
  expect(screen.getByRole("checkbox")).not.toBeChecked();
  expect(button("允许只读访问")).toBeDisabled();
  fireEvent.click(screen.getByRole("checkbox"));
  click("允许只读访问");
  await screen.findByRole("button", { name: "移除 随身电脑" });
  expect(JSON.parse(send.mock.calls[2][1].body)).toEqual({ action: "approve", id: next.id, invitation_id: "next" });
});

it("只有核对指纹后才能授予工作区操作权限，并区分旧只读设备", async () => {
  const send = vi.fn().mockResolvedValueOnce(Response.json({ ...enabled, ...invitation, pending: device }))
    .mockResolvedValueOnce(confirmed()).mockResolvedValueOnce(Response.json({ ...enabled, devices: [
      { ...device, workspace: true }, { id: "a".repeat(64), name: "旧设备" },
    ] }));
  vi.stubGlobal("fetch", send);
  render(<RemoteAccess />);
  expect(await screen.findByRole("button", { name: "允许操作工作区" })).toBeDisabled();
  expect(screen.getByText(/批准单次命令/)).toBeVisible();
  fireEvent.click(screen.getByRole("checkbox"));
  click("允许操作工作区");
  expect(await screen.findByText("可操作工作区")).toBeVisible();
  expect(screen.getByText("只读")).toBeVisible();
  expect(JSON.parse(send.mock.calls[1][1].body)).toEqual({ action: "approve_workspace", id: device.id, invitation_id: "first" });
});

it("允许远控需主机单独开启，随时可关闭且保留配对", async () => {
  const current = { ...enabled, devices: [{ ...device, workspace: true }], terminal_control: false };
  const send = vi.fn().mockResolvedValueOnce(Response.json(current))
    .mockResolvedValueOnce(confirmed()).mockResolvedValueOnce(Response.json({ ...current, terminal_control: true }))
    .mockResolvedValueOnce(confirmed()).mockResolvedValueOnce(Response.json(current));
  vi.stubGlobal("fetch", send);
  render(<RemoteAccess />);
  const toggle = await screen.findByRole("switch", { name: "允许远程控制终端" });
  expect(toggle).not.toBeChecked();
  fireEvent.click(toggle);
  await waitFor(() => expect(toggle).toBeChecked());
  fireEvent.click(toggle);
  await waitFor(() => expect(toggle).not.toBeChecked());
  expect(screen.getByText(device.id)).toBeVisible();
  expect(send.mock.calls.filter(([, init]) => init.method === "POST").map(([, init]) => JSON.parse(init.body))).toEqual([
    { action: "allow_terminal" }, { action: "deny_terminal" },
  ]);
});

it("拒绝申请后关闭网络仍能查看设备，只有二次确认后才移除", async () => {
  const send = vi.fn().mockResolvedValueOnce(Response.json({ ...enabled, ...invitation, pending: device }))
    .mockResolvedValueOnce(confirmed()).mockResolvedValueOnce(Response.json({ ...enabled, devices: [device] }))
    .mockResolvedValueOnce(confirmed()).mockResolvedValueOnce(Response.json({ ...idle, devices: [device] }))
    .mockResolvedValueOnce(confirmed()).mockResolvedValueOnce(Response.json(idle));
  vi.stubGlobal("fetch", send);
  render(<RemoteAccess />);
  fireEvent.click(await screen.findByRole("button", { name: "拒绝" }));
  await screen.findByText("已配对设备");
  await screen.findByRole("button", { name: "添加设备" });
  fireEvent.click(screen.getByRole("switch", { name: "局域网访问" }));
  await screen.findByRole("combobox");
  click("移除 随身电脑");
  click("取消");
  expect(send).toHaveBeenCalledTimes(5);
  click("移除 随身电脑");
  click("确认移除");
  await screen.findByText("暂无已配对设备");
  expect(send.mock.calls.filter(([, init]) => init.body).map(([, init]) => JSON.parse(init.body))).toEqual([
    { action: "reject", id: device.id, invitation_id: "first" }, { action: "disable" }, { action: "remove", id: device.id },
  ]);
});

it("到期立即清除二维码，在主机确认邀请失效后才能重扫", async () => {
  vi.useFakeTimers();
  const short = { ...invitation, expires_at: new Date(Date.now() + 500).toISOString() };
  const send = vi.fn().mockResolvedValueOnce(Response.json(enabled))
    .mockResolvedValueOnce(Response.json({ ...short, qr: "data:image/png;base64,AA==" }))
    .mockResolvedValueOnce(Response.json({ ...enabled, ...short })).mockResolvedValueOnce(Response.json(enabled));
  vi.stubGlobal("fetch", send);
  await act(async () => { render(<RemoteAccess />); });
  await act(async () => { click("添加设备"); });
  expect(screen.getByAltText("设备配对二维码")).toBeVisible();
  await act(async () => { await vi.advanceTimersByTimeAsync(510); });
  expect(screen.queryByAltText("设备配对二维码")).toBeNull();
  expect(button("添加设备")).toBeEnabled();
  expect(screen.getByText(/邀请已过期/)).toBeVisible();
});

it("刷新失败不能批准过期视图，恢复后允许拒绝并保留未确认错误", async () => {
  const state = { ...enabled, ...invitation, pending: device };
  const send = vi.fn().mockResolvedValueOnce(Response.json(state)).mockRejectedValueOnce(new TypeError())
    .mockResolvedValueOnce(Response.json(state)).mockRejectedValueOnce(new TypeError()).mockResolvedValueOnce(Response.json(enabled));
  vi.stubGlobal("fetch", send);
  render(<RemoteAccess />);
  fireEvent.click(await screen.findByRole("checkbox"));
  click("刷新");
  await waitFor(() => expect(button("允许只读访问")).toBeDisabled());
  click("刷新");
  await waitFor(() => expect(button("拒绝")).toBeEnabled());
  click("拒绝");
  await screen.findByText(/操作结果未知/);
  expect(send.mock.calls.filter(([, init]) => init.body)).toHaveLength(1);
});

it("等待网络恢复时禁止发起配对，但主机可以关闭远程访问", async () => {
  const send = vi.fn().mockResolvedValueOnce(Response.json({ ...enabled, error: "网络接口已断开" }))
    .mockResolvedValueOnce(confirmed()).mockResolvedValueOnce(Response.json(idle));
  vi.stubGlobal("fetch", send);
  render(<RemoteAccess />);
  await screen.findByText("等待恢复");
  expect(button("添加设备")).toBeDisabled();
  fireEvent.click(screen.getByRole("switch", { name: "局域网访问" }));
  await screen.findByRole("combobox");
  expect(JSON.parse(send.mock.calls[1][1].body)).toEqual({ action: "disable" });
});

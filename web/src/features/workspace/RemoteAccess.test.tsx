import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { stubDialogMethods } from "../../test/dialog";
import { RemoteAccess } from "./RemoteAccess";

stubDialogMethods();

const interfaces = [{ name: "en0", address: "192.168.0.8" }, { name: "en1", address: "10.0.0.5" }];
const device = { name: "随身电脑", id: "b".repeat(64) };
const invitation = { invitation_id: "first", expires_at: new Date(Date.now() + 120000).toISOString() };
const enabled = { enabled: true, interfaces, interface: "en1", devices: [] };
const idle = { enabled: false, interfaces, interface: "", devices: [] };
const button = (name: string) => screen.getByRole("button", { name });
const click = (name: string) => fireEvent.click(button(name));
const confirmed = () => new Response(null, { status: 204 });
const privateOnly = { ...enabled, devices: [{ ...device, workspace: true }], public: { enabled: false } };
const bootstrap = "tcp://203.0.113.10:11010";
const stun = "198.51.100.3:3478,198.51.100.4:3478";
const relay = "tcp://203.0.113.11:11010";
const direct = { ...privateOnly, terminal_control: false, public: { enabled: true, bootstrap, stun, epoch: "first" } };

const openInternet = async () => fireEvent.click(await screen.findByRole("button", { name: "管理在外访问" }));
const openPair = async () => fireEvent.click(await screen.findByRole("button", { name: "继续配对" }));
const foreground = () => act(async () => { document.dispatchEvent(new Event("visibilitychange")); });
const manage = (name: string) => {
  click("管理 随身电脑");
  fireEvent.click(screen.getByRole("menuitem", { name }));
};

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
  localStorage.clear();
});

it("自动直连只提交单独确认，显示同步地址且不开放中继，关闭后保留配对和终端权限", async () => {
  const local = { ...privateOnly, terminal_control: false };
  const address = "[2001:db8::1]:48000";
  const opened = { ...local, public: { enabled: true, direct: address, epoch: "auto" } };
  const send = vi.fn().mockResolvedValueOnce(Response.json(local))
    .mockResolvedValueOnce(confirmed()).mockResolvedValueOnce(Response.json(opened))
    .mockResolvedValueOnce(confirmed()).mockResolvedValueOnce(Response.json(local));
  vi.stubGlobal("fetch", send);
  render(<RemoteAccess />);
  await openInternet();
  fireEvent.click(await screen.findByRole("button", { name: "设置公网直连" }));
  expect(screen.getByText(/公网 IPv6/)).toHaveTextContent("允许入站连接");
  expect(screen.queryByRole("textbox")).toBeNull();
  expect(screen.getByRole("dialog")).toHaveTextContent("网络接口 · en1");
  expect(screen.getByText(/仅允许已配对设备/)).toHaveTextContent("同步直连地址");
  expect(button("开启自动直连")).toBeDisabled();
  fireEvent.click(screen.getByRole("checkbox", { name: /开放公网直连端口/ }));
  expect(send).toHaveBeenCalledTimes(1);
  click("开启自动直连");
  expect(await screen.findByText(address)).toBeVisible();
  expect(screen.getByText(/请先在局域网打开客户端/)).toHaveTextContent("地址变化后需重新同步");
  expect(screen.queryByRole("region", { name: "自管中继" })).toBeNull();
  expect(screen.queryByText("引导节点")).toBeNull();
  click("关闭公网直连");
  await screen.findByRole("button", { name: "设置公网直连" });
  expect(screen.queryByText(address)).toBeNull();
  expect(button("管理 随身电脑")).toBeEnabled();
  expect(screen.getByText("可通过局域网访问")).toBeVisible();
  expect(screen.getByRole("switch", { name: "允许远程控制终端" })).not.toBeChecked();
  expect(send.mock.calls.filter(([, init]) => init.body).map(([, init]) => JSON.parse(init.body))).toEqual([
    { action: "enable_auto", interface: "en1", acknowledge: true }, { action: "disable_public" },
  ]);
});

it("自动直连和引导节点不共用确认，失败后不重发且允许退回手动配置", async () => {
  const send = vi.fn().mockResolvedValueOnce(Response.json(privateOnly))
    .mockResolvedValueOnce(Response.json({ error: { message: "所选接口没有可用的公网 IPv6 或 IPv4 地址，请检查网络或改用引导节点" } }, { status: 409 }))
    .mockResolvedValueOnce(Response.json(privateOnly));
  vi.stubGlobal("fetch", send);
  render(<RemoteAccess />);
  await openInternet();
  fireEvent.click(await screen.findByRole("button", { name: "设置公网直连" }));
  click("改用引导节点");
  fireEvent.change(screen.getByLabelText("引导节点"), { target: { value: bootstrap } });
  fireEvent.click(screen.getByRole("checkbox", { name: /同意共享/ }));
  click("使用自动直连");
  expect(screen.getByRole("checkbox")).not.toBeChecked();
  fireEvent.click(screen.getByRole("checkbox"));
  click("改用引导节点");
  expect(screen.getByRole("checkbox")).not.toBeChecked();
  expect(button("开启公网直连")).toBeDisabled();
  click("使用自动直连");
  fireEvent.click(screen.getByRole("checkbox"));
  click("开启自动直连");
  expect(await screen.findByText(/此网络暂不支持自动直连/)).toBeVisible();
  expect(screen.getByRole("checkbox")).not.toBeChecked();
  expect(button("开启自动直连")).toBeDisabled();
  await waitFor(() => expect(button("改用引导节点")).toBeEnabled());
  click("改用引导节点");
  expect(screen.getByLabelText("引导节点")).toHaveValue(bootstrap);
  expect(send.mock.calls.map(([, init]) => init.method)).toEqual(["GET", "POST", "GET"]);
  expect(JSON.parse(send.mock.calls[1][1].body)).toEqual({ action: "enable_auto", interface: "en1", acknowledge: true });
});

it("自动直连等待恢复时不展示旧地址，刷新后只显示新地址", async () => {
  const active = { enabled: true, direct: "203.0.113.12:48000", epoch: "auto" };
  const waiting = { ...active, direct: "203.0.113.11:48000", error: "主机公网地址暂不可用" };
  const send = vi.fn().mockResolvedValueOnce(Response.json({ ...enabled, public: waiting }))
    .mockResolvedValueOnce(Response.json({ ...enabled, public: active }));
  vi.stubGlobal("fetch", send);
  render(<RemoteAccess />);
  await openInternet();
  const panel = await screen.findByRole("region", { name: "公网直连" });
  expect(panel).toHaveTextContent("等待恢复");
  expect(panel).not.toHaveTextContent(waiting.direct);
  expect(button("关闭公网直连")).toBeEnabled();
  expect(screen.queryByRole("region", { name: "自管中继" })).toBeNull();
  await foreground();
  expect(await screen.findByText(active.direct)).toBeVisible();
  await waitFor(() => expect(panel).not.toHaveTextContent("等待恢复"));
  expect(send.mock.calls.every(([, init]) => init.method === "GET")).toBe(true);
});

it("公网直连要先开启局域网，填写节点并单独确认网络信息，关闭时保留配对邀请", async () => {
  const opened = { ...enabled, ...invitation, public: { enabled: true, bootstrap, stun } };
  const issued = { ...invitation, qr: "data:image/png;base64,AA==" };
  const send = vi.fn().mockResolvedValueOnce(Response.json({ ...idle, public: privateOnly.public }))
    .mockResolvedValueOnce(Response.json(privateOnly))
    .mockResolvedValueOnce(Response.json(issued)).mockResolvedValueOnce(Response.json({ ...privateOnly, ...invitation }))
    .mockResolvedValueOnce(confirmed()).mockResolvedValueOnce(Response.json(opened))
    .mockResolvedValueOnce(confirmed()).mockResolvedValueOnce(Response.json({ ...privateOnly, ...invitation }));
  vi.stubGlobal("fetch", send);
  render(<RemoteAccess />);
  await screen.findByText("远程访问已关闭");
  expect(screen.queryByRole("button", { name: "管理在外访问" })).toBeNull();
  await foreground();
  click("添加设备");
  click("生成一次性二维码");
  await screen.findByAltText("设备配对二维码");
  click("关闭");
  await openInternet();
  click("设置公网直连");
  click("改用引导节点");
  const node = screen.getByLabelText("引导节点");
  const discovery = screen.getByLabelText("自管 STUN（可选）");
  const consent = screen.getByRole("checkbox", { name: /同意共享/ });
  expect(node).toHaveValue("");
  expect(discovery).toHaveValue("");
  expect(screen.getByText(/公网 IP、端口和连接时间/)).toBeVisible();
  expect(screen.getByText(/不会自动使用中继/)).toBeVisible();
  expect(screen.getByText(/回到局域网更新/)).toBeVisible();
  expect(consent).not.toBeChecked();
  fireEvent.change(node, { target: { value: bootstrap } });
  expect(button("开启公网直连")).toBeDisabled();
  fireEvent.click(consent);
  expect(button("开启公网直连")).toBeEnabled();
  fireEvent.change(discovery, { target: { value: stun } });
  expect(consent).not.toBeChecked();
  fireEvent.click(consent);
  click("开启公网直连");
  await screen.findByRole("button", { name: "关闭公网直连" });
  expect(screen.getByText(bootstrap)).toBeVisible();
  expect(screen.getByText(stun)).toBeVisible();
  click("关闭公网直连");
  await screen.findByRole("button", { name: "设置公网直连" });
  click("关闭");
  await openPair();
  expect(screen.getByAltText("设备配对二维码")).toBeVisible();
  expect(send.mock.calls.filter(([, init]) => init.body).map(([, init]) => JSON.parse(init.body))).toEqual([
    { action: "invite" }, { action: "enable_public", bootstrap, stun, acknowledge: true }, { action: "disable_public" },
  ]);
  expect(localStorage.length).toBe(0);
});

it("不向主机提交带凭证的节点或多余的 STUN 地址，失败后不能自动重发", async () => {
  const send = vi.fn().mockResolvedValueOnce(Response.json(privateOnly))
    .mockResolvedValueOnce(Response.json({ error: { message: "引导节点必须使用公网地址" } }, { status: 400 }))
    .mockResolvedValueOnce(Response.json(privateOnly));
  vi.stubGlobal("fetch", send);
  render(<RemoteAccess />);
  await openInternet();
  fireEvent.click(await screen.findByRole("button", { name: "设置公网直连" }));
  click("改用引导节点");
  const node = screen.getByLabelText("引导节点");
  const discovery = screen.getByLabelText("自管 STUN（可选）");
  const consent = screen.getByRole("checkbox");
  fireEvent.change(node, { target: { value: "tcp://name@203.0.113.10:11010" } });
  fireEvent.click(consent);
  expect(button("开启公网直连")).toBeDisabled();
  fireEvent.change(node, { target: { value: bootstrap } });
  fireEvent.change(discovery, { target: { value: stun + ",198.51.100.5:3478" } });
  fireEvent.click(consent);
  expect(button("开启公网直连")).toBeDisabled();
  fireEvent.change(discovery, { target: { value: "" } });
  fireEvent.click(consent);
  click("开启公网直连");
  await screen.findByText(/无法完成操作/);
  expect(consent).not.toBeChecked();
  expect(node).toHaveValue(bootstrap);
  expect(send.mock.calls.filter(([, init]) => init.body).map(([, init]) => JSON.parse(init.body))).toEqual([
    { action: "enable_public", bootstrap, stun: "", acknowledge: true },
  ]);
});

it("单独授权自管中继只提交指定节点，撤销时关闭公网，保留局域网和终端原权限", async () => {
  const allowed = { ...direct, public: { enabled: true, relay: true, bootstrap: relay, epoch: "second" } };
  const send = vi.fn().mockResolvedValueOnce(Response.json(direct))
    .mockResolvedValueOnce(confirmed()).mockResolvedValueOnce(Response.json(allowed))
    .mockResolvedValueOnce(confirmed()).mockResolvedValueOnce(Response.json({ ...privateOnly, terminal_control: false }));
  vi.stubGlobal("fetch", send);
  render(<RemoteAccess />);
  await openInternet();
  fireEvent.click(await screen.findByRole("button", { name: "设置自管中继" }));
  const node = screen.getByLabelText("自管中继地址");
  const consent = screen.getByRole("checkbox", { name: /我确认该节点由我管理/ });
  expect(node).toHaveValue("");
  expect(consent).not.toBeChecked();
  expect(screen.getByText(/停用原引导节点和 STUN/)).toBeVisible();
  expect(screen.getByText(/流量大小/)).toHaveTextContent("费用由你承担");
  expect(button("允许自管中继")).toBeDisabled();
  fireEvent.change(node, { target: { value: bootstrap } });
  expect(button("允许自管中继")).toBeDisabled();
  fireEvent.click(consent);
  expect(button("允许自管中继")).toBeEnabled();
  fireEvent.change(node, { target: { value: relay } });
  expect(consent).not.toBeChecked();
  expect(button("允许自管中继")).toBeDisabled();
  fireEvent.click(consent);
  click("允许自管中继");
  await screen.findByRole("button", { name: "撤销中继并关闭公网" });
  const panel = screen.getByRole("region", { name: "自管中继" });
  expect(panel).toHaveTextContent("已允许");
  expect(panel).toHaveTextContent(relay);
  expect(panel).toHaveTextContent("不使用第三方中继");
  expect(panel).toHaveTextContent("费用由你承担");
  expect(panel).toHaveTextContent("回到局域网更新配置");
  expect(panel).toHaveTextContent("撤销中继会关闭公网访问");
  expect(screen.queryByText(bootstrap)).toBeNull();
  expect(screen.queryByText(stun)).toBeNull();
  expect(screen.queryByRole("button", { name: "关闭公网直连" })).toBeNull();
  expect(screen.getByRole("switch", { name: "允许远程控制终端" })).not.toBeChecked();
  click("撤销中继并关闭公网");
  expect(await screen.findByRole("button", { name: "设置公网直连" })).toBeEnabled();
  expect(screen.queryByRole("region", { name: "自管中继" })).toBeNull();
  expect(screen.getByText("可通过局域网访问")).toBeVisible();
  expect(screen.getByRole("switch", { name: "允许远程控制终端" })).not.toBeChecked();
  expect(send.mock.calls.filter(([, init]) => init.body).map(([, init]) => JSON.parse(init.body))).toEqual([
    { action: "allow_relay", relay, epoch: "first", acknowledge: true },
    { action: "disable_relay", epoch: "second" },
  ]);
  expect(localStorage.length).toBe(0);
});

it("缺少配置版本时不提供中继授权，刷新失败时禁止提交，版本变化后清空原确认", async () => {
  const send = vi.fn().mockResolvedValueOnce(Response.json({ ...enabled, public: { enabled: true, bootstrap } }))
    .mockResolvedValueOnce(Response.json(direct)).mockRejectedValueOnce(new TypeError())
    .mockResolvedValueOnce(Response.json({ ...direct, public: { ...direct.public, epoch: "replacement" } }));
  vi.stubGlobal("fetch", send);
  render(<RemoteAccess />);
  await openInternet();
  await screen.findByText(bootstrap);
  expect(screen.queryByRole("button", { name: "设置自管中继" })).toBeNull();
  await foreground();
  fireEvent.click(await screen.findByRole("button", { name: "设置自管中继" }));
  fireEvent.change(screen.getByLabelText("自管中继地址"), { target: { value: relay } });
  fireEvent.click(screen.getByRole("checkbox"));
  expect(button("允许自管中继")).toBeEnabled();
  await foreground();
  await waitFor(() => expect(button("允许自管中继")).toBeDisabled());
  await foreground();
  fireEvent.click(await screen.findByRole("button", { name: "设置自管中继" }));
  expect(screen.getByLabelText("自管中继地址")).toHaveValue("");
  expect(screen.getByRole("checkbox")).not.toBeChecked();
  expect(button("允许自管中继")).toBeDisabled();
  expect(send.mock.calls.every(([, init]) => init.method === "GET")).toBe(true);
});

it("拒绝夹带凭证或多节点的中继地址，授权结果未知时只读回主机状态，不重发", async () => {
  const send = vi.fn().mockResolvedValueOnce(Response.json(direct)).mockRejectedValueOnce(new TypeError())
    .mockResolvedValueOnce(Response.json(direct));
  vi.stubGlobal("fetch", send);
  render(<RemoteAccess />);
  await openInternet();
  fireEvent.click(await screen.findByRole("button", { name: "设置自管中继" }));
  const node = screen.getByLabelText("自管中继地址");
  const consent = screen.getByRole("checkbox");
  for (const value of ["tcp://name@203.0.113.11:11010", relay + "," + bootstrap, relay + "/proxy"]) {
    fireEvent.change(node, { target: { value } });
    fireEvent.click(consent);
    expect(button("允许自管中继")).toBeDisabled();
  }
  fireEvent.change(node, { target: { value: relay } });
  fireEvent.click(consent);
  click("允许自管中继");
  expect(await screen.findByText(/操作结果未知/)).toBeVisible();
  expect(screen.getByLabelText("自管中继地址")).toHaveValue(relay);
  expect(screen.getByRole("checkbox")).not.toBeChecked();
  expect(button("允许自管中继")).toBeDisabled();
  await waitFor(() => expect(send.mock.calls.map(([, init]) => init.method)).toEqual(["GET", "POST", "GET"]));
});

it("局域网中断时显示公网故障并允许单独关闭公网", async () => {
  const send = vi.fn().mockResolvedValueOnce(Response.json({ ...enabled, error: "网络接口已断开",
    public: { enabled: true, bootstrap, error: "公网节点不可用，请检查引导节点。" } }))
    .mockResolvedValueOnce(confirmed()).mockResolvedValueOnce(Response.json(privateOnly));
  vi.stubGlobal("fetch", send);
  render(<RemoteAccess />);
  await openInternet();
  expect(screen.getByRole("region", { name: "公网直连" })).toHaveTextContent("请检查主机的网络和访问设置");
  expect(button("添加设备")).toBeDisabled();
  click("关闭公网直连");
  await screen.findByRole("button", { name: "设置公网直连" });
  expect(JSON.parse(send.mock.calls[1][1].body)).toEqual({ action: "disable_public" });
});

it("中继暂停时提示重启恢复和费用，无需开启局域网即可撤销", async () => {
  const paused = { ...idle, public: { enabled: false, restart_pending: true, relay: true, error: "无法恢复公网配置" } };
  const send = vi.fn().mockResolvedValueOnce(Response.json(paused)).mockResolvedValueOnce(confirmed())
    .mockResolvedValueOnce(Response.json({ ...idle, public: { enabled: false } }));
  vi.stubGlobal("fetch", send);
  render(<RemoteAccess />);
  await openInternet();
  const panel = await screen.findByRole("region", { name: "自管中继" });
  expect(panel).toHaveTextContent("已暂停");
  expect(panel).toHaveTextContent("下次启动时会自动尝试恢复自管中继");
  expect(panel).toHaveTextContent("费用由你承担");
  expect(panel).not.toHaveTextContent(/已允许|自管中继地址/);
  expect(screen.queryByRole("region", { name: "公网直连" })).toBeNull();
  click("撤销中继并关闭公网");
  expect(await screen.findByRole("button", { name: "设置公网直连" })).toBeDisabled();
  expect(screen.queryByRole("region", { name: "自管中继" })).toBeNull();
  expect(send.mock.calls.filter(([, init]) => init.body).map(([, init]) => JSON.parse(init.body))).toEqual([
    { action: "disable_public" },
  ]);
});

it("主机恢复失败且局域网未运行时仍可单独取消公网自动开启", async () => {
  const paused = { ...idle, error: "暂时无法读取主机身份", devices: [device],
    public: { enabled: false, restart_pending: true } };
  const send = vi.fn().mockResolvedValueOnce(Response.json(paused)).mockResolvedValueOnce(confirmed())
    .mockResolvedValueOnce(Response.json({ ...paused, public: { enabled: false } }));
  vi.stubGlobal("fetch", send);
  render(<RemoteAccess />);
  await openInternet();
  const panel = await screen.findByRole("region", { name: "公网直连" });
  expect(panel).toHaveTextContent("已暂停");
  expect(panel).not.toHaveTextContent(/已关闭|已开启/);
  expect(panel).toHaveTextContent("下次启动时会自动尝试开启");
  expect(screen.queryByRole("button", { name: "设置公网直连" })).toBeNull();
  expect(button("管理 随身电脑")).toBeEnabled();
  click("取消公网自动开启");
  expect(await screen.findByRole("button", { name: "设置公网直连" })).toBeDisabled();
  expect(screen.getByRole("region", { name: "公网直连" })).toHaveTextContent("已关闭");
  expect(screen.queryByRole("button", { name: "取消公网自动开启" })).toBeNull();
  expect(send.mock.calls.filter(([, init]) => init.body).map(([, init]) => JSON.parse(init.body))).toEqual([
    { action: "disable_public" },
  ]);
});

it("关闭公网后未能清除自动开启记录，保留重试入口和局域网设备管理", async () => {
  const paired = { ...enabled, devices: [device] };
  const send = vi.fn().mockResolvedValueOnce(Response.json({ ...paired, public: { enabled: true, bootstrap } }))
    .mockResolvedValueOnce(Response.json({ error: { message: "无法保存设置，请再次关闭公网。" } }, { status: 500 }))
    .mockResolvedValueOnce(Response.json({ ...paired, public: { enabled: false, restart_pending: true, error: "公网访问已暂停，关闭设置未保存，重启前请再次关闭" } }))
    .mockResolvedValueOnce(confirmed()).mockResolvedValueOnce(Response.json({ ...paired, public: { enabled: false } }));
  vi.stubGlobal("fetch", send);
  render(<RemoteAccess />);
  await openInternet();
  fireEvent.click(await screen.findByRole("button", { name: "关闭公网直连" }));
  expect(await screen.findByRole("button", { name: "取消公网自动开启" })).toBeEnabled();
  expect(screen.getByRole("region", { name: "公网直连" })).toHaveTextContent("已暂停");
  expect(screen.getByText(/未能保存关闭设置/)).toBeInTheDocument();
  expect(button("添加设备")).toBeEnabled();
  expect(button("管理 随身电脑")).toBeEnabled();
  click("取消公网自动开启");
  expect(await screen.findByRole("button", { name: "设置公网直连" })).toBeEnabled();
  expect(screen.getByRole("region", { name: "公网直连" })).toHaveTextContent("已关闭");
  expect(button("管理 随身电脑")).toBeEnabled();
  expect(send.mock.calls.filter(([, init]) => init.body).map(([, init]) => JSON.parse(init.body))).toEqual([
    { action: "disable_public" }, { action: "disable_public" },
  ]);
});

it("先选择网络，再开启、生成和取消一次性邀请，不把管理请求写到本机日志", async () => {
  const issued = { ...invitation, qr: "data:image/png;base64,AA==" };
  const send = vi.fn().mockResolvedValueOnce(Response.json(idle)).mockResolvedValueOnce(confirmed())
    .mockResolvedValueOnce(Response.json(enabled)).mockResolvedValueOnce(Response.json(issued))
    .mockResolvedValueOnce(Response.json({ ...enabled, ...invitation })).mockResolvedValueOnce(confirmed())
    .mockResolvedValueOnce(Response.json(enabled));
  vi.stubGlobal("fetch", send);
  render(<RemoteAccess />);
  await screen.findByText("远程访问已关闭");
  expect(screen.queryByRole("combobox")).toBeNull();
  expect(screen.queryByRole("region", { name: "访问权限" })).toBeNull();
  expect(screen.queryByText(/192.168/)).toBeNull();
  click("添加设备");
  expect(button("开启局域网访问")).toBeDisabled();
  fireEvent.change(screen.getByRole("combobox"), { target: { value: "en1" } });
  click("开启局域网访问");
  fireEvent.click(await screen.findByRole("button", { name: "生成一次性二维码" }));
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
  await openPair();
  await screen.findByText(device.id);
  expect(button("允许只读访问")).toBeDisabled();
  fireEvent.click(screen.getByRole("checkbox"));
  expect(button("允许只读访问")).toBeEnabled();
  await foreground();
  await screen.findByText(next.id);
  expect(screen.getByRole("checkbox")).not.toBeChecked();
  expect(button("允许只读访问")).toBeDisabled();
  fireEvent.click(screen.getByRole("checkbox"));
  click("允许只读访问");
  await screen.findByRole("button", { name: "管理 随身电脑" });
  expect(JSON.parse(send.mock.calls[2][1].body)).toEqual({ action: "approve", id: next.id, invitation_id: "next" });
});

it("只有核对指纹后才能授予工作区操作权限，并区分旧只读设备", async () => {
  const send = vi.fn().mockResolvedValueOnce(Response.json({ ...enabled, ...invitation, pending: device }))
    .mockResolvedValueOnce(confirmed()).mockResolvedValueOnce(Response.json({ ...enabled, devices: [
      { ...device, workspace: true }, { id: "a".repeat(64), name: "旧设备" },
    ] }));
  vi.stubGlobal("fetch", send);
  render(<RemoteAccess />);
  await openPair();
  expect(button("仅查看")).toHaveAttribute("aria-pressed", "true");
  expect(screen.queryByRole("button", { name: "允许操作工作区" })).toBeNull();
  click("允许操作");
  expect(button("允许操作工作区")).toBeDisabled();
  expect(screen.getByText(/批准单次命令/)).toBeVisible();
  fireEvent.click(screen.getByRole("checkbox"));
  click("允许操作工作区");
  expect(await screen.findByText("旧设备")).toBeVisible();
  expect(screen.getByText("允许操作")).toBeVisible();
  expect(screen.getByText("仅查看")).toBeVisible();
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
  expect(send).toHaveBeenCalledTimes(1);
  expect(screen.getByRole("dialog")).toHaveTextContent(device.name);
  click("允许控制");
  await waitFor(() => expect(toggle).toBeChecked());
  fireEvent.click(toggle);
  await waitFor(() => expect(toggle).not.toBeChecked());
  expect(button("管理 随身电脑")).toBeEnabled();
  expect(screen.queryByText(device.id)).toBeNull();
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
  await openPair();
  fireEvent.click(await screen.findByRole("button", { name: "拒绝" }));
  await screen.findByText("已配对设备");
  await screen.findByRole("button", { name: "添加设备" });
  click("关闭远程访问");
  expect(screen.getByRole("dialog")).toHaveTextContent("保留已配对的设备");
  click("确认关闭");
  await screen.findByText("远程访问已关闭");
  manage("移除设备");
  click("取消");
  expect(send).toHaveBeenCalledTimes(5);
  manage("移除设备");
  click("确认移除");
  await waitFor(() => expect(screen.queryByText(device.name)).toBeNull());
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
  click("添加设备");
  await act(async () => { click("生成一次性二维码"); });
  expect(screen.getByAltText("设备配对二维码")).toBeVisible();
  await act(async () => { await vi.advanceTimersByTimeAsync(510); });
  expect(screen.queryByAltText("设备配对二维码")).toBeNull();
  expect(button("生成一次性二维码")).toBeEnabled();
  expect(screen.getByText(/邀请已过期/)).toBeVisible();
});

it("刷新失败不能批准过期视图，恢复后允许拒绝并保留未确认错误", async () => {
  const state = { ...enabled, ...invitation, pending: device };
  const send = vi.fn().mockResolvedValueOnce(Response.json(state)).mockRejectedValueOnce(new TypeError())
    .mockResolvedValueOnce(Response.json(state)).mockRejectedValueOnce(new TypeError()).mockResolvedValueOnce(Response.json(enabled));
  vi.stubGlobal("fetch", send);
  render(<RemoteAccess />);
  await openPair();
  fireEvent.click(await screen.findByRole("checkbox"));
  await foreground();
  await waitFor(() => expect(button("允许只读访问")).toBeDisabled());
  await foreground();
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
  click("关闭远程访问");
  expect(screen.getByRole("dialog")).toHaveTextContent("保留已配对的设备");
  click("确认关闭");
  await screen.findByText("远程访问已关闭");
  expect(JSON.parse(send.mock.calls[1][1].body)).toEqual({ action: "disable" });
});

it("团队主机在批准配对前明确整个工作区的共享范围，仍需单独确认", async () => {
  const send = vi.fn(async () => Response.json({ ...enabled, ...invitation, pending: device }));
  vi.stubGlobal("fetch", send);
  const view = render(<RemoteAccess teamWorkspace={null} />);
  await openPair();
  await screen.findByText(device.id);
  expect(screen.getByText(/尚未确认工作区的共享范围/)).toBeVisible();
  expect(screen.getByRole("checkbox")).toBeDisabled();
  expect(button("拒绝")).toBeEnabled();
  expect(button("允许操作")).toBeDisabled();
  view.rerender(<RemoteAccess teamWorkspace />);
  expect(screen.getByText("这是团队专用主机")).toBeVisible();
  expect(screen.getByText(/共享整个工作区/)).toHaveTextContent("全部 Bot、频道和私聊记录");
  expect(button("允许只读访问")).toBeDisabled();
  fireEvent.click(screen.getByRole("checkbox"));
  expect(button("允许只读访问")).toBeEnabled();
  click("允许操作");
  expect(button("允许操作工作区")).toBeEnabled();
  expect(send).toHaveBeenCalledTimes(1);
});

it("断开在线设备保留配对，确认撤销后再重新选择权限，不自动发起邀请", async () => {
  const online = { ...device, connected: true, kind: "mobile", workspace: true };
  const offline = { ...online, connected: false, last_seen: "2026-10-19T01:12:00Z" };
  const send = vi.fn().mockResolvedValueOnce(Response.json({ ...enabled, devices: [online] }))
    .mockResolvedValueOnce(confirmed()).mockResolvedValueOnce(Response.json({ ...enabled, devices: [offline] }))
    .mockResolvedValueOnce(confirmed()).mockResolvedValueOnce(Response.json(enabled));
  vi.stubGlobal("fetch", send);
  render(<RemoteAccess />);
  expect(await screen.findByText(/移动设备.*已连接/)).toBeVisible();
  manage("断开连接");
  expect(screen.getByRole("dialog")).toHaveTextContent("设备可能自动重连");
  expect(send).toHaveBeenCalledTimes(1);
  click("断开连接");
  await screen.findByText(/最近连接/);
  expect(screen.getByText("允许操作")).toBeVisible();
  manage("重新配对并修改权限");
  expect(screen.getByRole("dialog")).toHaveTextContent("取消配对也不会恢复旧授权");
  expect(send).toHaveBeenCalledTimes(3);
  click("撤销并重新配对");
  await waitFor(() => expect(button("生成一次性二维码")).toBeEnabled());
  expect(screen.queryByText(device.name)).toBeNull();
  expect(send.mock.calls.filter(([, init]) => init.body).map(([, init]) => JSON.parse(init.body))).toEqual([
    { action: "disconnect", id: device.id }, { action: "remove", id: device.id },
  ]);
});

it("旧登记无设备类型时保留操作入口，拒绝访问后隐藏上次设备和邀请", async () => {
  const send = vi.fn().mockResolvedValueOnce(Response.json({ ...direct, devices: [device], ...invitation, pending: device }))
    .mockResolvedValueOnce(Response.json({ error: { message: "internal path" } }, { status: 403 }));
  vi.stubGlobal("fetch", send);
  render(<RemoteAccess />);
  await screen.findByText(device.name);
  for (const text of [device.id, bootstrap, stun, invitation.invitation_id, interfaces[1].address]) {
    expect(document.body).not.toHaveTextContent(text);
  }
  await openPair();
  expect(screen.getByText(device.id)).toBeVisible();
  await foreground();
  expect(await screen.findByText("请在主机上管理远程访问。")).toBeVisible();
  expect(document.body).not.toHaveTextContent(device.name);
  expect(document.body).not.toHaveTextContent("internal path");
  expect(screen.queryByRole("dialog")).toBeNull();
});

it("终端权限变化使待批准申请回到仅查看，需重新核对新增影响", async () => {
  const pending = { ...enabled, ...invitation, pending: device };
  const send = vi.fn().mockResolvedValueOnce(Response.json({ ...pending, terminal_control: false }))
    .mockResolvedValueOnce(Response.json({ ...pending, terminal_control: true }));
  vi.stubGlobal("fetch", send);
  render(<RemoteAccess />);
  await openPair();
  click("允许操作");
  fireEvent.click(screen.getByRole("checkbox"));
  expect(button("允许操作工作区")).toBeEnabled();
  await foreground();
  expect(button("仅查看")).toHaveAttribute("aria-pressed", "true");
  expect(screen.getByRole("checkbox")).not.toBeChecked();
  click("允许操作");
  expect(screen.getByText(/远程终端已开启/)).toBeVisible();
  expect(button("允许操作工作区")).toBeDisabled();
  expect(send.mock.calls.every(([, init]) => init.method === "GET")).toBe(true);
});

it("授权回执丢失时只读取当前申请，重新核对前不能提交，错误不暴露连接信息", async () => {
  const state = { ...enabled, ...invitation, pending: device };
  const send = vi.fn().mockResolvedValueOnce(Response.json(state))
    .mockRejectedValueOnce(new Error("internal path")).mockResolvedValueOnce(Response.json(state));
  vi.stubGlobal("fetch", send);
  render(<RemoteAccess />);
  await openPair();
  fireEvent.click(screen.getByRole("checkbox"));
  click("允许只读访问");
  await screen.findByText(/操作结果未知/);
  await waitFor(() => expect(button("拒绝")).toBeEnabled());
  expect(button("允许只读访问")).toBeDisabled();
  expect(screen.getByRole("checkbox")).not.toBeChecked();
  expect(document.body).not.toHaveTextContent("internal path");
  expect(send.mock.calls.map(([, init]) => init.method)).toEqual(["GET", "POST", "GET"]);
});

import { stubDialogMethods } from "../../test/dialog";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { accountsPath, type ProviderAccount } from "../../api/accounts";
import type { ApiRequest, RequestOptions } from "../../api/client";
import { routingPath, type MemberRouting, type RoutingPolicy } from "../../api/routing";
import type { ProviderStatus } from "../../api/types";
import { accountDriver } from "../../test/accountDriver";
import { providerStatus } from "../../test/provider";
import { Quotas } from "./QuotaMonitor";
import OperationsPanel from "../operations";

stubDialogMethods();

afterEach(() => {
  window.history.replaceState(null, "", "/");
});

const primary: ProviderAccount = {
  provider_id: "codex", id: "one", label: "工作账号", paused: false, default: true, priority: 1, login_command: "",
  auth_present: true, auth_revision: 1, revision: 3,
  assignments: [{ kind: "member", owner_id: "m", name: "小海", fixed: true, channel: "日常" }],
};
const member: MemberRouting = {
  member_id: "m", name: "小海", project: "研发", channel: "日常", provider_id: "codex", account_id: "one", model: "a",
  revision: 4, accounts: [], providers: [], auto_account: false, auto_provider: false, last_switch: "主账号周额度用尽",
};

function show(initial = member, fallback: ProviderStatus = {
  ...accountDriver("orbit", "轨道"), models: [{ id: "a", thinking_levels: ["high"] }, { id: "b" }, { id: "hidden", is_hidden: true }],
}) {
  const account = { ...primary, default: false, assignments: [] };
  let current = initial;
  const request = vi.fn(async (path: string, options?: RequestOptions) => {
    if (path === accountsPath) return [primary, { ...account, id: "two", label: "个人" }, { ...account, id: "three", label: "团队" },
      { ...account, id: "paused", label: "暂停", paused: true }, { ...account, id: "empty", label: "未登录", auth_present: false },
      { ...account, id: "other", label: "旧服务", provider_id: "pi" }, { ...account, id: "four", label: "订阅", provider_id: "orbit" },
      { ...account, id: "retired", label: "旧账号", provider_id: "local" }];
    if (path === "/api/v1/providers") return [accountDriver("codex", "Codex"), { ...accountDriver("pi", "Pi"), install: "missing" },
      { ...providerStatus, install: "installed" }, fallback];
    if (path !== routingPath) throw new Error(path);
    if (options?.method === "PUT") current = { ...current, ...options.body as RoutingPolicy, revision: current.revision + 1 };
    return { items: [{ ...member, member_id: "second", name: "小海", channel: "开发", last_switch: "" }, current] };
  });
  render(<OperationsPanel section="accounts" members={[]} revision={0} request={request as ApiRequest} />);
  return request;
}

async function change(label: string, value: string) {
  const select = await screen.findByRole("combobox", { name: label });
  fireEvent.change(select, { target: { value } });
}

async function click(name: string) {
  const button = await screen.findByRole("button", { name });
  await waitFor(() => expect(button).toBeEnabled());
  fireEvent.click(button);
}

async function openRouting() {
  await screen.findByRole("button", { name: "添加服务" });
  window.history.replaceState(null, "", "#aw?page=models&tab=routing");
  fireEvent.popState(window);
}

async function addFromMenu(buttonName: string, itemName: string) {
  await click(buttonName);
  const item = await screen.findByRole("menuitem", { name: itemName });
  fireEvent.click(item);
}

it("切换设置读取失败时允许重读，读到空名单才显示无可设置成员", async () => {
  const routing = vi.fn().mockRejectedValueOnce(new Error()).mockResolvedValue({ items: [] });
  const request = async (path: string) => {
    if (path === accountsPath) return [primary];
    if (path === "/api/v1/providers") return [accountDriver("codex", "Codex")];
    if (path === routingPath) return routing();
    throw new Error(path);
  };
  render(<OperationsPanel section="accounts" members={[]} revision={0} request={request as ApiRequest} />);
  await act(() => vi.dynamicImportSettled());
  await openRouting();
  expect(await screen.findByRole("alert")).toHaveTextContent("切换设置读取失败");
  expect(screen.queryByText("暂无可设置的本机成员。")).toBeNull();
  await click("重新读取切换设置");
  const empty = await screen.findByText("暂无可设置的本机成员。");
  expect(empty.closest('[role="status"], [role="alert"]')).toBeNull();
  expect(screen.queryByRole("button", { name: "保存切换设置" })).toBeNull();
});

it("从账号成员名单跳至自动切换弹窗并按项目分组展示成员，排除无效账号且只保存显式选中的模型", async () => {
  window.history.replaceState(null, "", "#aw?page=models");
  const request = show();
  await act(() => vi.dynamicImportSettled());
  fireEvent.click(await screen.findByText("1 位成员使用此账号"));
  await click("设置小海的自动切换");
  expect(window.location.hash).toBe("#aw?page=models&tab=routing&owner=m");
  expect(await screen.findByText(/主账号周额度用尽/)).toBeVisible();
  const memberSelect = screen.getByRole("combobox", { name: "成员" });
  expect(memberSelect).toHaveValue("m");
  const group = memberSelect.querySelector('optgroup[label="研发"]');
  expect(group).toBeInTheDocument();
  expect(within(memberSelect).getByRole("option", { name: "小海 #日常" })).toBeVisible();
  expect(screen.getByText("首选").parentElement?.querySelector(".ops-provider-icon")).toBeInTheDocument();
  const auto = screen.getByLabelText("自动切换备用账号");
  expect(auto).not.toBeChecked();
  fireEvent.click(auto);
  expect(screen.getByRole("button", { name: "保存切换设置" })).toBeDisabled();
  await addFromMenu("添加备用账号", "个人");
  await addFromMenu("添加备用账号", "团队");
  await click("上移团队");
  fireEvent.click(screen.getByLabelText("自动切换备用服务商"));
  await addFromMenu("添加备用服务商", "轨道 订阅");
  await change("备用模型", "a");
  await change("推理等级", "high");
  await change("备用模型", "b");
  expect(screen.queryByLabelText("推理等级")).toBeNull();
  await click("保存切换设置");
  await screen.findByText(/已保存自动切换设置/);
  expect(request).toHaveBeenCalledWith(routingPath, { method: "PUT", body: {
    member_id: "m", revision: 4, auto_account: true, auto_provider: true, accounts: ["three", "two"],
    providers: [{ provider_id: "orbit", account_id: "four", model: "b", thinking_level: "" }],
  } });
});

it("备用服务商按默认模型校验推理等级，保存时保留模型继承", async () => {
  const target = { provider_id: "orbit", account_id: "four", model: "", thinking_level: "medium" };
  const request = show({ ...member, auto_provider: true, providers: [target] }, {
    ...accountDriver("orbit", "轨道"), models: [{ id: "a", thinking_levels: ["medium"] }, { id: "b", is_default: true, thinking_levels: ["high"] }],
  });
  await act(() => vi.dynamicImportSettled());
  await openRouting();
  await change("成员", "m");
  expect(screen.getByRole("option", { name: "medium 不可用" })).toBeDisabled();
  expect(screen.getByRole("option", { name: "high" })).toBeEnabled();
  await change("推理等级", "high");
  await click("保存切换设置");
  await screen.findByText(/已保存自动切换设置/);
  expect(request).toHaveBeenCalledWith(routingPath, { method: "PUT", body: expect.objectContaining({
    providers: [{ ...target, thinking_level: "high" }],
  }) });
});

it("备用模型支持连接候选和手填值，修改时清空原推理等级", async () => {
  const driver = accountDriver("orbit", "轨道");
  const target = { provider_id: driver.id, account_id: "four", model: "old", thinking_level: "high" };
  const request = show({ ...member, auto_provider: true, providers: [target] }, {
    ...driver, capabilities: { ...driver.capabilities, connection_config: true },
    connection: { candidates: [{ provider: "vendor", model: "family/large" }] },
  });
  await act(() => vi.dynamicImportSettled());
  await openRouting();
  await change("成员", "m");
  const model = screen.getByLabelText<HTMLInputElement>("备用模型");
  expect(model.list?.options[0].value).toBe("vendor/family/large");
  expect(model.maxLength).toBe(513);
  expect(model).toHaveValue("old");
  fireEvent.change(model, { target: { value: "vendor/custom" } });
  expect(screen.queryByLabelText("推理等级")).toBeNull();
  await click("保存切换设置");
  await screen.findByText(/已保存自动切换设置/);
  expect(request).toHaveBeenCalledWith(routingPath, { method: "PUT", body: expect.objectContaining({
    providers: [{ ...target, model: "vendor/custom", thinking_level: "" }],
  }) });
});

it("取消不影响已保存顺序，关闭时清空对应备用账号", async () => {
  const request = show({ ...member, auto_account: true, accounts: ["two"] });
  await act(() => vi.dynamicImportSettled());
  await openRouting();
  await change("成员", "m");
  await click("移除个人");
  await click("取消");
  expect(screen.getByRole("button", { name: "移除个人" })).toBeEnabled();
  expect(request.mock.calls.some(([, o]) => o?.method === "PUT")).toBe(false);
  fireEvent.click(screen.getByLabelText("自动切换备用账号"));
  await click("保存切换设置");
  await screen.findByText(/已保存自动切换设置/);
  expect(request).toHaveBeenCalledWith(routingPath, { method: "PUT", body: {
    member_id: "m", revision: 4, auto_account: false, auto_provider: false, accounts: [], providers: [],
  } });
});

it("新的成员事件保留草稿，已改变的策略版本阻止覆盖", async () => {
  let current = member;
  const request = vi.fn(async (path: string) => path === "/api/v1/providers" ? [accountDriver("codex", "Codex")] : path === accountsPath ?
    [primary, { ...primary, id: "two", label: "个人", default: false, assignments: [] }] : { items: [current] });
  const panel = (revision: number) =>
    <OperationsPanel section="accounts" members={[]} revision={revision} request={request as ApiRequest} />;
  const app = render(panel(0));
  await act(() => vi.dynamicImportSettled());
  await openRouting();
  fireEvent.click(await screen.findByLabelText("自动切换备用账号"));
  await addFromMenu("添加备用账号", "个人");
  current = { ...current, last_switch: "已切换至个人" };
  app.rerender(panel(1));
  expect(await screen.findByText(/已切换至个人/)).toBeVisible();
  expect(screen.getByRole("button", { name: "移除个人" })).toBeVisible();
  current = { ...current, revision: 5 };
  app.rerender(panel(2));
  expect(await screen.findByRole("alert")).toHaveTextContent("设置已更新");
  expect(screen.getByRole("button", { name: "保存切换设置" })).toBeDisabled();
  await click("取消");
  expect(screen.getByLabelText("自动切换备用账号")).not.toBeChecked();
});

it.each(["stay", "accounts", "another"])("保存回执只结束本次编辑，不会覆盖等待期间的导航 %s", async destination => {
  window.history.replaceState(null, "", "#aw?page=models&tab=routing");
  let finish!: () => void;
  const request = async (path: string, options?: RequestOptions) => {
    if (path === "/api/v1/providers") return [accountDriver("codex", "Codex")];
    if (path === accountsPath) return [primary, { ...primary, id: "two", label: "个人", default: false, assignments: [] }];
    if (path !== routingPath) throw new Error(path);
    if (options?.method === "PUT") await new Promise<void>(resolve => { finish = resolve; });
    return { items: [member, { ...member, member_id: "other", name: "另一位" }] };
  };
  render(<OperationsPanel section="accounts" members={[]} revision={0} request={request as ApiRequest} />);
  await act(() => vi.dynamicImportSettled());
  fireEvent.click(await screen.findByLabelText("自动切换备用账号"));
  await addFromMenu("添加备用账号", "个人");
  await click("保存切换设置");
  if (destination === "accounts") fireEvent.click(screen.getByRole("button", { name: "关闭切换设置" }));
  if (destination === "another") {
    window.history.replaceState(null, "", "#aw?page=models&tab=routing&owner=other");
    fireEvent.popState(window);
  }
  await act(async () => finish());
  await screen.findByText(/已保存自动切换设置/);
  if (destination === "accounts") {
    expect(window.location.hash).toBe("#aw?page=models");
    expect(screen.queryByRole("dialog")).toBeNull();
  } else {
    const expected = destination === "another" ? "other" : "m";
    expect(window.location.hash).toBe("#aw?page=models&tab=routing&owner=" + expected);
    expect(screen.getByRole("combobox", { name: "成员" })).toHaveValue(expected);
  }
});

it("只有同服务的多个有效订阅才可设置切换，按量账号不进入新的备选列表，跨服务例外保留", async () => {
  const driver = accountDriver("codex", "Codex");
  const providers = [{ ...driver, capabilities: { ...driver.capabilities, quota: true, subscription_models: true } }];
  const accounts = [primary, { ...primary, id: "two", label: "第二订阅" }, { ...primary, id: "cash", label: "按量付费" }];
  const request = vi.fn(async (path: string) => path === accountsPath ? accounts : path === "/api/v1/providers" ? providers :
    { items: [member, { ...member, member_id: "special", name: "例外", auto_provider: true }] });
  const panel = (stale: boolean) => <Quotas.Provider value={{ reload: vi.fn(), data: {
    monitoring: true, threshold: 80, alerts: [], items: accounts.map((account, i) => ({
      provider_id: "codex", account_id: account.id, auth_revision: account.auth_revision, default: i === 0,
      paused: false, stale: stale && i === 1, status: "ok", windows: i === 2 ? [] : [{ key: "five_hour", used_percent: 12, minutes: 300 }],
    })),
  } }}>
    <OperationsPanel section="providers" revision={0} members={[]} request={request as ApiRequest} />
  </Quotas.Provider>;
  const app = render(panel(true));
  await screen.findByRole("article", { name: "第二订阅" });
  expect(screen.queryByText("按成员设置自动切换")).toBeNull();
  app.rerender(panel(false));
  await click("按成员设置自动切换");
  await change("成员", "special");
  expect(await screen.findByText(/已有设置保持不变/)).toBeVisible();
  expect(screen.queryByRole("button", { name: "保存切换设置" })).toBeNull();
  await change("成员", "m");
  fireEvent.click(screen.getByLabelText("自动切换备用账号"));
  await click("添加备用账号");
  expect(await screen.findByRole("menuitem", { name: "第二订阅" })).toBeVisible();
  expect(screen.queryByRole("menuitem", { name: "按量付费" })).toBeNull();
  expect(screen.queryByLabelText("自动切换备用服务商")).toBeNull();
  expect(request.mock.calls.map(([path]) => path)).toEqual([accountsPath, "/api/v1/providers", routingPath]);
});

import { stubDialogMethods } from "../../test/dialog";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { pendingWrites, request, type ApiRequest } from "../../api/client";
import type { ConnectionModel, ProviderStatus } from "../../api/types";
import { providerStatus } from "../../test/provider";
import { Journal } from "../workspace/Journal";
import OperationsPanel from ".";

stubDialogMethods();

const configuration = "/api/v1/providers/orbit/configuration";

const standard = { provider: "local", model: "default/item", local_http: true };
const remote = { provider: "deepseek", model: "one/two/three" };
const status: ProviderStatus = {
  ...providerStatus, id: "orbit", display_name: "Orbit", install: "installed", account: "logged_in",
  path: "/local/orbit", version: "1", transport: "rpc", mcp_tool_route: true,
  capabilities: { ...providerStatus.capabilities, connection_config: true, mcp_tool_route: true },
  evidence: "", checked_at: "2026-12-02T00:00:00Z", connection: { candidates: [standard, remote], default_model: standard },
};

const button = (name: string) => screen.getByRole("button", { name });
const save = () => button("检测并连接");
const reset = () => button("恢复自动选择");
const pick = () => screen.getByRole("combobox", { name: "模型选择" });
const input = (name: string) => screen.getByLabelText(name);
const change = (control: HTMLElement, value: string) => fireEvent.change(control, { target: { value } });

async function setup(initial: ProviderStatus, send: (choice: Partial<ConnectionModel>) => Promise<unknown>) {
  const read = async (path: string, options?: Parameters<ApiRequest>[1]) => {
    if (path === "/api/v1/me/accounts") return [];
    if (path === "/api/v1/providers") return [initial];
    if (path === configuration && options?.method === "POST") return send(options.body as Partial<ConnectionModel>);
    if (path === "/api/v1/providers/candidates" || path === "/api/v1/providers/discovered") return [];
    throw new Error(path);
  };
  render(<OperationsPanel section="providers" revision={0} members={[]} request={read as ApiRequest} />);
  fireEvent.click(await screen.findByRole("button", { name: "添加服务" }));
  fireEvent.click(await screen.findByRole("button", { name: /^Orbit/ }));
}

afterEach(() => { vi.unstubAllGlobals(); localStorage.clear(); window.history.replaceState(null, "", "/"); });

it("自动继承、直接选用和手填只说明保存动作，手填草稿随详情返回", async () => {
  const send = vi.fn().mockRejectedValue(new Error("暂时无法连接"));
  await setup(status, send);
  expect(save()).toHaveAccessibleDescription("重检默认模型");
  expect(screen.queryByText("未保存")).toBeNull();
  change(pick(), "local/default/item");
  expect(save()).toHaveAccessibleDescription("保存指定模型");
  change(pick(), "manual");
  expect(input("厂商")).toBeRequired();
  expect(input("模型 ID")).toBeRequired();
  change(input("厂商"), " manual ");
  change(input("模型 ID"), "   ");
  expect(save()).toBeDisabled();
  change(input("模型 ID"), " group/one ");
  expect(save()).toHaveAccessibleDescription("保存指定模型");
  change(pick(), "deepseek/one/two/three");
  expect(screen.queryByText(/HTTP 会明文/)).toBeNull();
  fireEvent.click(button("返回服务商"));
  fireEvent.click(await screen.findByRole("button", { name: /^Orbit/ }));
  expect(pick()).toHaveValue("deepseek/one/two/three");
  expect(screen.getByText("未保存")).toBeVisible();
  change(pick(), "manual");
  expect(input("模型 ID")).toHaveValue(" group/one ");
  expect(send).not.toHaveBeenCalled();
  fireEvent.click(save());
  await screen.findByRole("alert");
  expect(send).toHaveBeenCalledExactlyOnceWith({ provider: "manual", model: "group/one" });
  expect(input("厂商")).toHaveValue(" manual ");
  expect(input("模型 ID")).toHaveValue(" group/one ");
  expect(screen.getByText("未保存")).toBeVisible();
});

it.each([
  ["missing", "尚未安装程序，运行前请先安装。"], ["incompatible", "当前版本不兼容，请更换为兼容版本。"],
] as const)("指定值失配时保留手填，安装状态为 %s 也可修改或立即恢复自动", async (install, hint) => {
  const send = vi.fn().mockResolvedValue({ provider: "", model: "" });
  await setup({ ...status, install, connection: { ...status.connection, selected_model: { provider: "other", model: "a/b" } } }, send);
  expect(pick()).toHaveValue("manual");
  expect(input("厂商")).toHaveValue("other");
  expect(input("模型 ID")).toHaveValue("a/b");
  for (const field of [pick(), input("厂商"), input("模型 ID"), button("保存配置")]) expect(field).toBeEnabled();
  expect(screen.getByText(hint, { exact: false })).toBeVisible();
  expect(reset()).toHaveAccessibleDescription("立即生效，清除指定模型");
  fireEvent.click(reset());
  expect(await screen.findByText("已恢复 Orbit 自动选择。")).toBeVisible();
  expect(send).toHaveBeenCalledExactlyOnceWith({});
});

it("切换自动不立即清除，提交时锁定两个动作并核对回执", async () => {
  let release!: () => void;
  const send = vi.fn(() => new Promise(resolve => { release = () => resolve({ provider: "", model: "" }); }));
  await setup({ ...status, connection: { ...status.connection, selected_model: remote } }, send);
  change(pick(), "");
  expect(send).not.toHaveBeenCalled();
  expect(save()).toHaveAccessibleDescription("清除指定模型，恢复自动");
  fireEvent.click(save());
  expect(pick()).toBeDisabled();
  expect(save()).toBeDisabled();
  expect(reset()).toBeDisabled();
  fireEvent.click(reset());
  expect(send).toHaveBeenCalledExactlyOnceWith({});
  await act(async () => release());
  expect(await screen.findByText("已恢复 Orbit 自动选择。")).toBeVisible();
});

it.each([true, false])("原键重试须收到原厂商和完整模型的回执，自动=%s", async automatic => {
  const body = automatic ? {} : remote;
  const write = { path: configuration, method: "POST" as const, body, key: "orbit-model" };
  const model = automatic ? { provider: "", model: "" } : remote;
  const replies = [{}, { ...model, provider: "other" }, { ...model, model: "one/two" }, model];
  const fetcher = vi.fn(async (_url: string, _init: RequestInit) => Response.json(replies.shift()));
  vi.stubGlobal("fetch", fetcher);
  for (let i = 0; i < 3; i++) {
    await expect(request(configuration, write)).rejects.toThrow(/连接配置回执/);
    expect(pendingWrites()).toEqual([write]);
  }
  const retry = vi.fn();
  render(<Journal onRetry={retry} />);
  expect(screen.getByRole("article", { name: automatic ? "工作区 连接配置 使用默认模型" : "工作区 连接配置 保存模型选择" })).toBeVisible();
  expect(screen.getByText(automatic ? /重试将清除指定模型/ : "deepseek/one/two/three")).toBeVisible();
  fireEvent.click(button("重试原请求"));
  await waitFor(() => expect(retry).toHaveBeenCalledExactlyOnceWith(write, model));
  expect(pendingWrites()).toEqual([]);
  expect(fetcher).toHaveBeenCalledTimes(4);
  for (const [url, init] of fetcher.mock.calls) {
    expect(url).toBe(configuration);
    expect(new Headers(init.headers).get("Idempotency-Key")).toBe(write.key);
    expect(JSON.parse(String(init.body))).toEqual(body);
  }
});

it("未检测的驱动可以先保存连接配置，未声明能力的驱动不显示表单", async () => {
  const other = { ...status, id: "other", display_name: "Other", capabilities: providerStatus.capabilities };
  const read = vi.fn(async (path: string, options?: Parameters<ApiRequest>[1]) => {
    if (path === "/api/v1/providers") return [{ ...status, install: "unchecked", connection: undefined }, other];
    if (path === "/api/v1/providers/candidates") return [{ id: "orbit", name: "Orbit", candidates: [] }];
    if (path === configuration) return { provider: "", model: "", ...options?.body as Partial<ConnectionModel> };
    return [];
  });
  render(<OperationsPanel section="providers" revision={0} members={[]} request={read as ApiRequest} />);
  fireEvent.click(await screen.findByRole("button", { name: "添加服务" }));
  fireEvent.click(await screen.findByRole("button", { name: /^Other/ }));
  expect(screen.queryByLabelText("模型选择")).toBeNull();
  expect(screen.queryByRole("button", { name: /检测并连接/ })).toBeNull();
  fireEvent.click(button("返回服务商"));
  fireEvent.click(button("Orbit 待检测"));
  expect(screen.queryByRole("button", { name: "指定运行程序" })).toBeNull();
  expect(save()).toHaveAccessibleDescription("重检默认模型");
  fireEvent.click(save());
  expect(await screen.findByText("已请求重新检测 Orbit 默认模型。")).toBeVisible();
  expect(read).toHaveBeenCalledWith(configuration, { method: "POST", body: {} });
  change(input("厂商"), remote.provider);
  expect(save()).toBeDisabled();
  change(input("模型 ID"), remote.model);
  fireEvent.click(save());
  expect(await screen.findByText("已保存 Orbit 模型选择。")).toBeVisible();
  expect(read).toHaveBeenCalledWith(configuration, { method: "POST", body: remote });
});

it("切换驱动时分别保留手填草稿和候选，迟到的回执仅清除原驱动的草稿", async () => {
  const other = { ...status, id: "lunar", display_name: "Lunar" };
  let release!: () => void;
  const read = vi.fn(async (path: string, options?: Parameters<ApiRequest>[1]) => {
    if (path === "/api/v1/providers") return [status, other];
    if (path === "/api/v1/providers/lunar/configuration") {
      return new Promise(resolve => { release = () => resolve(options?.body); });
    }
    if (path === configuration) return options?.body;
    return [];
  });
  render(<OperationsPanel section="providers" revision={0} members={[]} request={read as ApiRequest} />);
  fireEvent.click(await screen.findByRole("button", { name: "添加服务" }));
  fireEvent.click(await screen.findByRole("button", { name: /^Orbit/ }));
  change(pick(), "manual");
  change(input("厂商"), "private");
  change(input("模型 ID"), "deep/family/item");
  fireEvent.click(button("返回服务商"));
  fireEvent.click(screen.getByRole("button", { name: /^Lunar/ }));
  const otherPick = () => screen.getByLabelText("模型选择");
  expect(otherPick()).toHaveValue("");
  expect(screen.queryByText("未保存")).toBeNull();
  change(otherPick(), "deepseek/one/two/three");
  fireEvent.click(button("返回服务商"));
  fireEvent.click(screen.getByRole("button", { name: /^Orbit/ }));
  expect(input("模型 ID")).toHaveValue("deep/family/item");
  fireEvent.click(button("返回服务商"));
  fireEvent.click(screen.getByRole("button", { name: /^Lunar/ }));
  expect(otherPick()).toHaveValue("deepseek/one/two/three");
  fireEvent.click(save());
  expect(read).toHaveBeenCalledWith("/api/v1/providers/lunar/configuration", { method: "POST", body: remote });
  fireEvent.click(button("返回服务商"));
  fireEvent.click(screen.getByRole("button", { name: /^Orbit/ }));
  expect(input("模型 ID")).toBeEnabled();
  change(input("模型 ID"), "deep/family/revised");
  expect(save()).toBeDisabled();
  await act(async () => release());
  expect(screen.queryByText(/已保存 Lunar/)).toBeNull();
  expect(input("厂商")).toHaveValue("private");
  expect(input("模型 ID")).toHaveValue("deep/family/revised");
  expect(screen.getByText("未保存")).toBeVisible();
  fireEvent.click(save());
  expect(await screen.findByText("已保存 Orbit 模型选择。")).toBeVisible();
  expect(read).toHaveBeenCalledWith(configuration, { method: "POST", body: { provider: "private", model: "deep/family/revised" } });
  fireEvent.click(button("返回服务商"));
  fireEvent.click(screen.getByRole("button", { name: /^Lunar/ }));
  expect(otherPick()).toHaveValue("");
  expect(screen.queryByText("未保存")).toBeNull();
  expect(screen.queryByText(/已保存 Orbit/)).toBeNull();
});

import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { pendingWrites, request, type ApiRequest } from "../../api/client";
import type { PiModel, ProviderStatus } from "../../api/types";
import { providerStatus } from "../../test/provider";
import { Journal } from "../workspace/Journal";
import OperationsPanel from ".";
import { piPath } from "./PiConnection";

const standard = { provider: "local", model: "default/item", local_http: true };
const remote = { provider: "vendor", model: "one/two/three" };
const status: ProviderStatus = {
  ...providerStatus, id: "pi", display_name: "Pi", install: "installed", account: "logged_in",
  path: "/local/pi", version: "1", transport: "rpc", mcp_tool_route: true,
  capabilities: { ...providerStatus.capabilities, connection_config: true, mcp_tool_route: true },
  evidence: "", checked_at: "2026-12-02T00:00:00Z", pi_models: [standard, remote], pi_default_model: standard,
};

const button = (name: string) => screen.getByRole("button", { name });
const save = () => button("检测并连接 Pi");
const reset = () => button("恢复自动选择");
const pick = () => screen.getByRole("combobox", { name: "Pi 模型选择" });
const input = (name: string) => screen.getByLabelText(name);
const change = (control: HTMLElement, value: string) => fireEvent.change(control, { target: { value } });

async function setup(initial: ProviderStatus, send: (choice: Partial<PiModel>) => Promise<unknown>) {
  const read = async (path: string, options?: Parameters<ApiRequest>[1]) => {
    if (path === "/api/v1/providers") return [initial];
    if (path === piPath && options?.method === "POST") return send(options.body as Partial<PiModel>);
    if (path === "/api/v1/providers/candidates" || path === "/api/v1/providers/discovered") return [];
    throw new Error(path);
  };
  render(<OperationsPanel section="providers" revision={0} members={[]} request={read as ApiRequest} />);
  fireEvent.click(await screen.findByRole("button", { name: /^Pi / }));
  await screen.findByRole("button", { name: "检测并连接 Pi" });
}

afterEach(() => { vi.unstubAllGlobals(); localStorage.clear(); });

it("自动继承、直接选用和手填分别说明 HTTP 风险，手填草稿随详情返回", async () => {
  const send = vi.fn().mockRejectedValue(new Error("暂时无法连接"));
  await setup(status, send);
  expect(save()).toHaveAccessibleDescription(/重检默认模型.*默认模型使用本地 HTTP/);
  expect(screen.queryByText("未提交")).toBeNull();
  change(pick(), "local/default/item");
  expect(save()).toHaveAccessibleDescription(/保存指定模型.*所选模型使用本地 HTTP/);
  change(pick(), "manual");
  expect(input("Pi 厂商")).toBeRequired();
  expect(input("Pi 模型 ID")).toBeRequired();
  change(input("Pi 厂商"), " manual ");
  change(input("Pi 模型 ID"), "   ");
  expect(save()).toBeDisabled();
  change(input("Pi 模型 ID"), " group/one ");
  expect(save()).toHaveAccessibleDescription(/部分候选使用本地 HTTP/);
  change(pick(), "vendor/one/two/three");
  expect(screen.queryByText(/HTTP 会明文/)).toBeNull();
  fireEvent.click(button("返回服务商列表"));
  fireEvent.click(await screen.findByRole("button", { name: /^Pi / }));
  expect(pick()).toHaveValue("vendor/one/two/three");
  expect(screen.getByText("未提交")).toBeVisible();
  change(pick(), "manual");
  expect(input("Pi 模型 ID")).toHaveValue(" group/one ");
  expect(send).not.toHaveBeenCalled();
  fireEvent.click(save());
  await screen.findByRole("alert");
  expect(send).toHaveBeenCalledExactlyOnceWith({ provider: "manual", model: "group/one" });
  expect(input("Pi 厂商")).toHaveValue(" manual ");
  expect(input("Pi 模型 ID")).toHaveValue(" group/one ");
  expect(screen.getByText("未提交")).toBeVisible();
});

it("指定值失配时保留手填，未安装时只允许立即恢复自动", async () => {
  const send = vi.fn().mockResolvedValue({ provider: "", model: "" });
  await setup({ ...status, install: "missing", pi_model: { provider: "other", model: "a/b" } }, send);
  expect(pick()).toHaveValue("manual");
  expect(input("Pi 厂商")).toHaveValue("other");
  expect(input("Pi 模型 ID")).toHaveValue("a/b");
  for (const field of [pick(), input("Pi 厂商"), input("Pi 模型 ID"), save()]) expect(field).toBeDisabled();
  expect(reset()).toHaveAccessibleDescription(/立即提交.*清除指定模型/);
  fireEvent.click(reset());
  expect(await screen.findByText("已恢复 Pi 自动选择。")).toBeVisible();
  expect(send).toHaveBeenCalledExactlyOnceWith({});
});

it("切换自动不立即清除，提交时锁定两个动作并核对回执", async () => {
  let release!: () => void;
  const send = vi.fn(() => new Promise(resolve => { release = () => resolve({ provider: "", model: "" }); }));
  await setup({ ...status, pi_model: remote }, send);
  change(pick(), "");
  expect(send).not.toHaveBeenCalled();
  expect(save()).toHaveAccessibleDescription(/清除指定模型，恢复自动/);
  fireEvent.click(save());
  expect(pick()).toBeDisabled();
  expect(save()).toBeDisabled();
  expect(reset()).toBeDisabled();
  fireEvent.click(reset());
  expect(send).toHaveBeenCalledExactlyOnceWith({});
  await act(async () => release());
  expect(await screen.findByText("已恢复 Pi 自动选择。")).toBeVisible();
});

it.each([true, false])("原键重试须收到原厂商和完整模型的回执，自动=%s", async automatic => {
  const body = automatic ? {} : remote;
  const write = { path: piPath, method: "POST" as const, body, key: "pi-model" };
  const model = automatic ? { provider: "", model: "" } : remote;
  const replies = [{}, { ...model, provider: "other" }, { ...model, model: "one/two" }, model];
  const fetcher = vi.fn(async (_url: string, _init: RequestInit) => Response.json(replies.shift()));
  vi.stubGlobal("fetch", fetcher);
  for (let i = 0; i < 3; i++) {
    await expect(request(piPath, write)).rejects.toThrow(/Pi 回执/);
    expect(pendingWrites()).toEqual([write]);
  }
  const retry = vi.fn();
  render(<Journal onRetry={retry} />);
  expect(screen.getByText(automatic ? /重试将清除指定模型/ : "vendor/one/two/three")).toBeVisible();
  fireEvent.click(button("重试原请求"));
  await waitFor(() => expect(retry).toHaveBeenCalledExactlyOnceWith(write, model));
  expect(pendingWrites()).toEqual([]);
  expect(fetcher).toHaveBeenCalledTimes(4);
  for (const [url, init] of fetcher.mock.calls) {
    expect(url).toBe(piPath);
    expect(new Headers(init.headers).get("Idempotency-Key")).toBe(write.key);
    expect(JSON.parse(String(init.body))).toEqual(body);
  }
});

import { act, fireEvent, render, screen, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { pendingWrites, request } from "../../api/client";
import type { ProviderInstallations } from "../../api/types";
import { stubDialogMethods } from "../../test/dialog";
import { Journal } from "../workspace/Journal";
import OperationsPanel from ".";
import type { ApiRequest } from "./shared";

stubDialogMethods();

afterEach(() => { vi.unstubAllGlobals(); localStorage.clear(); window.history.replaceState(null, "", "/"); });

const id = "local/agent";
const selection = "/api/v1/providers/local%2Fagent/selection";
const left = { path: "/opt/program", version: "1.2" };
const right = { ...left, version: "2" };
const alternative = { path: "/opt/alternative", version: "2.4" };
const item: ProviderInstallations = {
  id, name: "本机", choice: left, candidates: [
    { ...left, install: "installed" }, { ...right, install: "installed" },
    { ...alternative, install: "installed" },
    { path: "/bin/old", version: "3", install: "missing" },
  ],
};

async function setup() {
  const writes = vi.fn(async (url: string, init?: Parameters<ApiRequest>[1]) => [url, init]);
  let group = item;
  const load = async (url: string, init?: Parameters<ApiRequest>[1]) => {
    if (url.endsWith("/candidates")) return [group];
    if (init?.method === "POST") return writes(url, init);
    return [];
  };
  const page = (revision: number) => <OperationsPanel section="providers" revision={revision} members={[]} request={load as ApiRequest} />;
  const { rerender } = render(page(1));
  expect(await screen.findByRole("heading", { name: "模型与账号" })).toBeVisible();
  expect(screen.queryByRole("tab")).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "添加服务" }));
  const dialog = within(screen.getByRole("dialog", { name: "添加服务" }));
  const open = async () => fireEvent.click(await dialog.findByRole("button", { name: /^本机/ }));
  await open();
  expect(dialog.queryByRole("combobox")).toBeNull();
  expect(dialog.queryByText(/诊断详情|候选|1\.2|2\.4|\/opt\/|\/bin\/|local\/agent/)).toBeNull();
  fireEvent.click(dialog.getByRole("button", { name: "更改运行程序" }));
  expect(input()).toHaveValue("");
  return { writes, open, set(next: ProviderInstallations) { group = next; rerender(page(2)); } };
}

const input = () => screen.getByRole("textbox", { name: "运行程序路径" });
const save = () => screen.getByRole("button", { name: "保存运行程序" });
const typePath = (value: string) => fireEvent.change(input(), { target: { value } });

it("同一路径存在多个版本时不猜测，明确指定的程序在返回列表和提交被拒后保留", async () => {
  const { writes, open } = await setup();
  writes.mockRejectedValueOnce({ status: 403, problem: { message: "不能修改此版本" } });
  expect(save()).toBeDisabled();
  for (const value of [left.path, "/bin/old"]) {
    typePath(value);
    expect(input()).toHaveAttribute("aria-invalid", "true");
    expect(save()).toBeDisabled();
    await act(async () => { fireEvent.submit(save().closest("form")!); });
  }
  typePath(alternative.path);
  expect(save()).toBeEnabled();
  fireEvent.click(screen.getByRole("button", { name: "返回服务商" }));
  await open();
  expect(input()).toHaveValue(alternative.path);
  expect(writes).not.toHaveBeenCalled();
  fireEvent.click(save());
  expect(await screen.findByRole("alert")).toHaveTextContent("不能修改此版本");
  expect(writes).toHaveBeenCalledWith(selection, { method: "POST", body: alternative });
  expect(input()).toHaveValue(alternative.path);
  expect(save()).toBeEnabled();
  typePath(left.path);
  expect(screen.queryByText("不能修改此版本")).toBeNull();
  expect(save()).toBeDisabled();
  expect(writes).toHaveBeenCalledOnce();
});

it.each(["changed", "duplicate", "missing"])("候选变化时保留用户输入，不使用过期或歧义版本提交 %s", async change => {
  const { set, writes } = await setup();
  typePath(alternative.path);
  expect(save()).toBeEnabled();
  const replacement = { ...alternative, version: "3.0", install: "installed" as const };
  set({ ...item, candidates: [
    { ...left, install: "installed" },
    ...(change === "duplicate" ? [{ ...alternative, install: "installed" as const }] : []),
    ...(change === "missing" ? [] : [replacement]),
  ] });
  expect(await screen.findByRole("alert")).toHaveTextContent("无法确认此程序，请检查路径或重新检测服务。");
  expect(input()).toHaveValue(alternative.path);
  expect(screen.queryByText(/2\.4|3\.0|\/opt\/alternative/)).toBeNull();
  expect(save()).toBeDisabled();
  await act(async () => { fireEvent.submit(save().closest("form")!); });
  expect(writes).not.toHaveBeenCalled();
});

it.each([right, { path: "" }])("版本或恢复默认回执必须与原请求一致 %j", async choice => {
  const write = { method: "POST" as const, path: selection, key: "original", body: choice };
  const send = vi.fn().mockResolvedValueOnce(Response.json({})).mockResolvedValueOnce(Response.json({ ...choice, path: "/other" }))
    .mockResolvedValueOnce(Response.json({ ...choice, version: "different" })).mockResolvedValueOnce(Response.json(choice));
  vi.stubGlobal("fetch", send);
  for (let i = 0; i < 3; i++) {
    await expect(request(selection, write)).rejects.toThrow(/版本或路径不符/);
    expect(pendingWrites()).toEqual([write]);
  }
  const onRetry = vi.fn();
  render(<Journal onRetry={onRetry} />);
  expect(screen.getByRole("article")).toHaveAccessibleName(/程序选择/);
  expect(screen.getByRole("article")).not.toHaveTextContent(/local\/agent|\/other/);
  expect(screen.getByRole("article")).toHaveTextContent(choice.path ? "按原设置选择本机程序" : "清除指定路径");
  if (choice.path) expect(screen.getByRole("article")).not.toHaveTextContent(choice.path);
  fireEvent.click(screen.getByRole("button", { name: "重试原请求" }));
  await screen.findByText("已收到程序选择请求的回执。");
  expect(onRetry).toHaveBeenCalledWith(write, choice);
  expect(pendingWrites()).toEqual([]);
  for (const [url, options] of send.mock.calls) {
    expect(url).toBe(selection);
    expect(new Headers(options.headers).get("Idempotency-Key")).toBe(write.key);
    expect(JSON.parse(options.body)).toEqual(choice);
  }
});

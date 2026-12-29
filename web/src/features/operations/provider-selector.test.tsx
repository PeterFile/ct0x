import { act, fireEvent, render, screen, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { pendingWrites, request } from "../../api/client";
import type { ProviderInstallations } from "../../api/types";
import { Journal } from "../workspace/Journal";
import OperationsPanel from ".";
import type { ApiRequest } from "./shared";

afterEach(() => { vi.unstubAllGlobals(); localStorage.clear(); window.history.replaceState(null, "", "/"); });

const id = "local/agent";
const selection = "/api/v1/providers/local%2Fagent/selection";
const left = { path: "/opt/program", version: "1.2" };
const right = { ...left, version: "2" };
const item: ProviderInstallations = {
  id, name: "本机", choice: left, candidates: [
    { ...left, install: "installed" }, { ...right, install: "installed" },
    { path: "/bin/old", version: "3", install: "missing" },
  ],
};

function setup() {
  const writes = vi.fn(async (url: string, init?: Parameters<ApiRequest>[1]) => [url, init]);
  let group = item;
  const load = async (url: string, init?: Parameters<ApiRequest>[1]) => {
    if (url.endsWith("/candidates")) return [group];
    if (init?.method === "POST") return writes(url, init);
    return [];
  };
  const page = (revision: number) => <OperationsPanel section="providers" revision={revision} members={[]} request={load as ApiRequest} />;
  const { rerender } = render(page(1));
  return { writes, set(next: ProviderInstallations) { group = next; rerender(page(2)); } };
}

const select = () => screen.getByRole("combobox", { name: "版本与路径" });
const save = () => screen.getByRole("button", { name: "保存版本" });

it("相同路径按版本选择，返回列表后草稿仍对应原程序，提交被拒绝时保留原值", async () => {
  const { writes } = setup();
  writes.mockRejectedValueOnce({ status: 403, problem: { message: "不能修改此版本" } });
  const open = async () => fireEvent.click(await screen.findByRole("button", { name: /^本机/ }));
  await open();
  expect(select()).toHaveDisplayValue("1.2");
  expect(within(select()).getByRole("option", { name: "1.2" })).toHaveAccessibleDescription("/opt/program");
  expect(save()).toBeDisabled();
  expect(screen.getByRole("option", { name: /未找到/ })).toBeDisabled();
  const choice = within(select()).getByRole("option", { name: "2" }) as HTMLOptionElement;
  fireEvent.change(select(), { target: { value: choice.value } });
  expect(screen.getByText("待保存")).toBeVisible();
  fireEvent.click(screen.getByText("返回服务商"));
  await open();
  expect(select()).toHaveDisplayValue("2");
  expect(writes).not.toHaveBeenCalled();
  fireEvent.click(save());
  expect(await screen.findByRole("alert")).toHaveTextContent("不能修改此版本");
  expect(writes).toHaveBeenCalledWith(selection, { method: "POST", body: right });
  expect(select()).toHaveDisplayValue("2");
  expect(save()).toBeEnabled();
  fireEvent.change(select(), { target: { value: (within(select()).getByRole("option", { name: "1.2" }) as HTMLOptionElement).value } });
  expect(screen.queryByRole("alert")).toBeNull();
  expect(save()).toBeDisabled();
  expect(writes).toHaveBeenCalledTimes(1);
});

it("候选中途换版不冒用新版本，失效的待选路径仍可核对", async () => {
  const { set, writes } = setup();
  fireEvent.click(await screen.findByRole("button", { name: /^本机/ }));
  const choice = screen.getByRole("option", { name: "2" }) as HTMLOptionElement;
  fireEvent.change(select(), { target: { value: choice.value } });
  set({ ...item, candidates: [{ ...right, version: "3", install: "installed" }] });
  await screen.findByRole("option", { name: "3" });
  expect(select()).toHaveDisplayValue("待保存的版本已不可用");
  expect(screen.getByText("2 /opt/program", { selector: "code" })).toBeVisible();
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
  expect(screen.getByRole("article")).toHaveAccessibleName(/local\/agent.*程序选择/);
  expect(screen.getByRole("article")).toHaveTextContent(choice.path || "清除指定路径");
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

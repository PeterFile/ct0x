import { afterEach, beforeEach, expect, it, vi } from "vitest";

beforeEach(() => {
  vi.resetModules();
  document.head.insertAdjacentHTML("beforeend", '<meta name="ct0x-client" content="1">');
  vi.stubGlobal("fetch", vi.fn().mockResolvedValueOnce(Response.json({})));
});

afterEach(() => {
  document.querySelector('meta[name="ct0x-client"]')?.remove();
  vi.unstubAllGlobals();
});

it("切换主机前等待最后一笔写入确认", async () => {
  const { restoreClientState, writeLocal, flushClientState } = await import("./clientState");
  await restoreClientState();
  let acknowledge!: (response: Response) => void;
  const receipt = new Promise<Response>(resolve => { acknowledge = resolve; });
  vi.mocked(fetch).mockResolvedValueOnce(new Response(null, { status: 204 })).mockReturnValueOnce(receipt);
  const draft = writeLocal("aw:v1:draft:chat", { content: "草稿" });
  let ready = false;
  const switching = flushClientState().then(() => { ready = true; });
  writeLocal("aw:v1:writes", [{ key: "pending" }]);
  await draft;
  await Promise.resolve();
  expect(ready).toBe(false);
  acknowledge(new Response(null, { status: 204 }));
  await switching;
  expect(ready).toBe(true);
  expect(fetch).toHaveBeenCalledTimes(3);
});

it("客户端记录未得到确认时不能切换主机", async () => {
  const { restoreClientState, writeLocal, flushClientState } = await import("./clientState");
  await restoreClientState();
  vi.mocked(fetch).mockResolvedValueOnce(new Response(null, { status: 500 }));
  writeLocal("aw:v1:writes", [{ key: "pending" }]);
  await expect(flushClientState()).rejects.toThrow("无法保存本设备的记录");
});

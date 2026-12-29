import { afterEach, beforeEach, expect, it, vi } from "vitest";

const endpoint = "/_client/state";
const path = "/api/v1/projects/p/channels/c";
const draft = "aw:v1:draft:" + path;
const cursor = "aw:v1:event-cursor";
const journal = "aw:v1:writes";
const write = { path: path + "/messages", method: "POST", key: "one", body: { content: "第一条" } } as const;
const stored = { [draft]: JSON.stringify({ content: "设备草稿" }), [cursor]: '"start"', [journal]: JSON.stringify([write]) };

beforeEach(() => {
  localStorage.clear();
  localStorage.setItem(draft, '"本机草稿"');
  document.head.insertAdjacentHTML("beforeend", '<meta name="ct0x-client" content="1">');
  vi.stubGlobal("fetch", vi.fn());
});

afterEach(() => {
  document.querySelector('meta[name="ct0x-client"]')?.remove();
  vi.unstubAllGlobals();
  localStorage.clear();
});

async function open(snapshot: unknown) {
  vi.resetModules();
  vi.mocked(fetch).mockResolvedValueOnce(Response.json(snapshot));
  const { restoreClientState } = await import("./clientState");
  await restoreClientState();
  return import("./client");
}

const confirmed = () => new Response(null, { status: 204 });

it("换端口加载指定设备的草稿、游标和待核记录，不自动重放，也不读写本机记录", async () => {
  const client = await open(stored);
  expect(client.readLocal(draft, null)).toEqual({ content: "设备草稿" });
  expect(client.readLocal(cursor, "")).toBe("start");
  expect(client.pendingWrites()).toEqual([write]);
  expect(fetch).toHaveBeenCalledExactlyOnceWith(endpoint, expect.objectContaining({ mode: "same-origin", redirect: "error" }));
  vi.mocked(fetch).mockResolvedValueOnce(confirmed());
  await client.removeLocal(draft);
  expect(client.readLocal(draft, null)).toBeNull();
  expect(fetch).toHaveBeenLastCalledWith(endpoint, expect.objectContaining({
    method: "PUT", body: JSON.stringify({ key: draft, value: null }),
  }));
  client.writeLocal("aw:v1:selection", { project: "p" });
  const other = await open({});
  expect(other.readLocal(draft, null)).toBeNull();
  expect(other.readLocal(cursor, "")).toBe("");
  expect(other.readLocal("aw:v1:selection", null)).toBeNull();
  expect(other.pendingWrites()).toEqual([]);
  expect(fetch).toHaveBeenCalledTimes(3);
  expect(localStorage.getItem(draft)).toBe('"本机草稿"');
  expect(localStorage.length).toBe(1);
});

it("原站点不用客户端接口，读取和删除沿用原键", async () => {
  document.querySelector('meta[name="ct0x-client"]')?.remove();
  vi.resetModules();
  const { readLocal, writeLocal, removeLocal } = await import("./client");
  expect(readLocal(draft, "")).toBe("本机草稿");
  writeLocal(cursor, "next");
  expect(localStorage.getItem(cursor)).toBe('"next"');
  removeLocal(draft);
  expect(localStorage.getItem(draft)).toBeNull();
  expect(fetch).not.toHaveBeenCalled();
});

it.each([null, [], { [cursor]: 3 }, { [cursor]: "{" }, { unrelated: '"ignored"' }])("拒绝损坏或越界的客户端记录 %#", async snapshot => {
  await expect(open(snapshot)).rejects.toThrow();
  expect(fetch).toHaveBeenCalledTimes(1);
});

it("按顺序保存草稿和游标，写入登记落盘后只发一次，收到匹配回执后确认删除", async () => {
  const client = await open({});
  let approve!: (value: Response) => void;
  const ack = new Promise<Response>(resolve => { approve = resolve; });
  const calls: string[] = [];
  vi.mocked(fetch).mockImplementation(async (url, init) => {
    if (url === endpoint) {
      const { key, value } = JSON.parse(String(init?.body));
      calls.push(key + "=" + value);
      return key === journal && value !== "[]" ? ack : confirmed();
    }
    calls.push(String(url) + "=" + init?.body);
    return Response.json({ message: {
      ...write.body, id: "m", sender_id: "user", project_id: "p", channel_id: "c", sequence: 1,
    } });
  });
  const body = { content: write.body.content as string };
  client.writeLocal(draft, body);
  const saved = client.writeLocal(cursor, "next");
  const first = client.request(write.path, { ...write, body });
  const duplicate = client.request(write.path, write);
  body.content = "下一条草稿";
  await saved;
  expect(calls).toEqual([draft + "=" + JSON.stringify(write.body), cursor + '="next"', journal + "=" + stored[journal]]);
  expect(client.pendingWrites()).toEqual([write]);
  approve(confirmed());
  await Promise.all([first, duplicate]);
  expect(calls.slice(3)).toEqual([write.path + "=" + JSON.stringify(write.body), journal + "=[]"]);
  expect(client.pendingWrites()).toEqual([]);
});

it("保存未得到 204 时当前和后续写入都不发送", async () => {
  const client = await open({});
  vi.mocked(fetch).mockResolvedValueOnce(Response.json({}));
  const results = await Promise.allSettled([
    client.request(write.path, write),
    client.request(write.path, { ...write, key: "two", body: { content: "第二条" } }),
  ]);
  expect(results.map(result => result.status)).toEqual(["rejected", "rejected"]);
  expect(vi.mocked(fetch).mock.calls.map(([url]) => url)).toEqual([endpoint, endpoint]);
});

it("业务回执不匹配时保留待核记录，重开不重发", async () => {
  const client = await open({});
  vi.mocked(fetch).mockResolvedValueOnce(confirmed()).mockResolvedValueOnce(Response.json({ message: {} }));
  await expect(client.request(write.path, write)).rejects.toThrow(/回执/);
  expect(client.pendingWrites()).toEqual([write]);
  const persisted = JSON.parse(String(vi.mocked(fetch).mock.calls[1][1]?.body));
  const next = await open({ [persisted.key]: persisted.value });
  expect(next.pendingWrites()).toEqual([write]);
  expect(vi.mocked(fetch).mock.calls.map(([url]) => url)).toEqual([endpoint, endpoint, write.path, endpoint]);
});

it("远端提交后丢响应，换端口后不能凭原键再次执行", async () => {
  const client = await open({});
  vi.mocked(fetch).mockResolvedValueOnce(confirmed()).mockRejectedValueOnce(new Error("断线"));
  await expect(client.request(write.path, write)).rejects.toThrow(/结果未知/);
  const persisted = JSON.parse(String(vi.mocked(fetch).mock.calls[1][1]?.body));
  const next = await open({ [persisted.key]: persisted.value });
  vi.mocked(fetch).mockResolvedValueOnce(confirmed()).mockRejectedValueOnce(new Error("重复写入"));
  await expect(next.request(write.path, write)).rejects.toThrow();
  expect(vi.mocked(fetch).mock.calls.map(([url]) => url)).toEqual([endpoint, endpoint, write.path, endpoint]);
  expect(next.pendingWrites()).toEqual([write]);
});

it("远端只使用当前会话与原文件的附件回执，不把二进制文件写入日志", async () => {
  const client = await open({});
  const file = new File(["hello"], "note.txt");
  const confirmed = { id: "file", project_id: "p", channel_id: "c", name: file.name, size: file.size };
  for (const wrong of [{ project_id: "x" }, { channel_id: "x" }, { direct_chat_id: "x" }, { id: ".." }, { size: 1 }, { name: "other" }]) {
    vi.mocked(fetch).mockResolvedValueOnce(Response.json({ ...confirmed, ...wrong }));
    await expect(client.uploadAttachment(path, file, "key")).rejects.toThrow(/回执/);
  }
  vi.mocked(fetch).mockResolvedValueOnce(Response.json(confirmed));
  await expect(client.uploadAttachment(path, file, "key")).resolves.toEqual(confirmed);
  expect(client.pendingWrites()).toEqual([]);
  expect(vi.mocked(fetch).mock.calls.filter(([url]) => url === endpoint)).toHaveLength(1);
});

it("仅使用当前设备的语言，保存语言失败不阻止待核记录写入", async () => {
  const key = "aw:v1:locale";
  localStorage.setItem(key, '"zh-CN"');
  const client = await open({ ...stored, [key]: '"en-US"' });
  const { getLocale, restoreLocale, setLocale } = await import("../i18n");
  restoreLocale();
  expect(getLocale()).toBe("en-US");
  vi.mocked(fetch).mockResolvedValueOnce(new Response(null, { status: 500 }));
  await expect(setLocale("zh-CN")).resolves.toBe(false);
  expect(fetch).toHaveBeenLastCalledWith(endpoint, expect.objectContaining({
    method: "PUT", body: JSON.stringify({ key, value: '"zh-CN"' }),
  }));
  expect(getLocale()).toBe("zh-CN");
  expect(client.pendingWrites()).toEqual([write]);
  vi.mocked(fetch).mockResolvedValueOnce(confirmed());
  await client.writeLocal(journal, [write]);
  expect(fetch).toHaveBeenLastCalledWith(endpoint, expect.objectContaining({
    method: "PUT", body: JSON.stringify({ key: journal, value: stored[journal] }),
  }));
  expect(localStorage.getItem(key)).toBe('"zh-CN"');
});

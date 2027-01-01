import { fireEvent, render, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { pendingWrites, request } from "../../api/client";
import { Journal } from "./Journal";

afterEach(() => { vi.unstubAllGlobals(); localStorage.clear(); });

const imports = "/api/v1/skill-imports";
const skill = {
  id: "new", source: "project_draft", project_id: "p", name: "audit",
  source_uri: "import/git/audit", content_sha256: "sum", commit: "commit2",
};

it("预览使用独立请求标识，连接失败也不暂存来源路径", async () => {
  const send = vi.fn(async (_url: string, _init: RequestInit) => { throw new Error(); });
  vi.stubGlobal("fetch", send);
  const options = { method: "POST" as const, body: { kind: "local", location: "/private/skills" } };
  for (let i = 0; i < 2; i++) {
    await expect(request(imports + "/preview", options)).rejects.toThrow("无法连接服务");
  }
  const keys = send.mock.calls.map(([, init]) => new Headers(init.headers).get("Idempotency-Key"));
  expect(keys.every(Boolean)).toBe(true);
  expect(new Set(keys).size).toBe(2);
  expect(localStorage.getItem("aw:v1:writes")).toBeNull();
});

it("批量导入须逐项核对来源、归属和摘要，重试沿用原提交和标识", async () => {
  const items = [{ name: "audit", snapshot_id: "new", content_sha256: "sum" },
    { name: "check", snapshot_id: "another", content_sha256: "two", current_id: "old", current_commit: "commit1" }];
  const body = { project_id: "p", kind: "git", location: "/private/skills", items, commit: "commit2" };
  const second = { ...skill, id: "another", name: "check", content_sha256: "two", source_uri: "import/git/check" };
  const wrong = [
    [skill], [skill, skill], [second, { ...skill, id: "" }], [skill, { ...second, source: "user" }],
    [skill, { ...second, project_id: "other" }], [skill, { ...second, channel_id: "channel" }],
    [skill, { ...second, content_sha256: "changed" }], [skill, { ...second, source_uri: "import/local/check" }],
    [skill, { ...second, id: "other-source" }], [skill, { ...second, commit: "commit1" }],
    [{ ...skill, commit: undefined }, second],
  ];
  const replies = [...wrong, [second, skill]];
  const send = vi.fn(async (_url: string, _init: RequestInit) => Response.json({ items: replies.shift() }));
  vi.stubGlobal("fetch", send);
  for (const _ of wrong) {
    await expect(request(imports, { method: "POST", body })).rejects.toThrow(/技能/);
    expect(pendingWrites()).toHaveLength(1);
  }
  render(<Journal onRetry={vi.fn()} />);
  expect(screen.getByRole("article")).toHaveAccessibleName(/原项目.*导入技能/);
  expect(screen.getByText("audit、check")).toBeVisible();
  expect(screen.queryByText("请求详情")).toBeNull();
  expect(screen.queryByText(/快照 ID|another|commit2/)).toBeNull();
  expect(screen.queryByText(/private/)).toBeNull();
  fireEvent.click(screen.getByText("重试原请求"));
  expect(await screen.findByText("已收到技能请求的回执。")).toBeVisible();
  const keys = send.mock.calls.map(([, init]) => new Headers(init.headers).get("Idempotency-Key"));
  expect(new Set(keys).size).toBe(1);
  for (const [, init] of send.mock.calls) expect(JSON.parse(String(init.body))).toEqual(body);
  expect(pendingWrites()).toEqual([]);
});

it("本地目录改名后同名同内容但快照不同，回执不能结清原请求", async () => {
  const body = { kind: "local", location: "/skills", items: [{ name: "audit", content_sha256: "sum", snapshot_id: "one" }] };
  const wrong = { ...skill, id: "moved", source: "user", project_id: undefined, source_uri: "import/local/moved", commit: undefined };
  vi.stubGlobal("fetch", vi.fn(async () => Response.json({ items: [wrong] })));
  await expect(request(imports, { method: "POST", body })).rejects.toThrow(/技能与预览不符/);
  expect(pendingWrites().map(write => write.body)).toEqual([body]);
});

const local = { ...skill, source_uri: "import/local/audit", commit: undefined, local_watch: "watching" };

it("历史导入请求可沿用原标识重试，界面不展示旧目录", async () => {
  const body = { kind: "local", project_id: "p", location: "/private/skills",
    items: [{ name: "audit", snapshot_id: "new", content_sha256: "sum" }] };
  const original = { method: "POST", path: imports, key: "existing", body };
  localStorage.setItem("aw:v1:writes", JSON.stringify([original]));
  const send = vi.fn(async (_url: string, _init: RequestInit) => Response.json({ items: [{ ...local, local_watch: undefined }] }));
  vi.stubGlobal("fetch", send);
  render(<Journal onRetry={vi.fn()} />);
  expect(screen.queryByText("请求详情")).toBeNull();
  expect(screen.queryByText(/private/)).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "重试原请求" }));
  expect(await screen.findByText("已收到技能请求的回执。")).toBeVisible();
  expect(new Headers(send.mock.calls[0][1].headers).get("Idempotency-Key")).toBe("existing");
  expect(JSON.parse(String(send.mock.calls[0][1].body))).toEqual(body);
  expect(pendingWrites()).toEqual([]);
});

it("监听导入只暂存摘要，同页重试保留原目录和标识，回执缺少监听状态不能确认", async () => {
  const body = { kind: "local", project_id: "p", location: "/private/skills", subdir: "private-dir", watch_local: true,
    items: [{ name: "audit", snapshot_id: "new", content_sha256: "sum" }] };
  const replies = [{ items: [{ ...local, local_watch: undefined }] }, { items: [local] }];
  const send = vi.fn(async (_url: string, _init: RequestInit) => Response.json(replies.shift()));
  vi.stubGlobal("fetch", send);
  await expect(request(imports, { method: "POST", body })).rejects.toThrow(/技能与预览不符/);
  const saved = localStorage.getItem("aw:v1:writes")!;
  expect(saved).toContain("audit");
  expect(saved).not.toContain("private");
  body.location = "/changed";
  const view = render(<Journal onRetry={vi.fn()} />);
  expect(screen.getByText(/监听本地更新/)).toBeVisible();
  fireEvent.click(screen.getByRole("button", { name: "重试原请求" }));
  expect(await screen.findByText("已收到技能请求的回执。")).toBeVisible();
  expect(send.mock.calls[1]).toEqual(send.mock.calls[0]);
  expect(JSON.parse(String(send.mock.calls[1][1].body))).toEqual({ ...body, location: "/private/skills" });
  expect(pendingWrites()).toEqual([]);
  localStorage.setItem("aw:v1:writes", saved);
  view.rerender(<Journal onRetry={vi.fn()} />);
  expect(screen.getByText(/重新预览导入/)).toBeVisible();
  expect(screen.queryByRole("button", { name: "重试原请求" })).toBeNull();
});

it("重新授权只在原页保留目录标识和路径，重试沿用原始选择", async () => {
  const directory_revision = "a".repeat(64);
  const body = { kind: "local", project_id: "p", location: "/private/skills", items: [
    { name: "audit", snapshot_id: "new", current_id: "new", content_sha256: "sum", directory_revision },
  ] };
  const send = vi.fn(async (_url: string, _init: RequestInit) => Response.json({ items: [local] }));
  send.mockRejectedValueOnce(new TypeError("断开连接"));
  vi.stubGlobal("fetch", send);
  await expect(request(imports, { method: "POST", body })).rejects.toThrow(/结果未知/);
  const summary = localStorage.getItem("aw:v1:writes")!;
  expect(summary).toContain("audit");
  expect(summary).not.toContain("private");
  expect(summary).not.toContain(directory_revision);
  render(<Journal onRetry={vi.fn()} />);
  expect(screen.getByText(/授权使用新目录/)).toBeVisible();
  expect(screen.queryByText("请求详情")).toBeNull();
  expect(screen.queryByText(directory_revision, { exact: false })).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "重试原请求" }));
  expect(await screen.findByText("已收到技能请求的回执。")).toBeVisible();
  expect(send.mock.calls[1]).toEqual(send.mock.calls[0]);
  expect(JSON.parse(String(send.mock.calls[1][1].body))).toEqual(body);
  expect(pendingWrites()).toEqual([]);
});

it("监听操作核对本地来源、项目、当前快照和开关，原标识可重试", async () => {
  const path = "/api/v1/skills/new/local-watch";
  const body = { project_id: "p", enabled: true };
  const wrong = [skill, { ...local, id: "other" }, { ...local, project_id: "other" }, { ...local, channel_id: "c" },
    { ...local, source_uri: "import/git/audit" }, { ...local, content_sha256: "other" },
    { ...local, local_watch: "unknown" }, { ...local, local_watch: undefined }];
  const replies = [...wrong, { ...local, local_watch: "update" }, local, { ...local, local_watch: undefined }];
  const send = vi.fn(async (_url: string, _init: RequestInit) => Response.json(replies.shift()));
  vi.stubGlobal("fetch", send);
  for (const _ of wrong) {
    await expect(request(path, { method: "PUT", body, skillChecksum: "sum" })).rejects.toThrow(/监听/);
    expect(pendingWrites()).toHaveLength(1);
  }
  render(<Journal onRetry={vi.fn()} />);
  expect(screen.getByRole("article")).toHaveAccessibleName(/原项目.*开启本地更新监听/);
  expect(screen.queryByText(/目标快照 ID|new/)).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "重试原请求" }));
  expect(await screen.findByText("已收到技能请求的回执。")).toBeVisible();
  expect(new Set(send.mock.calls.map(([, init]) => new Headers(init.headers).get("Idempotency-Key"))).size).toBe(1);
  const disable = { method: "PUT" as const, body: { ...body, enabled: false } };
  await expect(request(path, disable)).rejects.toThrow(/监听/);
  await expect(request(path, disable)).resolves.toMatchObject({ id: "new" });
  expect(pendingWrites()).toEqual([]);
});

it("Git 恢复旧内容时只接受本次预览的提交，快照 ID 不变也能确认新提交", async () => {
  const body = {
    project_id: "p", snapshot_id: "new", commit: "commit3",
    items: [{ name: "audit", content_sha256: "sum", snapshot_id: "new", current_id: "new", current_commit: "commit2" }],
  };
  const replies = [skill, { ...skill, commit: "commit3" }];
  const send = vi.fn(async (_url: string, _init: RequestInit) => Response.json({ items: [replies.shift()] }));
  vi.stubGlobal("fetch", send);
  await expect(request(imports, { method: "POST", body })).rejects.toThrow(/技能与预览不符/);
  const [original] = pendingWrites();
  await expect(request(imports, { method: "POST", body })).resolves.toEqual({ items: [{ ...skill, commit: "commit3" }] });
  expect(pendingWrites()).toEqual([]);
  for (const [, init] of send.mock.calls) {
    expect(new Headers(init.headers).get("Idempotency-Key")).toBe(original.key);
    expect(JSON.parse(String(init.body))).toEqual(body);
  }
});

it("回滚仅接受目标历史快照和原有范围，不将两个版本标识展示在收件箱", async () => {
  const path = "/api/v1/skills/previous%2Fone/rollback";
  const body = { current_id: "current", current_commit: "commit3" };
  const target = { ...skill, id: "previous/one", project_id: undefined, source: "user" };
  const replies = [skill, { ...target, id: "current" }, { ...target, project_id: "p" }, { ...target, commit: "commit3" }, target];
  vi.stubGlobal("fetch", vi.fn(async () => Response.json(replies.shift())));
  for (let i = 0; i < 4; i++) {
    await expect(request(path, { method: "POST", body, skillCommit: "commit2" })).rejects.toThrow(/技能/);
  }
  render(<Journal onRetry={vi.fn()} />);
  expect(screen.getByRole("article")).toHaveAccessibleName(/工作区.*回滚技能/);
  expect(screen.queryByText(/previous\/one|current|commit2|commit3/)).toBeNull();
  expect(screen.getByText(/正文和资源一起恢复到目标版本/)).toBeVisible();
  expect(pendingWrites()[0]).toMatchObject({ path, body, skillCommit: "commit2" });
  fireEvent.click(screen.getByText("重试原请求"));
  expect(await screen.findByText("已收到技能请求的回执。")).toBeVisible();
  expect(pendingWrites()).toEqual([]);
});

it.each([
  {
    method: "POST" as const, path: "/api/v1/skill-drafts", action: "生成技能草稿",
    body: { bot_id: "writer", bot_version: "2027-01-01T00:00:00Z", title: "技能草稿", description: "草稿中的私人说明" },
    unmatched: { bot_id: "other", chat_id: "chat", turn_id: "turn" },
    receipt: { bot_id: "writer", chat_id: "chat", turn_id: "turn" },
  },
  {
    method: "PUT" as const, path: "/api/v1/skills/list/access", action: "修改技能使用范围",
    body: { action: "limit", version: 1, bot_ids: ["writer"] },
    unmatched: { id: "list", access: { version: 2, bot_ids: ["other"] } },
    receipt: { id: "list", access: { version: 2, bot_ids: ["writer"] } },
  },
])("$action 的错误回执指向收件箱，用户核对后按原内容和标识重试", async ({ method, path, action, body, unmatched, receipt }) => {
  const replies = [unmatched, receipt];
  const send = vi.fn(async (_url: string, _init: RequestInit) => Response.json(replies.shift()));
  vi.stubGlobal("fetch", send);
  await expect(request(path, { method, body })).rejects.toThrow("请在收件箱核对");
  const [saved] = pendingWrites();
  const onRetry = vi.fn();
  render(<Journal onRetry={onRetry} />);
  expect(screen.getByRole("article")).toHaveAccessibleName("工作区 技能 " + action);
  expect(screen.queryByText("草稿中的私人说明")).toBeNull();
  expect(send).toHaveBeenCalledTimes(1);
  fireEvent.click(screen.getByText("重试原请求"));
  expect(await screen.findByText("已收到技能请求的回执。")).toBeVisible();
  expect(onRetry).toHaveBeenCalledExactlyOnceWith(saved, receipt);
  expect(send).toHaveBeenCalledTimes(2);
  for (const [, init] of send.mock.calls) {
    expect(new Headers(init.headers).get("Idempotency-Key")).toBe(saved.key);
    expect(JSON.parse(String(init.body))).toEqual(body);
  }
  expect(pendingWrites()).toEqual([]);
});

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
  expect(screen.getByRole("article")).toHaveAccessibleName(/项目名未知（p）.*导入技能/);
  expect(screen.getByText("audit、check")).toBeVisible();
  fireEvent.click(screen.getByText("请求详情"));
  expect(screen.getByText(/快照 ID.*another/)).toBeVisible();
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

it("回滚仅接受目标历史快照和原有范围，待确认显示两个版本", async () => {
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
  expect(screen.getByText(/previous\/one/)).toBeVisible();
  expect(screen.getByText(/current/)).toBeVisible();
  fireEvent.click(screen.getByText("重试原请求"));
  expect(await screen.findByText("已收到技能请求的回执。")).toBeVisible();
  expect(pendingWrites()).toEqual([]);
});

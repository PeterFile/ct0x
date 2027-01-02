import { useLayoutEffect } from "react";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { pendingWrites, request, type ApiRequest } from "../../api/client";
import type { SkillSnapshot } from "../../api/types";
import { stubDialogMethods } from "../../test/dialog";
import OperationsPanel from ".";
import { SkillRow } from "./SkillAccess";
import { useWrite } from "./shared";

stubDialogMethods();

afterEach(() => {
  history.replaceState(null, "", "/");
  vi.unstubAllGlobals();
  localStorage.clear();
});

const skill: SkillSnapshot = {
  id: "snapshot", name: "check-list", source: "user", source_uri: "user///check-list",
  description: "检查引用", content: "逐项核对来源", content_sha256: "digest", created_at: "2026-11-30T00:00:00Z",
};
const bot = { name: "校对", id: "assistant", updated_at: "2026-11-30T00:00:00Z" };
const click = (name: string) => fireEvent.click(screen.getByRole("button", { name }));
type Options = Parameters<ApiRequest>[1];

it("停用需要确认，读取到服务端新范围前保持开关原值，失败时可重新检查", async () => {
  let saved = skill;
  let denied = true;
  const read = vi.fn(async (path: string, _options?: Options) => {
    if (path.endsWith("/access")) {
      if (denied) throw { status: 403, problem: { message: "权限不足。" } };
      saved = { ...skill, access: { version: 1, disabled: true } };
      return saved;
    }
    return { items: [saved, { ...saved, id: "foreign", name: "不应显示", project_id: "p" }] };
  });
  render(<OperationsPanel section="skills" revision={0} members={[]} request={read as ApiRequest} />);
  const toggle = await screen.findByRole("switch", { name: "启用「check-list」" });
  expect(toggle).toBeChecked();
  expect(screen.getByText("已安装 1 项")).toBeVisible();
  expect(screen.queryByText("不应显示")).toBeNull();
  fireEvent.click(toggle);
  click("取消");
  expect(toggle).toHaveFocus();
  expect(read.mock.calls.filter(([path]) => path.endsWith("/access"))).toHaveLength(0);
  fireEvent.click(toggle);
  click("停用技能");
  expect(await screen.findByText(/权限不足/)).toBeVisible();
  expect(toggle).toBeChecked();
  denied = false;
  click("停用技能");
  await waitFor(() => expect(toggle).not.toBeChecked());
  expect(read.mock.calls.filter(([path]) => path.endsWith("/access")).map(([, options]) => options?.body))
    .toEqual([{ version: 0, action: "disable" }, { version: 0, action: "disable" }]);
});

it("详情抽屉隐藏技术标识，只允许保存所选 Bot，关闭后恢复查询和焦点", async () => {
  history.replaceState(null, "", "/#aw?page=skills&q=check");
  let saved = skill;
  const read = vi.fn(async (path: string, _options?: Options) => {
    if (path.startsWith("/api/v1/bots")) return { items: [bot] };
    if (path.endsWith("/access")) {
      saved = { ...skill, access: { version: 1, bot_ids: [bot.id] } };
      return saved;
    }
    if (path === "/api/v1/skills/snapshot") return saved;
    return { items: [saved] };
  });
  render(<OperationsPanel section="skills" revision={0} members={[]} request={read as ApiRequest} />);
  const trigger = await screen.findByRole("button", { name: "check-list 用户安装" });
  fireEvent.click(trigger);
  const drawer = within(await screen.findByRole("dialog", { name: "技能详情" }));
  expect(await drawer.findByText("所有 Agent")).toBeVisible();
  for (const value of [skill.id, skill.source_uri, skill.content_sha256]) expect(drawer.queryByText(value)).toBeNull();
  expect(drawer.getByRole("region", { name: "技能正文" })).toHaveTextContent("逐项核对来源");
  expect(drawer.queryByText("查看工作方式")).toBeNull();
  expect(drawer.queryByText("工具权限")).toBeNull();
  click("修改范围");
  fireEvent.click(await drawer.findByRole("button", { name: "指定 Agent" }));
  expect(drawer.getByRole("button", { name: "保存范围" })).toBeDisabled();
  fireEvent.click(drawer.getByRole("switch", { name: bot.name }));
  click("保存范围");
  expect(await drawer.findByText("技能设置已保存。")).toBeVisible();
  expect(read.mock.calls.find(([path]) => path.endsWith("/access"))?.[1]?.body).toEqual({
    version: 0, action: "limit", bot_ids: [bot.id],
  });
  click("关闭技能详情");
  expect(trigger).toHaveFocus();
  expect(screen.getByRole("searchbox")).toHaveValue("check");
  expect(location.hash).toBe("#aw?page=skills&q=check");
});

it("技能详情直接排版正文，链接和外部图片只显示文字，保留资源与兼容环境", async () => {
  const saved = { ...skill, tools: ["Read"], compatibility: "桌面客户端", resources: ["references/check.md"],
    content: [
      "## 核对引用", "- **标记来源**", "| 数量 |\n| --- |\n| 42 |", "```js\nconst count = 42;\n```",
      "[服务](#aw?page=models) [文档](https://example.com) ![插图](https://example.com/img.png)",
      "<script>hidden()</script>",
    ].join("\n\n") };
  const read = async (path: string) => path === "/api/v1/skills/snapshot" ? saved : { items: [saved] };
  render(<OperationsPanel section="skills" revision={0} members={[]} request={read as ApiRequest} />);
  fireEvent.click(await screen.findByRole("button", { name: "check-list 用户安装" }));
  const drawer = within(await screen.findByRole("dialog", { name: "技能详情" }));
  const body = await drawer.findByRole("region", { name: "技能正文" });
  expect(within(body).getByRole("heading", { name: "核对引用", level: 2 })).toBeVisible();
  expect(within(body).getByRole("listitem")).toHaveTextContent("标记来源");
  expect(within(body).getByRole("table")).toHaveTextContent("数量42");
  expect(body.querySelector("pre code")).toHaveTextContent("const count = 42;");
  expect(body).toHaveTextContent("服务 文档 插图");
  expect(body.querySelector("a, img, script")).toBeNull();
  expect(body).not.toHaveTextContent("hidden()");
  expect(drawer.queryByText("Read")).toBeNull();
  expect(drawer.getByText("桌面客户端")).toBeVisible();
  expect(drawer.getByText("references/check.md")).toBeVisible();
});

it.each([[undefined, "技能正文暂不可用。"], ["   ", "此技能没有正文。"]])("区分缺失和空白的技能正文 %s", async (content, message) => {
  const saved = { ...skill, content };
  const read = async (path: string) => path === "/api/v1/skills/snapshot" ? saved : { items: [saved] };
  render(<OperationsPanel section="skills" revision={0} members={[]} request={read as ApiRequest} />);
  fireEvent.click(await screen.findByRole("button", { name: "check-list 用户安装" }));
  expect(await screen.findByRole("region", { name: "技能正文" })).toHaveTextContent(message);
});

it("生成草稿只接受原 Bot 的成功回复，重新检查不重复调用，不确认时不创建技能", async () => {
  let valid = false;
  const read = vi.fn(async (path: string, options?: Options) => {
    if (path.startsWith("/api/v1/bots")) return { items: [bot] };
    if (path === "/api/v1/skill-drafts") return { chat_id: "chat", turn_id: "turn", bot_id: bot.id };
    if (path.endsWith("/activity")) return { turn_id: "turn", state: "succeeded", message_id: "reply" };
    if (path.includes("/messages?")) return { items: [{
      direct_chat_id: "chat", sender_id: valid ? bot.id : "different", source_kind: "member", id: "reply",
      content: "# check-list\n\n检查引用\n\n逐项核对来源",
    }] };
    if (options?.method === "POST") throw new Error(path);
    return { items: [] };
  });
  render(<OperationsPanel section="skills" revision={0} members={[]} request={read as ApiRequest} />);
  click("添加技能");
  fireEvent.change(screen.getByRole("combobox", { name: "来源类型" }), { target: { value: "draft" } });
  fireEvent.change(await screen.findByRole("combobox", { name: "起草 Agent" }), { target: { value: bot.id } });
  fireEvent.change(screen.getByRole("textbox", { name: "描述一个新技能" }), { target: { value: "核对出处" } });
  click("生成草稿");
  expect(await screen.findByText(/无法确认生成结果/)).toBeVisible();
  expect(screen.queryByRole("button", { name: "确认保存" })).toBeNull();
  valid = true;
  click("重新检查");
  expect(await screen.findByRole("textbox", { name: "工作方式" })).toHaveValue("逐项核对来源");
  expect(screen.getByRole("textbox", { name: "技能名称" })).toHaveValue("check-list");
  click("关闭技能详情");
  expect(read.mock.calls.filter(([, options]) => options?.method === "POST").map(([path]) => path)).toEqual(["/api/v1/skill-drafts"]);
});

it("错误版本、范围或对象的技能设置回执不会结清原请求，随后沿用原标识", async () => {
  const path = "/api/v1/skills/snapshot/access";
  const body = { action: "limit", bot_ids: [bot.id], version: 2 };
  const access = { version: 3, bot_ids: [bot.id] };
  const replies = [{ ...skill, access: { ...access, version: 4 } }, { ...skill, access: { version: 3 } },
    { ...skill, project_id: "p", access }, { ...skill, id: "other", access }, { ...skill, access }];
  const send = vi.fn(async (_url: string, _init: RequestInit) => Response.json(replies.shift()));
  vi.stubGlobal("fetch", send);
  for (let i = 0; i < 4; i++) {
    await expect(request(path, { method: "PUT", body })).rejects.toThrow(/技能范围/);
    expect(pendingWrites()).toHaveLength(1);
  }
  await request(path, { method: "PUT", body });
  expect(pendingWrites()).toEqual([]);
  expect(new Set(send.mock.calls.map(([, init]) => new Headers(init.headers).get("Idempotency-Key"))).size).toBe(1);
});

it("首帧点击开关保留确认框，权限版本变化后必须重新确认", async () => {
  const send = vi.fn(async (_path: string, _options?: Options) => skill);
  const context = { request: send as ApiRequest, members: [], revision: 0 };
  function Row({ version }: { version: number }) {
    const write = useWrite(context.request, vi.fn());
    useLayoutEffect(() => {
      screen.getByRole("switch", { name: "启用「check-list」" }).click();
    }, []);
    return <ul><SkillRow skill={{ ...skill, access: { version } }} context={context} write={write} open={vi.fn()} /></ul>;
  }
  const { rerender } = render(<Row version={1} />);
  expect(screen.getByRole("button", { name: "停用技能" })).toBeVisible();
  rerender(<Row version={1} />);
  expect(screen.getByRole("button", { name: "取消" })).toBeVisible();
  rerender(<Row version={2} />);
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(send).not.toHaveBeenCalled();
  fireEvent.click(screen.getByRole("switch", { name: "启用「check-list」" }));
  click("停用技能");
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  expect(send).toHaveBeenCalledExactlyOnceWith("/api/v1/skills/snapshot/access",
    expect.objectContaining({ method: "PUT", body: { version: 2, action: "disable" } }));
});

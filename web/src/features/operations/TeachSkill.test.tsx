import { fireEvent, render, screen, within } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import { setLocale } from "../../i18n";
import { ArtifactNavigation } from "../artifacts/ArtifactNavigation";
import { stubDialogMethods } from "../../test/dialog";
import type { ApiRequest } from "./shared";
import OperationsPanel from ".";

stubDialogMethods();

const scope = { project_id: "project", channel_id: "channel" };
const at = "2026-12-28T09:30:00Z";
const task = { ...scope, id: "task", title: "月结内部单号", status: "completed", revision: 2,
  completed_attempt_id: "last", completed_at: at, activity: [
    { kind: "delivery", run: "old", body: "旧报告", at },
    { kind: "delivery", run: "final", body: "内部报告", at },
    { kind: "completed", at },
  ] };
const run = { ...scope, id: "final", task_id: "task", state: "succeeded",
  attempt: { ...scope, id: "last", task_id: "task", turn_id: "final", state: "succeeded" },
  receipt: { state: "succeeded", text: "只在本次执行可见", tools: [
    { index: 1, kind: "read", state: "succeeded", detail: "敏感路径", name: "私有名称" },
    { index: 2, kind: "edit", state: "failed" },
    { index: 3, kind: "command", state: "succeeded", summary: "go test", detail: "敏感参数" },
    { index: 4, kind: "write", state: "succeeded", uncertain: true },
    { index: 5, kind: "connector", state: "succeeded", source: "platform", operation: "read_attachment" },
  ] } };
const click = (name: string) => fireEvent.click(screen.getByRole("button", { name }));
const field = (name: string) => screen.getByRole("textbox", { name });
const edit = (name: string, value: string) => fireEvent.change(field(name), { target: { value } });

async function openTask(result: unknown, readOnly = false, trigger = "更多任务操作") {
  const writes: unknown[] = [];
  const request = vi.fn(async (url: string, options?: Parameters<ApiRequest>[1]) => {
    if (options?.method === "POST") {
      writes.push(options.body);
      return { id: (options.body as { promote_from?: string }).promote_from ? "shared" : "draft" };
    }
    if (url.endsWith("/tasks/task")) return task;
    if (url.endsWith("/tasks")) return { items: [task] };
    if (url === "/api/v1/me/agent-runs/final") return result;
    if (url.startsWith("/api/v1/skills/shared")) return { id: "shared", source: "user", name: "audit",
      content: "已人工核对", content_sha256: "123", conflict: url.includes("channel_id") };
    if (url.startsWith("/api/v1/skills/draft?")) return { id: "draft", source: "project_draft", ...scope,
      name: "audit", content: "已人工核对", content_sha256: "123" };
    return { items: [] };
  });
  render(<ArtifactNavigation revision={() => 0} onJump={vi.fn()}>
    <OperationsPanel section="tasks" scope={scope} readOnly={readOnly} members={[]} revision={0}
      focusedTask="task" request={request as ApiRequest} />
  </ArtifactNavigation>);
  await screen.findByRole("heading", { name: task.title });
  click(trigger);
  return { request, writes };
}

it.each([
  ["zh-CN", "更多任务操作", "任务产物", "任务变更", "示教为技能", "工作树", "返回任务活动"],
  ["en-US", "More task actions", "Task artifacts", "Task changes", "Teach as a skill", "Worktrees", "Back to task activity"],
] as const)("已交付任务的 %s 菜单可从变更历史返回并示教", async (locale, trigger, artifacts, changes, teach, trees, back) => {
  await setLocale(locale);
  try {
    const { writes } = await openTask(run, false, trigger);
    expect(screen.getAllByRole("menuitem").map(item => item.textContent)).toEqual([artifacts, changes, teach, trees]);
    fireEvent.click(screen.getByRole("menuitem", { name: changes }));
    click(back);
    expect(screen.getByRole("button", { name: trigger })).toHaveFocus();
    click(trigger);
    fireEvent.click(screen.getByRole("menuitem", { name: teach }));
    expect(await screen.findByRole("dialog", { name: teach })).toBeVisible();
    expect(writes).toHaveLength(0);
  } finally {
    await setLocale("zh-CN");
  }
});

it("从当前交付提取已确认成功的动作，审核前不写入，保存后仍需确认才能共享", async () => {
  const { writes } = await openTask(run);
  fireEvent.click(screen.getByRole("menuitem", { name: "示教为技能" }));
  const dialog = within(await screen.findByRole("dialog", { name: "示教为技能" }));
  const steps = await dialog.findByRole("textbox", { name: "操作步骤" });
  expect(steps).toHaveValue("1. 读取文件\n2. 运行测试\n3. 读取聊天附件");
  expect(field("技能用途")).toHaveValue("");
  edit("技能名称", "audit");
  edit("技能用途", '对账时检查 "金额" 和日期');
  edit("操作步骤", "核对收款与发票。");
  edit("判断规则", "退款单单独计算。");
  edit("校验方法", "对比银行合计。");
  edit("审批边界", "对外发送前先确认。");
  click("核对技能正文");
  const content = (field("SKILL.md 正文") as HTMLTextAreaElement).value;
  expect(content).toContain('description: "对账时检查 \\"金额\\" 和日期"');
  expect(content).toContain("## 操作步骤\n\n核对收款与发票。");
  expect(content).toContain("## 判断规则\n\n退款单单独计算。");
  expect(content).toContain("## 校验方法\n\n对比银行合计。");
  expect(content).toContain("## 审批边界\n\n对外发送前先确认。");
  expect(content).not.toMatch(/内部|敏感|私有|只在本次|旧报告/);
  expect(writes).toEqual([]);
  edit("SKILL.md 正文", content + "已人工核对");
  click("保存频道技能草稿");
  await dialog.findByText("提升为全局技能");
  expect(writes).toEqual([{ ...scope, name: "audit", content: content + "已人工核对" }]);
  fireEvent.click(dialog.getByText("提升为全局技能"));
  click("确认提升");
  expect(dialog.getByRole("switch")).not.toBeChecked();
  expect(writes).toHaveLength(1);
  fireEvent.click(dialog.getByRole("switch"));
  click("确认提升");
  await dialog.findByText("用户安装");
  expect(dialog.queryByText("名称冲突")).toBeNull();
  expect(writes[1]).toEqual({ ...scope, name: "audit", content: "", promote_from: "draft" });
});

it.each([
  { ...run, channel_id: "other" },
  { ...run, attempt: { ...run.attempt, id: "old" } },
  { ...run, receipt: { state: "unknown" } },
])("拒绝范围不符、旧轮次或结果未知的运行", async result => {
  const { writes } = await openTask(result);
  fireEvent.click(screen.getByRole("menuitem", { name: "示教为技能" }));
  expect(await screen.findByText("执行回执与本次交付不符，请重新读取。")).toBeVisible();
  expect(screen.queryByLabelText("操作步骤")).toBeNull();
  expect(writes).toHaveLength(0);
});

it("只读频道不发起示教", async () => {
  const { request } = await openTask(run, true);
  expect(screen.queryByRole("menuitem", { name: "示教为技能" })).toBeNull();
  expect(request.mock.calls.some(([url]) => url.includes("/agent-runs/"))).toBe(false);
});

it("没有成功操作时让用户手动填写，空白规则不能生成正文", async () => {
  const { writes } = await openTask({ ...run, receipt: { state: "succeeded", tools_cropped: true, tools: [
    { index: 1, kind: "command", state: "failed", name: "错误记录", summary: "原始命令" },
    { index: 2, kind: "connector", state: "succeeded", source: "platform", operation: "unknown", name: "内部参数" },
  ] } });
  fireEvent.click(screen.getByRole("menuitem", { name: "示教为技能" }));
  expect(await screen.findByLabelText("操作步骤")).toHaveValue("");
  expect(screen.getByText("执行回执中的操作记录不完整，请补全步骤。")).toBeVisible();
  edit("技能名称", "audit");
  edit("技能用途", "核对月结");
  edit("操作步骤", "核对收款与发票。");
  edit("判断规则", "   ");
  edit("校验方法", "对比银行合计。");
  edit("审批边界", "对外发送前先确认。");
  click("核对技能正文");
  expect(screen.getByText("请填写技能用途和每一项示教内容。")).toBeVisible();
  expect(screen.queryByLabelText("SKILL.md 正文")).toBeNull();
  expect(writes).toHaveLength(0);
});

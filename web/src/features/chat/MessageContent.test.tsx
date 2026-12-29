import { Profiler, memo, useState } from "react";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import type { Member, MessageReference, Task } from "../../api/types";
import { MemberActivity } from "../members/MemberActivity";
import { HoverCardGroup } from "../../ui/HoverCard";
import { recipientNames } from "./mentions";
import { FilePreview, MessageContent, plainMessageExcerpt } from "./MessageContent";
import { holdDialogExit, stubDialogMethods } from "../../test/dialog";

stubDialogMethods();

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

it("读取附件失败保留错误，可在原处重读，取得完整文件前不显示下载", async () => {
  const createObjectURL = vi.fn().mockReturnValue("blob:preview");
  const revokeObjectURL = vi.fn();
  vi.stubGlobal("URL", { createObjectURL, revokeObjectURL });
  const fetch = vi.fn().mockResolvedValueOnce(Response.json({ error: { message: "读取中断" } }, { status: 503 }))
    .mockResolvedValueOnce(Response.json({ encoding: "utf-8", content: "字".repeat(128000) + "末尾" }));
  vi.stubGlobal("fetch", fetch);
  const reference = { url: "/api/v1/projects/p/channels/c/attachments/id/content", name: "访谈.md" };
  const view = render(<FilePreview reference={reference} onClose={vi.fn()} />);
  expect(await screen.findByRole("alert")).toHaveTextContent("读取中断");
  expect(screen.queryByRole("link")).toBeNull();
  const retry = screen.getByRole("button", { name: "重新读取附件" });
  expect(screen.getByRole("alert")).toContainElement(retry);
  expect(retry).toHaveAttribute("type", "button");
  fireEvent.click(retry);
  const download = await screen.findByRole("link", { name: "下载附件" });
  expect(download).toHaveAttribute("download", "访谈.md");
  expect(download.parentElement).toHaveTextContent("仅显示文件开头");
  expect(document.querySelector("pre")?.textContent).toHaveLength(128000);
  expect(createObjectURL.mock.calls[0][0].size).toBe(new Blob(["字".repeat(128000) + "末尾"]).size);
  expect(fetch.mock.calls.map(([path]) => path)).toEqual([reference.url, reference.url]);
  view.unmount();
  expect(revokeObjectURL).toHaveBeenCalledWith("blob:preview");
});

it("copies the selected code block with its original whitespace", async () => {
  const writeText = vi.fn().mockResolvedValue(undefined);
  vi.stubGlobal("navigator", { clipboard: { writeText } });
  const content = ["`内联代码`", "```javascript\nconst value = 1;\n  value;\n```", "```\n不带语言\n```", "    缩进代码"].join("\n\n");
  render(<MessageContent content={content} path="/channel" onPreview={vi.fn()} />);
  const controls = screen.getAllByRole("button", { name: "复制代码" });
  expect(controls).toHaveLength(3);
  fireEvent.click(controls[0]);
  await screen.findByRole("button", { name: "已复制" });
  expect(writeText).toHaveBeenLastCalledWith("const value = 1;\n  value;\n");
  fireEvent.click(controls[2]);
  await waitFor(() => expect(writeText).toHaveBeenLastCalledWith("缩进代码\n"));
});

it("shows a retry action when the clipboard rejects a copy", async () => {
  const writeText = vi.fn().mockRejectedValueOnce(new Error("Clipboard denied")).mockResolvedValueOnce(undefined);
  vi.stubGlobal("navigator", { clipboard: { writeText } });
  render(<MessageContent content={"```\n可重试\n```"} path="/channel" onPreview={vi.fn()} />);
  fireEvent.click(screen.getByRole("button", { name: "复制代码" }));
  fireEvent.click(await screen.findByRole("button", { name: "复制失败，重试" }));
  await screen.findByRole("button", { name: "已复制" });
});

it("keeps keyboard focus and copies the updated code as the response grows", async () => {
  const writeText = vi.fn().mockResolvedValue(undefined);
  vi.stubGlobal("navigator", { clipboard: { writeText } });
  const onPreview = vi.fn();
  const intro = "```\n脚本\n```";
  const { rerender } = render(<MessageContent content={intro} path="/channel" onPreview={onPreview} />);
  const button = screen.getByRole("button", { name: "复制代码" });
  button.focus();
  fireEvent.click(button);
  await screen.findByRole("button", { name: "已复制" });
  rerender(<MessageContent content={intro.replace("脚本", "脚本\n后续说明")} path="/channel" onPreview={onPreview} />);
  expect(button).toHaveFocus();
  expect(button).toHaveAccessibleName("复制代码");
  fireEvent.click(button);
  await screen.findByRole("button", { name: "已复制" });
  expect(writeText).toHaveBeenLastCalledWith("脚本\n后续说明\n");
});

it("摘要保留 Markdown 语义中的字面星号、大小写、文件名和表格单元格", () => {
  const excerpt = plainMessageExcerpt([
    "> **十二月订单.csv** [读我][guide]",
    "- [x] `a * b`",
    "- ~~已核对~~ 2 \\* 3",
    "",
    "|文件|类型|",
    "|---|---|",
    "|![样本.png](/api/v1/projects/p1/channels/c1/attachments/a/content)|Csv|",
    "",
    "```js",
    "price ** 2",
    "```",
    "",
    "[guide]: https://example.test/guide",
  ].join("\n"));
  expect(excerpt).toBe("十二月订单.csv 读我 a * b 已核对 2 * 3 文件 类型 样本.png Csv price ** 2");
});

it("引用在内部附件链接中途被截断时仍隐藏项目与附件地址", () => {
  const prefix = "一".repeat(185);
  const raw = prefix + " [十二月订单.csv](/api/v1/projects/p1/channels/c1/attachments/report/content)";
  expect(plainMessageExcerpt(raw.slice(0, 240))).toBe(prefix + " 十二月订单.csv");
});

it("清单只保留禁用复选框，普通项目和有序步骤保留列表语义", () => {
  const content = "- [x] 已摘录\n- [ ] 待确认\n- 普通项目\n\n1. 第一步\n2. 第二步";
  render(<MessageContent content={content} path="/channel" onPreview={vi.fn()} />);
  expect(screen.getAllByRole("listitem")).toHaveLength(5);
  const [checked, unchecked] = screen.getAllByRole("checkbox");
  expect(checked).toBeDisabled();
  expect(checked).toBeChecked();
  expect(unchecked).toBeDisabled();
  expect(unchecked).not.toBeChecked();
  expect(screen.getByText("普通项目")).not.toHaveClass("task-list-item");
  expect(screen.getByText("第一步").closest("ol")).toBeVisible();
});

it.each(["普通消息", "方案章节"])("%s只预览当前项目与频道内的原始附件地址", kind => {
  const path = "/api/v1/projects/p1/channels/c1";
  const url = path + "/attachments/f1/content";
  const onPreview = vi.fn();
  const links = [url, url.replace("p1", "p2"), url.replace("c1", "c2"), url + "?role=owner", url + "/tail", path + "/artifacts/a/versions/v/content"];
  const content = links.map((link, index) => `[样本${index}](${link})`).join("\n");
  const plan = kind === "方案章节";
  render(<MessageContent content={plan ? "## 方案\n\n" + content : content} discussion={plan} path={path} onPreview={onPreview} />);
  const buttons = screen.getAllByRole("button");
  expect(buttons).toHaveLength(1);
  if (plan) expect(screen.getByRole("region", { name: "方案" })).toContainElement(buttons[0]);
  fireEvent.click(buttons[0]);
  expect(onPreview).toHaveBeenCalledWith({ url, name: "样本0" });
});

it("预览标题先获焦，关闭时中止读取，退场结束再释放下载资源", async () => {
  const reference = { url: "/api/v1/projects/p/channels/c/attachments/id/content", name: "草稿.md" };
  const revokeObjectURL = vi.fn();
  const fetch = vi.fn(async (_url: string, _options: RequestInit) => Response.json({ encoding: "utf-8", content: "附件正文" }));
  vi.stubGlobal("URL", { createObjectURL: () => "blob:preview", revokeObjectURL });
  vi.stubGlobal("fetch", fetch);
  function Preview() {
    const [open, setOpen] = useState(true);
    return open && <FilePreview reference={reference} onClose={() => setOpen(false)} />;
  }
  render(<Preview />);
  expect(screen.getByRole("heading", { name: reference.name })).toHaveFocus();
  const link = await screen.findByRole("link", { name: "下载附件" });
  const signal = fetch.mock.calls[0][1].signal;
  const finish = holdDialogExit(screen.getByRole("dialog"));
  fireEvent.click(screen.getByRole("button", { name: "关闭预览" }));
  expect(signal?.aborted).toBe(true);
  expect(link).toBeInTheDocument();
  expect(revokeObjectURL).not.toHaveBeenCalled();
  await act(async () => { finish(); });
  expect(link).not.toBeInTheDocument();
  expect(revokeObjectURL).toHaveBeenCalledExactlyOnceWith("blob:preview");
});

it("落盘消息正文为绑定的 @成员、#任务与外链提供严格只读预览，零悬停请求并抵御对抗性 Markdown 边界", () => {
  vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "Date"] });
  const fetchSpy = vi.fn();
  vi.stubGlobal("fetch", fetchSpy);

  const scope = { project_id: "p1", channel_id: "c1" };
  const activeMember: Member = {
    ...scope, id: "m1", name: "林青", role: "前端架构", provider_id: "codex", model: "gpt-5",
    status: "active", join_kind: "manual", created_at: "2026-12-01T00:00:00Z",
  };
  const dupA: Member = { ...activeMember, id: "m2", name: "周明", role: "后端" };
  const dupB: Member = { ...activeMember, id: "m3", name: "周明", role: "测试" };
  const leftMember: Member = { ...activeMember, id: "m4", name: "旧人", role: "设计", status: "left" };
  const allMembers = [activeMember, dupA, dupB, leftMember];
  const names = recipientNames(allMembers);
  const memberById = new Map(allMembers.map(item => [item.id, item]));
  const tasks: Task[] = [
    { ...scope, id: "t1", title: "导出月报 CSV", description: "校验所有汇总列与币种格式", status: "running", revision: 2, assignee_member_id: "m1", created_at: "2026-12-10T00:00:00Z" },
    { ...scope, id: "t2", title: "修复 (v2) 接口！", status: "completed", revision: 4, created_at: "2026-12-11T00:00:00Z" },
    { ...scope, id: "t3", title: "导出月报", status: "queued", revision: 1, created_at: "2026-12-09T00:00:00Z" },
  ];
  const tasksById = new Map(tasks.map(item => [item.id, item]));
  const references: MessageReference[] = [
    { kind: "task", task_id: "t1", title: "导出月报 CSV", revision: 2 },
    { kind: "task", task_id: "t2", title: "修复 (v2) 接口！", revision: 4 },
    { kind: "task", task_id: "t3", title: "导出月报", revision: 1 },
  ];
  const path = "/api/v1/projects/p1/channels/c1";
  const attachmentUrl = `${path}/attachments/a1/content`;
  const content = [
    "# 标题不应触发",
    "请 @林青 跟进 #导出月报 CSV 与 #修复 (v2) 接口！，不要碰 #fff 或 #手打未引用 或 foo#导出月报 CSV。",
    "对比同名前缀 #导出月报 ，以及 `@林青 #导出月报 CSV` 与 [链接里 #导出月报 CSV](https://docs.example.com/guide?tab=1)。",
    "警惕钓鱼 [https://safe.example/doc](https://evil.test/login) 与 [纯文本入口](http://legacy.example.org/raw) 与 [页内跳转](#sec-1) 与 [附件.md](" + attachmentUrl + ")。",
    "```md\n@林青 #导出月报 CSV\n```",
  ].join("\n\n");

  const { container } = render(
    <MemberActivity runs={new Map()} fresh offline={false} decisions={[]}>
      <HoverCardGroup>
        <MessageContent
          content={content}
          path={path}
          onPreview={vi.fn()}
          recipients={["m1", "m2", "m4"]}
          names={names}
          references={references}
          members={memberById}
          tasks={tasksById}
          hoverPreviews
        />
      </HoverCardGroup>
    </MemberActivity>,
  );

  const heading = container.querySelector("h1")!;
  expect(heading).toHaveTextContent("标题不应触发");
  expect(heading.querySelector("[data-task-id]")).toBeNull();

  const mentionBar = container.querySelector(".message-mentions")!;
  expect(mentionBar).toHaveTextContent("@周明 后端");
  expect(mentionBar).toHaveTextContent("@旧人（已退出）");
  expect(mentionBar.querySelector("[data-member-id]")).toBeNull();
  for (const span of mentionBar.querySelectorAll("span")) {
    fireEvent.pointerEnter(span, { pointerType: "mouse", buttons: 0 });
  }
  act(() => vi.advanceTimersByTime(400));
  expect(screen.queryByRole("dialog")).toBeNull();

  const codeElements = container.querySelectorAll("code, pre");
  for (const code of codeElements) {
    expect(code.querySelector("[data-member-id], [data-task-id]")).toBeNull();
  }

  const inlineMark = container.querySelector('mark[data-member-id="m1"]')!;
  expect(inlineMark).toHaveTextContent("@林青");
  fireEvent.click(inlineMark);
  expect(screen.queryByRole("dialog")).toBeNull();
  fireEvent.pointerEnter(inlineMark, { pointerType: "mouse", buttons: 0 });
  act(() => vi.advanceTimersByTime(300));
  const memberCard = screen.getByRole("dialog", { name: "成员预览 林青" });
  expect(memberCard).toHaveTextContent("前端架构");
  expect(memberCard).toHaveTextContent("codex");
  expect(within(memberCard).queryByRole("button")).toBeNull();
  expect(within(memberCard).queryByRole("link")).toBeNull();

  const taskNodes = container.querySelectorAll("[data-task-id]");
  expect([...taskNodes].map(el => [el.getAttribute("data-task-id"), el.textContent])).toEqual([
    ["t1", "#导出月报 CSV"],
    ["t2", "#修复 (v2) 接口！"],
    ["t3", "#导出月报"],
  ]);
  fireEvent.pointerLeave(inlineMark, { pointerType: "mouse" });
  fireEvent.pointerEnter(taskNodes[0], { pointerType: "mouse", buttons: 0 });
  act(() => vi.advanceTimersByTime(60));
  expect(screen.queryByRole("dialog", { name: "成员预览 林青" })).toBeNull();
  const taskCard = screen.getByRole("dialog", { name: "任务预览 导出月报 CSV" });
  expect(taskCard).toHaveTextContent("进行中");
  expect(taskCard).toHaveTextContent("校验所有汇总列与币种格式");
  expect(taskCard).toHaveTextContent("负责人 林青");
  expect(within(taskCard).queryByRole("button")).toBeNull();
  expect(within(taskCard).queryByRole("link")).toBeNull();

  const phishLink = screen.getByRole("link", { name: "https://safe.example/doc" });
  expect(phishLink).toHaveAttribute("href", "https://evil.test/login");
  expect(phishLink).toHaveAttribute("target", "_blank");
  fireEvent.pointerLeave(taskNodes[0], { pointerType: "mouse" });
  fireEvent.pointerEnter(phishLink, { pointerType: "mouse", buttons: 0 });
  act(() => vi.advanceTimersByTime(60));
  const linkCard = screen.getByRole("dialog", { name: "外部链接预览 evil.test" });
  expect(linkCard).toHaveTextContent("HTTPS");
  expect(linkCard).toHaveTextContent("/login");
  expect(linkCard).toHaveTextContent("显示域名（safe.example）与实际目标域名不一致");
  expect(within(linkCard).queryByRole("button")).toBeNull();
  expect(within(linkCard).queryByRole("link")).toBeNull();

  const httpLink = screen.getByRole("link", { name: "纯文本入口" });
  fireEvent.pointerLeave(phishLink, { pointerType: "mouse" });
  fireEvent.pointerEnter(httpLink, { pointerType: "mouse", buttons: 0 });
  act(() => vi.advanceTimersByTime(60));
  const httpCard = screen.getByRole("dialog", { name: "外部链接预览 legacy.example.org" });
  expect(httpCard).toHaveTextContent("HTTP");
  expect(httpCard).toHaveTextContent("未加密连接（http）");
  expect(httpCard).not.toHaveTextContent("不一致");

  const anchorLink = screen.getByRole("link", { name: "页内跳转" });
  expect(anchorLink.closest(".ui-hover-card-root")).toBeNull();
  const attachmentButton = screen.getByRole("button", { name: "附件.md" });
  expect(attachmentButton.closest(".ui-hover-card-root")).toBeNull();

  expect(fetchSpy).not.toHaveBeenCalled();
});

it("staticLinks 为 true 时不挂载任何 HoverCard，且未打开卡片时 MemberActivity 更新不击穿 MessageContent memo", () => {
  vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "Date"] });
  const scope = { project_id: "p1", channel_id: "c1" };
  const member: Member = {
    ...scope, id: "m1", name: "林青", role: "工程", status: "active", join_kind: "manual", created_at: "2026-12-01T00:00:00Z",
  };
  const names = recipientNames([member]);
  const membersMap = new Map([[member.id, member]]);
  const recipients = ["m1"];
  const references: MessageReference[] = [{ kind: "task", task_id: "t1", title: "核对样本" }];
  const tasksMap = new Map<string, Task>([["t1", { ...scope, id: "t1", title: "核对样本", status: "running", revision: 1, created_at: "2026-12-01T00:00:00Z" }]]);
  const onPreview = vi.fn();

  const staticView = render(
    <MessageContent
      content="查看 @林青 #核对样本 [外链](https://example.com/a)"
      path="/api/v1/projects/p1/channels/c1"
      recipients={recipients}
      names={names}
      references={references}
      members={membersMap}
      tasks={tasksMap}
      hoverPreviews
      staticLinks
    />,
  );
  expect(staticView.container.querySelector(".ui-hover-card-root")).toBeNull();
  staticView.unmount();

  const membersGetSpy = vi.spyOn(membersMap, "get");
  const tasksGetSpy = vi.spyOn(tasksMap, "get");
  let subtreeRenderCount = 0;
  const GuardedSubtree = memo(function GuardedSubtree() {
    return (
      <Profiler id="msg" onRender={() => { subtreeRenderCount += 1; }}>
        <MessageContent
          content="请 @林青 确认 #核对样本"
          path="/api/v1/projects/p1/channels/c1"
          onPreview={onPreview}
          recipients={recipients}
          names={names}
          references={references}
          members={membersMap}
          tasks={tasksMap}
          hoverPreviews
        />
      </Profiler>
    );
  });

  function Harness({ tick, offline }: { tick: number; offline: boolean }) {
    return (
      <MemberActivity runs={new Map()} fresh offline={offline} decisions={[]}>
        <span data-testid="tick">{tick}</span>
        <HoverCardGroup>
          <MessageContent
            content="请 @林青 确认 #核对样本"
            path="/api/v1/projects/p1/channels/c1"
            onPreview={onPreview}
            recipients={recipients}
            names={names}
            references={references}
            members={membersMap}
            tasks={tasksMap}
            hoverPreviews
          />
          <GuardedSubtree />
        </HoverCardGroup>
      </MemberActivity>
    );
  }

  const view = render(<Harness tick={0} offline={false} />);
  const initialMemberLookups = membersGetSpy.mock.calls.length;
  const initialTaskLookups = tasksGetSpy.mock.calls.length;
  expect(initialMemberLookups).toBeGreaterThan(0);
  expect(initialTaskLookups).toBeGreaterThan(0);
  expect(subtreeRenderCount).toBe(1);

  view.rerender(<Harness tick={1} offline={true} />);
  view.rerender(<Harness tick={2} offline={false} />);
  expect(membersGetSpy).toHaveBeenCalledTimes(initialMemberLookups);
  expect(tasksGetSpy).toHaveBeenCalledTimes(initialTaskLookups);
  expect(subtreeRenderCount).toBe(1);

  const mention = view.container.querySelector('mark[data-member-id="m1"]')!;
  fireEvent.pointerEnter(mention, { pointerType: "mouse", buttons: 0 });
  act(() => vi.advanceTimersByTime(300));
  expect(screen.getByRole("dialog", { name: "成员预览 林青" })).toHaveTextContent("空闲");
  view.rerender(<Harness tick={3} offline={true} />);
  expect(screen.getByRole("dialog", { name: "成员预览 林青" })).toHaveTextContent("连接中断，当前动作未知");
});

it("禁用外链时只允许预览同会话附件", () => {
  const path = "/api/v1/direct-chats/chat";
  const url = path + "/attachments/id/content";
  const onPreview = vi.fn();
  const content = "[外部链接](https://example.test) [其他会话](/api/v1/direct-chats/other/attachments/id/content) [文档](" + url + ")";
  render(<MessageContent staticLinks path={path} content={content} onPreview={onPreview} />);
  expect(screen.queryByRole("link")).toBeNull();
  expect(screen.getAllByRole("button")).toHaveLength(1);
  fireEvent.click(screen.getByRole("button", { name: "文档" }));
  expect(onPreview).toHaveBeenCalledWith({ url, name: "文档" });
});

it("预览链接时只解析实际地址和风险，保留原链接及关闭后的焦点", () => {
  const fetch = vi.fn();
  vi.stubGlobal("fetch", fetch);
  const href = "http://target.example/a?mode=read#intro";
  render(<MessageContent path="/channel" hoverPreviews content={`[https://shown.example/guide](${href})`} />);
  const link = screen.getByRole("link", { name: "https://shown.example/guide" });
  expect(link).toHaveAttribute("href", href);
  expect(link).toHaveAttribute("target", "_blank");
  const trigger = screen.getByRole("button", { name: "预览链接 target.example" });
  fireEvent.click(trigger, { detail: 1, clientX: 120, clientY: 200 });
  const dialog = screen.getByRole("dialog", { name: "链接预览" });
  expect(dialog).toHaveTextContent(href);
  expect(dialog).toHaveTextContent("显示域名（shown.example）与实际目标域名不一致");
  expect(dialog).toHaveTextContent("未加密连接");
  expect(within(dialog).getByRole("heading")).toHaveFocus();
  const open = within(dialog).getByRole("link", { name: "在新标签页打开" });
  expect(open).toHaveAttribute("href", href);
  expect(open).toHaveAttribute("rel", "noopener noreferrer");
  expect(open).toHaveAttribute("target", "_blank");
  expect(fetch).not.toHaveBeenCalled();
  fireEvent.click(within(dialog).getByRole("button", { name: "关闭预览" }));
  expect(dialog).not.toBeInTheDocument();
  expect(trigger).toHaveFocus();
});

it("仅在启用消息预览的有效网页链接旁提供预览入口", () => {
  const content = "[文档](https://example.test/guide) [页内](#section) [无效](javascript:alert)";
  const view = render(<MessageContent path="/channel" hoverPreviews content={content} />);
  expect(screen.getAllByRole("button", { name: /^预览链接/ })).toHaveLength(1);
  view.rerender(<MessageContent path="/channel" content={content} />);
  expect(screen.queryByRole("button", { name: /^预览链接/ })).toBeNull();
  view.rerender(<MessageContent path="/channel" hoverPreviews staticLinks content={content} />);
  expect(screen.queryByRole("button", { name: /^预览链接/ })).toBeNull();
});

it("方案内链接只读悬浮，后续章节仍能展开链接预览", () => {
  const content = "## 方案\n\n1. 参照[规范](https://example.test/plan)\n\n## 其他\n\n[参考](https://example.test/more)";
  render(<MessageContent path="/channel" discussion hoverPreviews content={content} />);
  const plan = within(screen.getByRole("region", { name: "方案" }));
  expect(plan.queryByRole("button")).toBeNull();
  const link = plan.getByRole("link", { name: "规范" });
  act(() => link.focus());
  expect(screen.getByRole("dialog", { name: "外部链接预览 example.test" })).toHaveTextContent("/plan");
  fireEvent.click(screen.getByRole("button", { name: "预览链接 example.test" }));
  expect(screen.getByRole("dialog", { name: "链接预览" })).toHaveTextContent("https://example.test/more");
});

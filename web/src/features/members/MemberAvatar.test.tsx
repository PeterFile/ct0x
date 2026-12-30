import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import type { Member } from "../../api/types";
import { holdDialogExit, stubDialogMethods } from "../../test/dialog";
import { ActiveAvatar, MemberAvatar, MemberProfileTrigger } from "./MemberAvatar";
import { MemberWork } from "./MemberWork";
import { chatNames } from "../chat/authorNames";
import { Avatar, MemberIdentities } from "../../Avatar";

stubDialogMethods();

afterEach(() => {
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

const member: Member = {
  project_id: "p", channel_id: "c", id: "profile-avatar", name: "小林", status: "active",
  join_kind: "manual", created_at: "2026-12-20T00:00:00Z",
};
const work = {
  revision: 1, readOnly: false, onEdit: vi.fn(), onMention: vi.fn(), onQuestion: vi.fn(),
  onTask: vi.fn(), onRun: vi.fn(), onHistory: vi.fn(), onRuns: vi.fn(),
};

it("资料卡保留完整长角色、配置和技能，收件人指向当前草稿，菜单先退回更多操作", () => {
  const role = "负责频道接话、澄清需求和协调成员。\n保留完整的协作和开工条件。";
  const profile = { ...member, role, provider_id: "pi", model: "local/long-model-code-for-testing",
    skills: ["归档", "归档", " 复核 ", "阅读", "图表", "", "撰写"] };
  const mention = vi.fn();
  render(<MemberWork value={{ ...work, onDocuments: vi.fn(), administratorId: member.id, recipientTarget: "讨论" }}>
    <MemberAvatar member={profile} onRecipient={mention} recipientTarget="核对原文" />
  </MemberWork>);
  fireEvent.click(screen.getByRole("button", { name: /成员头像 小林/ }));
  const card = within(screen.getByRole("menu", { name: /^小林/ }));
  expect(card.queryByRole("menuitem", { name: "Bot 文档" })).toBeNull();
  const recipient = card.getByRole("menuitem", { name: "设为「核对原文」的收件人" });
  expect(recipient).toHaveFocus();
  expect(card.getByText("管理员")).toBeVisible();
  expect(card.getByText("负责频道接话、澄清需求和协调成员。")).toBeVisible();
  fireEvent.click(card.getByRole("menuitem", { name: "完整角色" }));
  expect(card.getByText(/保留完整的协作和开工条件/)).toBeVisible();
  expect(card.getByText("pi")).toBeVisible();
  const model = card.getByRole("menuitem", { name: "模型 " + profile.model });
  fireEvent.click(model);
  expect(model).toHaveAttribute("aria-expanded", "true");
  const skills = card.getByRole("menuitem", { name: "技能 5" });
  expect(skills).toHaveAttribute("aria-expanded", "false");
  fireEvent.click(skills);
  expect(card.getAllByRole("listitem").map(el => el.textContent)).toEqual(["归档", "复核", "阅读", "图表", "撰写"]);
  const more = card.getByRole("menuitem", { name: "更多操作" });
  fireEvent.click(more);
  const menu = screen.getByRole("menu", { name: "小林的更多操作" });
  expect(within(menu).getByRole("menuitem", { name: "成员工作记录" })).toHaveFocus();
  fireEvent.keyDown(menu, { key: "Escape", isComposing: true });
  fireEvent.keyDown(menu, { key: "End", keyCode: 229 });
  expect(within(menu).getByRole("menuitem", { name: "成员工作记录" })).toHaveFocus();
  fireEvent.keyDown(menu, { key: "End" });
  expect(within(menu).getByRole("menuitem", { name: "Agent 运行日志" })).toHaveFocus();
  fireEvent.keyDown(menu, { key: "Escape" });
  expect(more).toHaveFocus();
  fireEvent.click(recipient);
  expect(mention).toHaveBeenCalledTimes(1);
});

it("Bot 资料卡可用方向键选择文档，打开后关闭菜单并归还焦点", () => {
  const onDocuments = vi.fn();
  render(<MemberWork value={{ ...work, onDocuments }}>
    <MemberAvatar member={{ ...member, bot_id: "bot-1" }} onRecipient={vi.fn()} />
  </MemberWork>);
  const trigger = screen.getByRole("button", { name: "成员头像 小林" });
  fireEvent.keyDown(trigger, { key: "ArrowDown" });
  const menu = screen.getByRole("menu", { name: "小林" });
  fireEvent.keyDown(menu, { key: "ArrowUp" });
  const documents = within(menu).getByRole("menuitem", { name: "Bot 文档" });
  expect(documents).toHaveFocus();
  expect(documents).toHaveAttribute("aria-haspopup", "dialog");
  fireEvent.click(documents);
  expect(onDocuments).toHaveBeenCalledExactlyOnceWith({ id: "bot-1", name: "小林" });
  expect(menu).not.toBeInTheDocument();
  expect(trigger).toHaveFocus();
});

it("同名 Bot 作者以短编号区分菜单和更多操作，打开工作记录仍使用原成员", () => {
  const owner = { ...member, id: "writer-123456", bot_id: "writer", role: "复核" };
  const peer = { ...member, id: "other-654321", bot_id: "other", role: "整理" };
  const members = [owner, peer];
  const onHistory = vi.fn();
  const onEdit = vi.fn();
  const author = chatNames(members).authors.get(owner.id);
  render(<MemberIdentities members={members}><MemberWork value={{ ...work, onHistory, onEdit }}>
    <MemberAvatar member={owner} author={author} onRecipient={vi.fn()} />
  </MemberWork></MemberIdentities>);
  const speaker = screen.getByRole("button", { name: "成员头像 小林 123456" });
  expect(speaker).toHaveAccessibleDescription("成员 writer-123456");
  fireEvent.click(speaker);
  const profile = screen.getByRole("menu", { name: "小林 123456" });
  expect(profile).toHaveAccessibleDescription("成员 writer-123456");
  fireEvent.click(within(profile).getByRole("menuitem", { name: "更多操作" }));
  expect(profile.querySelector(".profile-name-row")).toHaveTextContent(/^小林 123456$/);
  expect(profile.querySelector(".profile-header")!.outerHTML).not.toContain("复核");
  expect(profile.querySelector(".profile-role")).toHaveTextContent(/^复核$/);
  expect(within(profile).getByText("复核")).toBeVisible();
  const more = screen.getByRole("menu", { name: "小林 123456的更多操作" });
  expect(more).toHaveAccessibleDescription("成员 writer-123456");
  expect(more.outerHTML).not.toContain("复核");
  fireEvent.click(within(more).getByRole("menuitem", { name: "成员工作记录" }));
  expect(onHistory).toHaveBeenCalledExactlyOnceWith(owner);
  expect(speaker).toHaveFocus();
  fireEvent.click(speaker);
  const reopened = screen.getByRole("menu", { name: "小林 123456" });
  fireEvent.click(within(reopened).getByRole("menuitem", { name: "Agent 设置" }));
  expect(onEdit).toHaveBeenCalledExactlyOnceWith(owner.id);
  expect(speaker).toHaveFocus();
});

it("同名者已由职责区分时只显示一次，待答读取失败不能当作没有待答", () => {
  const profile = { ...member, role: "调研" };
  const other = { ...member, role: "复核", id: "other" };
  render(<MemberIdentities members={[profile, other]}><MemberWork value={{ ...work, decisionError: "没有权限" }}>
    <MemberAvatar member={profile} onRecipient={vi.fn()} />
  </MemberWork></MemberIdentities>);
  fireEvent.click(screen.getByRole("button", { name: "成员头像 小林 调研" }));
  const menu = screen.getByRole("menu", { name: "小林 调研" });
  expect(menu.textContent?.match(/调研/g)).toHaveLength(1);
  expect(within(menu).getByRole("alert")).toHaveTextContent("待答问题读取失败：没有权限");
});

it("资料卡可用方向键选中头像，编辑时保留单选和 Tab 导航，按 Esc 逐层返回", () => {
  render(<MemberWork value={work}><MemberAvatar member={member} onRecipient={vi.fn()} /></MemberWork>);
  const trigger = screen.getByRole("button", { name: "成员头像 小林" });
  fireEvent.keyDown(trigger, { key: "ArrowDown" });
  const menu = screen.getByRole("menu", { name: "小林" });
  const avatar = within(menu).getByRole("menuitem", { name: "更换头像" });
  expect(avatar).toHaveAttribute("data-tip", "换头像");
  expect(avatar).toHaveAttribute("aria-haspopup", "dialog");
  fireEvent.keyDown(menu, { key: "ArrowUp" });
  fireEvent.keyDown(menu, { key: "ArrowUp" });
  expect(avatar).toHaveFocus();
  fireEvent.click(avatar);
  const dialog = screen.getByRole("dialog", { name: "更换头像" });
  expect(dialog).toHaveAccessibleDescription("小林");
  expect(within(dialog).getByRole("heading")).toHaveTextContent("更换头像 小林");
  const shapes = within(dialog).getByRole("group", { name: "造型" });
  const selected = within(shapes).getByRole("radio", { checked: true });
  expect(selected).toHaveFocus();
  for (const key of ["ArrowUp", "ArrowDown", "Tab"]) {
    expect(fireEvent.keyDown(selected, { key })).toBe(true);
    expect(dialog).toBeVisible();
  }
  fireEvent.keyDown(selected, { key: "Escape" });
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(avatar).toHaveFocus();
  fireEvent.keyDown(avatar, { key: "Escape" });
  expect(screen.queryByRole("menu")).toBeNull();
  expect(trigger).toHaveFocus();
});

it("从头像选项拖到遮罩不会关闭，点遮罩只返回资料卡，退场期间可重新编辑", async () => {
  render(<MemberWork value={work}><MemberAvatar member={member} onRecipient={vi.fn()} /></MemberWork>);
  fireEvent.click(screen.getByRole("button", { name: "成员头像 小林" }));
  const trigger = screen.getByRole("menuitem", { name: "更换头像" });
  fireEvent.click(trigger);
  const first = screen.getByRole("dialog", { name: "更换头像" });
  const finish = holdDialogExit(first);
  const choice = within(first).getByRole("radio", { name: "南瓜" });
  fireEvent.pointerDown(choice);
  fireEvent.click(first, { detail: 1 });
  expect(first).toBeVisible();
  fireEvent.pointerDown(first);
  fireEvent.click(first, { detail: 1 });
  expect(first).toBeInTheDocument();
  expect(trigger).toHaveFocus();
  fireEvent.click(trigger);
  const next = screen.getByRole("dialog", { name: "更换头像" });
  fireEvent.click(within(next).getByRole("radio", { name: "花瓣" }));
  await act(async () => finish());
  expect(within(next).getByRole("radio", { name: "花瓣" })).toBeChecked();
  expect(screen.getByRole("menu", { name: "小林" })).toBeVisible();
});

it("轻触资料卡头像可以选择并保存造型，再次打开时保留选择", () => {
  render(<MemberWork value={work}><MemberAvatar member={member} onRecipient={vi.fn()} /></MemberWork>);
  fireEvent.click(screen.getByRole("button", { name: "成员头像 小林" }));
  const avatar = screen.getByRole("menuitem", { name: "更换头像" });
  fireEvent.pointerDown(avatar, { pointerType: "touch" });
  fireEvent.click(avatar);
  const shapes = screen.getByRole("group", { name: "造型" });
  const choice = within(shapes).getAllByRole("radio", { checked: false })[0];
  const name = choice.getAttribute("aria-label")!;
  fireEvent.pointerDown(choice, { pointerType: "touch" });
  fireEvent.click(choice);
  expect(choice).toBeChecked();
  fireEvent.click(screen.getByRole("button", { name: "保存头像" }));
  expect(avatar).toHaveFocus();
  fireEvent.click(avatar);
  expect(screen.getByRole("radio", { name })).toBeChecked();
  fireEvent.click(screen.getByRole("button", { name: "取消" }));
  expect(avatar).toHaveFocus();
  expect(work.onEdit).not.toHaveBeenCalled();
});

it.each([
  ["归档频道", { ...work, readOnly: true }, member],
  ["已退出成员", work, { ...member, status: "left" as const }],
  ["未开放编辑的视图", { ...work, onEdit: undefined }, member],
] as const)("%s 的资料卡只展示头像", (_, context, target) => {
  render(<MemberWork value={context}><MemberProfileTrigger member={target}>小林</MemberProfileTrigger></MemberWork>);
  fireEvent.click(screen.getByRole("button", { name: "查看成员 小林" }));
  const menu = screen.getByRole("menu", { name: "小林" });
  expect(within(menu).queryByRole("menuitem", { name: "更换头像" })).toBeNull();
});

it("头像按钮不弹出悬浮提示，悬停静态消息头像时激活动效并在离开后退回静态，触屏不激活", async () => {
  const pending = new Map<number, FrameRequestCallback>();
  let handle = 0;
  vi.stubGlobal("matchMedia", () => Object.assign(new EventTarget(), { matches: false }));
  vi.stubGlobal("requestAnimationFrame", (callback: FrameRequestCallback) => {
    pending.set(++handle, callback);
    return handle;
  });
  vi.stubGlobal("cancelAnimationFrame", (id: number) => pending.delete(id));

  const { container, unmount } = render(
    <MemberIdentities members={[member]}>
      <MemberWork value={work}>
        <div className="live-progress"><Avatar id={member.id} mood="working" /></div>
        <div className="message"><MemberAvatar member={member} size={36} onRecipient={vi.fn()} /></div>
        <ActiveAvatar member={member} id={member.id} name="小林" size={22} />
      </MemberWork>
    </MemberIdentities>,
  );

  const button = within(container.querySelector<HTMLElement>(".message")!).getByRole("button", { name: "成员头像 小林" });
  expect(button).not.toHaveAttribute("data-tip");
  expect(container.querySelector(".active-avatar")).not.toHaveAttribute("data-tip");
  expect(container.querySelector(".active-avatar")).toHaveAttribute("data-action", expect.stringContaining("小林"));

  const art = button.querySelector(".avatar-art")!;
  const progressArt = container.querySelector(".live-progress .avatar-art")!;
  await waitFor(() => expect(progressArt.querySelector(":scope > svg")).toBeInTheDocument());
  expect(art).not.toHaveAttribute("data-mood");
  expect(art.querySelector(":scope > svg")).toBeNull();

  fireEvent.pointerEnter(button, { pointerType: "touch", clientX: 20, clientY: 20 });
  fireEvent.pointerMove(button, { pointerType: "touch", clientX: 24, clientY: 20 });
  expect(art).not.toHaveAttribute("data-mood");
  expect(art.querySelector(":scope > svg")).toBeNull();

  fireEvent.pointerEnter(button, { pointerType: "mouse", clientX: 28, clientY: 16 });
  expect(art).toHaveAttribute("data-mood", "idle");
  await waitFor(() => expect(art.querySelector(":scope > svg")).toBeInTheDocument());
  expect(progressArt.querySelector(":scope > svg")).toBeNull();

  fireEvent.pointerLeave(button, { pointerType: "mouse" });
  expect(art).not.toHaveAttribute("data-mood");
  expect(art.querySelector(":scope > svg")).toBeNull();
  await waitFor(() => expect(progressArt.querySelector(":scope > svg")).toBeInTheDocument());

  unmount();
  expect(pending.size).toBe(0);
});

import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import type { Decision, Member, Message } from "../../api/types";
import { DecisionCard } from "../inbox/Inbox";
import { Chat } from "./Chat";
import { appendDraftAttachment } from "./draft";

const scope = { project_id: "project", channel_id: "channel", created_at: "2026-12-01T08:00:00Z" };
const path = "/api/v1/projects/project/channels/channel";
const file = { id: "file", markdown: `[样本.txt](${path}/attachments/file/content)` };
const member: Member = { ...scope, id: "m", name: "小林", role: "导出", join_kind: "manual", lifecycle: "permanent", status: "active" };
const question: Message = {
  ...scope, id: "q", source_kind: "member", sender_id: member.id, sequence: 1, content: "选哪种导出格式？",
};
const decision: Decision = {
  ...scope, id: "one", version: 3, kind: "decision", status: "open", relay: "origin_channel",
  source_message_id: question.id, author_member_id: member.id, owner_member_id: member.id,
  question: { text: question.content, items: [{ id: "format", kind: "single", text: question.content, options: [
    { id: "csv", label: "CSV" }, { id: "json", label: "JSON" },
  ] }] },
};
const input = () => screen.getByRole("textbox", { name: "消息" });
const change = (value: string) => fireEvent.change(input(), { target: { value } });
const reply = () => fireEvent.click(within(screen.getAllByRole("article")[0]).getByRole("button", { name: "回复" }));
const enter = () => fireEvent.keyDown(input(), { key: "Enter" });
const submit = () => screen.queryByRole("button", { name: "发送答复" });

afterEach(() => {
  localStorage.clear();
  vi.unstubAllGlobals();
});

function setup({ failOnce = false, items = [question] }: { failOnce?: boolean; items?: Message[] } = {}) {
  const writes: { url: string; body: unknown; key: string | null }[] = [];
  const onAnswer = vi.fn();
  vi.stubGlobal("fetch", vi.fn(async (url: string, init: RequestInit) => {
    if (init.method !== "POST") return Response.json({ items });
    const body = JSON.parse(String(init.body));
    writes.push({ url, body, key: new Headers(init.headers).get("Idempotency-Key") });
    if (failOnce && writes.length === 1) throw Error("断线");
    return Response.json(url.endsWith("/answer") ? { ...decision, status: "answered", answer_message_id: "answer" }
      : { message: { ...question, ...body, sender_id: "user", id: "sent", source_kind: "local_user_chat", sequence: 3 }, deliveries: [] });
  }));
  function view(...decisions: Decision[]) {
    return <Chat path={path} messageRevision={0} members={[member]} visible onDecision={vi.fn()} onAnswer={onAnswer}
      decisionsByMessage={new Map(decisions.map(item => [item.source_message_id, item]))}
      uploads={[]} onUpload={vi.fn()} onRetryUpload={vi.fn()} onRemoveUpload={vi.fn()} onOpenTask={vi.fn()} onSent={vi.fn()} />;
  }
  return { writes, onAnswer, view };
}

it.each([
  { edit: "第二条草稿", attach: false },
  { edit: "", attach: true },
  { edit: "第二条草稿", attach: true },
])("断线只重试原答复，保留后来编辑的文字「$edit」和附件状态 $attach", async ({ edit, attach }) => {
  const { view, writes, onAnswer } = setup({ failOnce: true });
  const mounted = render(view(decision));
  await screen.findByText(question.content);
  reply();
  const text = "另存为电子表格，日期按北京时间";
  change(text);
  expect(submit()).toBeEnabled();
  enter();
  await screen.findByRole("button", { name: "重试原答复" });
  mounted.rerender(view());
  if (edit) change(edit);
  if (attach) act(() => appendDraftAttachment(path, file));
  enter();
  await waitFor(() => expect(onAnswer).toHaveBeenCalledTimes(1));
  expect(writes).toHaveLength(2);
  expect(writes[0]).toEqual(writes[1]);
  expect(writes[0]).toMatchObject({
    url: "/api/v1/me/decisions/one/answer", body: { text, version: 3,
      chat_source: { project_id: "project", channel_id: "channel", message_id: "q" } },
  });
  expect(writes[1].body).not.toHaveProperty("attachment_ids");
  mounted.unmount();
  render(view());
  await screen.findByText(question.content);
  expect(input()).toHaveValue(edit || text);
  if (attach) expect(screen.getByRole("button", { name: "样本.txt" })).toBeVisible();
});

it.each([true, false])("附带文件的选择按普通消息发送，只保留主动引用（主动引用 %s）", async explicit => {
  const { view, writes, onAnswer } = setup();
  const mounted = render(view(decision));
  await screen.findByText(question.content);
  if (explicit) reply();
  change("我选 CSV");
  expect(submit()).toBeEnabled();
  act(() => appendDraftAttachment(path, file));
  mounted.unmount();
  render(view(decision));
  await screen.findByText(question.content);
  expect(submit()).toBeNull();
  expect(screen.getByRole("button", { name: "样本.txt" })).toBeVisible();
  enter();
  await waitFor(() => expect(input()).toHaveValue(""));
  expect(writes).toHaveLength(1);
  expect(writes[0]).toMatchObject({
    url: path + "/messages", body: { content: "我选 CSV\n\n" + file.markdown, attachment_ids: [file.id] },
  });
  if (explicit) expect(writes[0].body).toHaveProperty("reply_to_message_id", question.id);
  else expect(writes[0].body).not.toHaveProperty("reply_to_message_id");
  expect(onAnswer).not.toHaveBeenCalled();
});

it("引用答复只提交一次，同一频道的交接事项独立处理", async () => {
  const request = { ...question, id: "request", sequence: 2, content: "由谁接手？" };
  const handover: Decision = {
    ...decision, id: "handover", kind: "handover", source_message_id: request.id,
    question: { text: request.content, action: "handover_task" },
  };
  const { view, writes, onAnswer } = setup({ items: [question, request] });
  render(view(decision, handover));
  await screen.findByRole("button", { name: "到侧栏查看待决事项" });
  reply();
  change("我选 CSV");
  enter();
  await waitFor(() => expect(onAnswer).toHaveBeenCalledTimes(1));
  expect(writes).toHaveLength(1);
  expect(writes[0]).toMatchObject({ url: "/api/v1/me/decisions/one/answer", body: { text: "我选 CSV" } });
  expect(screen.getByRole("button", { name: "到侧栏查看待决事项" })).toBeEnabled();
});

it("只把唯一问题的完整选择识别为直答，用户可切回普通消息", async () => {
  const { view, writes } = setup();
  render(view(decision));
  await screen.findByText(question.content);
  for (const text of ["你更推荐 CSV 还是 JSON？", "我选 CSV 还是 JSON", "继续调查", "改用 CSV 会怎样？", "我选 CSV @小林"]) {
    change(text);
    expect(submit()).toBeNull();
  }
  change("我选 CSV");
  expect(submit()).toBeEnabled();
  fireEvent.click(screen.getByRole("button", { name: "作为普通消息" }));
  change("我选 CSV ");
  expect(submit()).toBeNull();
  enter();
  await waitFor(() => expect(writes).toHaveLength(1));
  expect(writes[0]).toMatchObject({ url: path + "/messages", body: { content: "我选 CSV" } });
  expect(writes[0].body).not.toHaveProperty("reply_to_message_id");
});

it.each([true, false])("负责人未分题时可在原消息作答（提供选项 %s）", async choice => {
  const { view, writes, onAnswer } = setup();
  const options = choice ? [{ label: "CSV" }, { label: "JSON" }] : undefined;
  render(view({ ...decision, question: { text: question.content, options } }));
  const message = within(await screen.findByRole("article"));
  if (choice) fireEvent.click(message.getByRole("radio", { name: "JSON" }));
  else fireEvent.change(message.getByRole("textbox", { name: "答复" }), { target: { value: "只保留标题" } });
  fireEvent.click(message.getByRole("button", { name: "提交答复" }));
  await waitFor(() => expect(onAnswer).toHaveBeenCalledOnce());
  expect(writes).toHaveLength(1);
  expect(writes[0].url).toBe("/api/v1/me/decisions/one/answer");
  expect(writes[0].body).toEqual(choice ? { version: 3, option_index: 1 } : { version: 3, text: "只保留标题" });
});

it("引用的题目更新或被他处作答时不能把旧草稿投给新版本或普通聊天", async () => {
  const { view, writes } = setup();
  const mounted = render(view(decision));
  await screen.findByText(question.content);
  reply();
  change("只保留标题");
  mounted.unmount();
  const restored = render(view({ ...decision, version: 4 }));
  await screen.findByText(question.content);
  expect(input()).toHaveValue("只保留标题");
  expect(submit()).toBeDisabled();
  enter();
  restored.rerender(view());
  expect(submit()).toBeDisabled();
  enter();
  expect(writes).toEqual([]);
});

it("并行同文、多题、过期、交接和其他频道的问题都不能靠未引用的文字自动作答", async () => {
  const { view } = setup();
  const mounted = render(view(decision, { ...decision, id: "other", source_message_id: "else" }));
  await screen.findByText(question.content);
  change("我选 CSV");
  expect(submit()).toBeNull();
  for (const other of [
    { ...decision, channel_id: "else" }, { ...decision, expires_at: "2020-01-01T00:00:00Z" },
    { ...decision, kind: "handover" as const },
    { ...decision, question: { ...decision.question, action: "handover_task" as const } },
    { ...decision, question: { ...decision.question, items: [...decision.question.items!, ...decision.question.items!] } },
  ]) {
    mounted.rerender(view(other));
    change("");
    change("我选 CSV");
    expect(submit()).toBeNull();
  }
});

it("话题已变时不猜答案，引用后可回答，指定收件人时保留正常投递", async () => {
  const { view } = setup({ items: [question, { ...question, id: "later", sequence: 2, content: "另一个话题" }] });
  const mounted = render(view(decision));
  await screen.findByText(question.content);
  change("我选 CSV");
  expect(submit()).toBeNull();
  reply();
  expect(submit()).toBeEnabled();
  mounted.rerender(view({ ...decision, question: { ...decision.question, action: "native_reply" } }));
  expect(submit()).toBeEnabled();
  change("@小林 我选 CSV");
  expect(submit()).toBeNull();
});

it("输入中更新同文选项时保留已关联的版本，不能改答新问题", async () => {
  const { view, writes } = setup();
  const mounted = render(view(decision));
  await screen.findByText(question.content);
  change("我选 CSV");
  expect(submit()).toBeEnabled();
  mounted.rerender(view(decision, { ...decision, id: "another", source_message_id: "later" }));
  expect(submit()).toBeDisabled();
  mounted.rerender(view({ ...decision, version: 4 }));
  change("我选 CSV。");
  expect(submit()).toBeDisabled();
  enter();
  expect(writes).toEqual([]);
  change("");
  expect(submit()).toBeNull();
});

it("从收件箱重试输入框原答复后只清除对应草稿", async () => {
  const { view, writes, onAnswer } = setup({ failOnce: true });
  const mounted = render(view(decision));
  await screen.findByText(question.content);
  reply();
  change("寄给 report@example.org");
  enter();
  await screen.findByRole("button", { name: "重试原答复" });
  mounted.unmount();
  const inbox = render(<DecisionCard decision={decision} onAnswer={onAnswer} />);
  fireEvent.click(screen.getByRole("button", { name: "重试原答复" }));
  await waitFor(() => expect(onAnswer).toHaveBeenCalledTimes(1));
  expect(writes[0]).toEqual(writes[1]);
  inbox.unmount();
  render(view());
  await screen.findByText(question.content);
  expect(input()).toHaveValue("");
});

it("问题卡待确认时输入框不能另发一份答复，重试原选项后保留输入框文字", async () => {
  const { view, writes, onAnswer } = setup({ failOnce: true });
  render(view(decision));
  fireEvent.click(await screen.findByRole("radio", { name: "CSV" }));
  fireEvent.click(screen.getByRole("button", { name: "提交答复" }));
  const retry = await screen.findByRole("button", { name: "重试原答复" });
  reply();
  change("第二条草稿");
  expect(submit()).toBeDisabled();
  enter();
  expect(writes).toHaveLength(1);
  fireEvent.click(retry);
  await waitFor(() => expect(onAnswer).toHaveBeenCalledTimes(1));
  expect(writes[1]).toEqual(writes[0]);
  expect(input()).toHaveValue("第二条草稿");
});

it("输入框作答成功只清除该版问题的卡片草稿", async () => {
  const { view, onAnswer } = setup();
  localStorage.setItem("aw:v1:answer:one:4", "另一个版本");
  render(view(decision));
  fireEvent.click(await screen.findByRole("radio", { name: "CSV" }));
  expect(localStorage.getItem("aw:v1:answer:one:3")).toBeTruthy();
  reply();
  change("另存为表格");
  enter();
  await waitFor(() => expect(onAnswer).toHaveBeenCalledTimes(1));
  expect(localStorage.getItem("aw:v1:answer:one:3")).toBeNull();
  expect(localStorage.getItem("aw:v1:answer:one:4")).toBe("另一个版本");
});

it("引用问题到期时，原卡和输入框同时停止接收答复，自动移除步骤预览", async () => {
  const pending = { ...decision, author_turn_id: "export" };
  const { view, writes } = setup({ items: [{ ...question, reply_steps: {
    turn_id: pending.author_turn_id, state: "succeeded", count: 1,
    tools: [{ index: 1, kind: "read", name: "读取列名", state: "succeeded" }],
  } }] });
  const mounted = render(view(pending));
  await screen.findByText(question.content);
  reply();
  change("导出表格");
  expect(submit()).toBeEnabled();
  vi.useFakeTimers();
  try {
    mounted.rerender(view({ ...pending, expires_at: new Date(Date.now() + 500).toISOString() }));
    const progress = screen.getByLabelText("回复步骤");
    expect(progress).toHaveTextContent("读取列名");
    expect(progress).toHaveTextContent("等待回答");
    act(() => vi.advanceTimersByTime(501));
    expect(screen.getByText(/问题已过期/)).toBeVisible();
    expect(progress).not.toHaveTextContent(/读取列名|等待回答/);
    expect(progress).toHaveTextContent("1 个步骤");
    expect(submit()).toBeDisabled();
    enter();
    expect(writes).toEqual([]);
    expect(input()).toHaveValue("导出表格");
  } finally { vi.useRealTimers(); }
});

it("输入与 CLI 选项相同的文字或引用确认卡只发送普通消息", async () => {
  const { view, writes, onAnswer } = setup();
  render(view({ ...decision, question: { text: "CLI 请求确认本次操作", permission: true, action: "native_reply",
    facts: "运行测试", options: [{ label: "拒绝本次" }, { label: "仅允许本次" }] } }));
  await screen.findByRole("button", { name: "仅允许本次" });
  change("我选仅允许本次");
  expect(submit()).toBeNull();
  reply();
  expect(submit()).toBeNull();
  enter();
  await waitFor(() => expect(input()).toHaveValue(""));
  expect(writes).toHaveLength(1);
  expect(writes[0]).toMatchObject({ url: path + "/messages", body: { content: "我选仅允许本次", reply_to_message_id: "q" } });
  expect(onAnswer).not.toHaveBeenCalled();
});

import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import type { Decision, Member, Message } from "../../api/types";
import { DecisionCard } from "../inbox/Inbox";
import { AnswerWorkspace } from "../inbox/AnswerWorkspace";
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

function setup({ failOnce = false, items = [question], receipt }: { failOnce?: boolean; items?: Message[]; receipt?: Partial<Decision> } = {}) {
  const writes: { url: string; body: unknown; key: string | null }[] = [];
  const onAnswer = vi.fn();
  vi.stubGlobal("fetch", vi.fn(async (url: string, init: RequestInit) => {
    if (init.method !== "POST") return Response.json({ items });
    const body = JSON.parse(String(init.body));
    writes.push({ url, body, key: new Headers(init.headers).get("Idempotency-Key") });
    if (failOnce && writes.length === 1) throw Error("断线");
    return Response.json(url.endsWith("/answer") ? { ...decision, status: "answered", answer_message_id: "answer", ...receipt }
      : { message: { ...question, ...body, sender_id: "user", id: "sent", source_kind: "local_user_chat", sequence: 3 }, deliveries: [] });
  }));
  function view(...decisions: Decision[]) {
    return <Chat path={path} messageRevision={0} members={[member]} visible onDecision={vi.fn()} onAnswer={onAnswer}
      decisionsByMessage={new Map(decisions.map(item => [item.source_message_id, item]))}
      uploads={[]} onUpload={vi.fn()} onRetryUpload={vi.fn()} onRemoveUpload={vi.fn()} onOpenTask={vi.fn()} onSent={vi.fn()} />;
  }
  return { writes, onAnswer, view };
}

it("主动答复与问题卡切换时只留一处提交，保留两种独立原稿和答复位置", async () => {
  const { view, writes, onAnswer } = setup();
  render(<AnswerWorkspace locate={vi.fn()}>{view(decision)}</AnswerWorkspace>);
  const row = within(await screen.findByRole("article"));
  fireEvent.click(row.getByRole("radio", { name: "JSON" }));
  reply();
  change("采用 CSV");
  expect(screen.getByText("将答复")).toBeVisible();
  expect(row.queryByRole("button", { name: "确认答复" })).toBeNull();
  expect(submit()).toBeEnabled();
  fireEvent.click(row.getByRole("button", { name: "在此作答" }));
  expect(row.getByRole("radio", { name: "JSON" })).toBeChecked();
  expect(submit()).toBeNull();
  expect(input()).toHaveValue("采用 CSV");
  enter();
  expect(writes).toHaveLength(0);
  fireEvent.click(screen.getByRole("button", { name: "在此作答" }));
  expect(input()).toHaveFocus();
  expect(row.queryByRole("radio")).toBeNull();
  expect(writes).toHaveLength(0);
  expect(submit()).toBeEnabled();
  enter();
  enter();
  await waitFor(() => expect(onAnswer).toHaveBeenCalledOnce());
  expect(row.getByText(/答复已保存/)).toBeVisible();
  expect(writes).toHaveLength(1);
  expect(writes[0].body).toMatchObject({ text: "采用 CSV", version: 3, chat_source: { message_id: "q" } });
});

it("自动匹配切到普通消息时解除题目，手动回复保留引用，取消仅移除引用并还焦", async () => {
  const { view, writes } = setup();
  render(<AnswerWorkspace locate={vi.fn()}>{view(decision)}</AnswerWorkspace>);
  const row = within(await screen.findByRole("article"));
  change("我选 CSV");
  expect(row.queryByRole("radio")).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "作为普通消息" }));
  expect(input()).toHaveFocus();
  expect(screen.queryByRole("button", { name: "取消引用" })).toBeNull();
  expect(row.getByRole("radio", { name: "CSV" })).toBeVisible();
  reply();
  fireEvent.click(screen.getByRole("button", { name: "作为普通消息" }));
  expect(input()).toHaveFocus();
  expect(screen.getByRole("button", { name: /回复 小林/ })).toBeVisible();
  fireEvent.click(screen.getByRole("button", { name: "取消引用" }));
  expect(input()).toHaveFocus();
  expect(input()).toHaveValue("我选 CSV");
  expect(submit()).toBeNull();
  expect(writes).toHaveLength(0);
});

it.each([{ id: "other" }, { version: 4 }, { channel_id: "else" }, { subarea_id: "area" },
  { source_message_id: "other" }, { status: "open" as const }])("答复与原题不符时保留草稿且不宣布成功 %o", async receipt => {
  const { view, onAnswer, writes } = setup({ receipt });
  render(view(decision));
  await screen.findByRole("article");
  reply();
  change("继续核对原题");
  enter();
  expect(await screen.findByText("服务尚未确认作答。")).toBeVisible();
  expect(input()).toHaveValue("继续核对原题");
  expect(screen.queryByRole("button", { name: "重试原答复" })).toBeNull();
  expect(writes).toHaveLength(1);
  expect(onAnswer).not.toHaveBeenCalled();
});

it("原答复待确认时只留一个重试位置，能核对原题，到期不可继续提交", async () => {
  const { view, writes } = setup({ failOnce: true });
  const content = (item: Decision) => <AnswerWorkspace locate={vi.fn()}>{view(item)}</AnswerWorkspace>;
  const mounted = render(content(decision));
  await screen.findByRole("article");
  reply();
  change("原稿");
  enter();
  await screen.findByText("待确认的原答复");
  expect(screen.getAllByRole("button", { name: "重试原答复" })).toHaveLength(1);
  expect(screen.getByRole("button", { name: question.content })).toBeVisible();
  change("稍后提交的另一份");
  mounted.rerender(content({ ...decision, expires_at: "2020-01-01T00:00:00Z" }));
  expect(screen.getByText(/原题已过期/)).toBeVisible();
  expect(screen.getByRole("button", { name: "重试原答复" })).toBeDisabled();
  enter();
  expect(writes).toHaveLength(1);
  expect(input()).toHaveValue("稍后提交的另一份");
});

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
  fireEvent.click(message.getByRole("button", { name: "确认答复" }));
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
  fireEvent.click(screen.getByRole("button", { name: "确认答复" }));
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

it("其他入口已经提交时保留本栏正文，刷新前不能再答同一题", async () => {
  const { view, writes, onAnswer } = setup();
  render(<AnswerWorkspace locate={vi.fn()}>{view(decision)}</AnswerWorkspace>);
  const row = within(await screen.findByRole("article"));
  reply();
  change("才写了一半");
  fireEvent.click(row.getByRole("button", { name: "在此作答" }));
  fireEvent.click(row.getByRole("radio", { name: "CSV" }));
  fireEvent.click(row.getByRole("button", { name: "确认答复" }));
  await waitFor(() => expect(onAnswer).toHaveBeenCalledOnce());
  expect(screen.getByText("原题已答复，草稿已保留。")).toBeVisible();
  expect(submit()).toBeDisabled();
  enter();
  expect(writes).toHaveLength(1);
  fireEvent.click(screen.getByRole("button", { name: "作为普通消息" }));
  expect(input()).toHaveValue("才写了一半");
  expect(screen.getByRole("button", { name: "发送" })).toBeEnabled();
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

it.each([false, true])("委派目标与待答问题冲突时按显式选择发送并清空对应草稿，主动回复 %s", async explicit => {
  const area = { subarea_id: "task", task_id: "task" };
  const { view, writes } = setup({ items: [{ ...question, ...area }], receipt: area });
  const runTargets = { items: [{ task_id: area.task_id, turn_id: "delegation", member_id: member.id,
    state: "running" as const, delegated: true, steerable: true }], retry: vi.fn(), loading: false, failed: false };
  render(<Chat {...view({ ...decision, ...area }).props} subareaId={area.subarea_id} runTargets={runTargets} />);
  await screen.findByRole("article");
  fireEvent.change(screen.getByRole("combobox", { name: "消息目标" }), { target: { value: "delegation" } });
  if (explicit) reply();
  change("我选择 CSV");
  enter();
  await waitFor(() => expect(writes).toHaveLength(1));
  expect(writes[0].url).toBe(explicit ? "/api/v1/me/decisions/one/answer" : path + "/messages");
  expect(writes[0].body).toEqual(explicit
    ? { version: 3, text: "我选择 CSV", chat_source: { project_id: "project", channel_id: "channel", subarea_id: "task", message_id: "q" } }
    : { content: "我选择 CSV", subarea_id: "task", queue_turn_id: "delegation" });
  await waitFor(() => expect(input()).toHaveValue(""));
});

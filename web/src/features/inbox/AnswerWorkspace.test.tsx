import { fireEvent, render, screen, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import type { Decision } from "../../api/types";
import { AnswerWorkspace } from "./AnswerWorkspace";
import { DecisionCard } from "./Inbox";

const item: Decision = {
  id: "chart", project_id: "p", channel_id: "c", status: "open", version: 1, source_message_id: "m",
  author_member_id: "member", kind: "decision", relay: "origin_channel", created_at: "2026-12-01T00:00:00Z",
  question: { text: "图表放哪里？", options: [{ label: "正文" }, { label: "附录" }] },
};
const other = { ...item, id: "topic", source_message_id: "m2", subarea_id: "area" };
const locate = vi.fn();
const send = vi.fn();
const answer = vi.fn();
const inputs = { onAnswer: answer, request: send };

afterEach(() => { localStorage.clear(); vi.resetAllMocks(); });

function panes(showList: boolean, overlay = false) {
  return <AnswerWorkspace locate={locate}>
    <div data-testid="chat"><DecisionCard {...inputs} place="channel" decision={item} inline /></div>
    {showList && <div data-testid="list">
      <DecisionCard {...inputs} decision={item} place="list" />
      <DecisionCard {...inputs} decision={other} place="list" />
    </div>}
    {overlay && <div data-testid="dialog"><DecisionCard {...inputs} decision={item} place="inbox" /></div>}
  </AnswerWorkspace>;
}

it("展开列表和定位不抢编辑，手动切换同版选择与补充，另一道同名题保留独立草稿", () => {
  const view = render(panes(false));
  const chat = within(screen.getByTestId("chat"));
  fireEvent.click(chat.getByRole("radio", { name: "正文" }));
  fireEvent.change(chat.getByRole("textbox"), { target: { value: "保留图注" } });
  view.rerender(panes(true));
  const list = within(screen.getByTestId("list"));
  const [chart, topic] = list.getAllByRole("article").map(el => within(el));
  expect(list.queryByRole("textbox")).toBeNull();
  expect(chart.getByText("正文 · 未提交")).toBeVisible();
  fireEvent.click(chart.getByRole("button", { name: "定位原题" }));
  expect(locate).toHaveBeenCalledWith(item);
  expect(chat.getByRole("textbox")).toHaveValue("保留图注");
  fireEvent.click(chart.getByRole("button", { name: "在此作答" }));
  expect(chart.getByRole("radio", { name: "正文" })).toBeChecked();
  expect(chart.getByRole("textbox")).toHaveValue("保留图注");
  expect(chat.queryByRole("textbox")).toBeNull();
  fireEvent.click(topic.getByRole("button", { name: "作答" }));
  expect(topic.getByRole("textbox")).toHaveValue("");
  fireEvent.change(topic.getByRole("textbox"), { target: { value: "另一处" } });
  fireEvent.click(chat.getByRole("button", { name: "作答" }));
  expect(chat.getByRole("textbox")).toHaveValue("保留图注");
  expect(screen.getAllByRole("button", { name: "提交答复" })).toHaveLength(1);
  expect(send).not.toHaveBeenCalled();
});

it("弹窗前景接续后关闭，原位置恢复，唯一回执同步到其他入口", async () => {
  const view = render(panes(true));
  const chat = within(screen.getByTestId("chat"));
  fireEvent.change(chat.getByRole("textbox"), { target: { value: "图一" } });
  view.rerender(panes(true, true));
  const dialog = within(screen.getByTestId("dialog"));
  expect(chat.queryByRole("textbox")).toBeNull();
  expect(dialog.getByRole("textbox")).toHaveValue("图一");
  fireEvent.change(dialog.getByRole("textbox"), { target: { value: "图二" } });
  view.rerender(panes(true));
  expect(chat.getByRole("textbox")).toHaveValue("图二");
  send.mockResolvedValueOnce({ ...item, status: "answered", answer_text: "图二" });
  fireEvent.click(chat.getByRole("button", { name: "提交答复" }));
  await chat.findByText("答复已保存 · 图二");
  expect(within(screen.getByTestId("list")).getByText("答复已保存 · 图二")).toBeVisible();
  expect(answer).toHaveBeenCalledTimes(1);
  expect(send).toHaveBeenCalledWith("/api/v1/me/decisions/chart/answer", expect.objectContaining({ body: { version: 1, text: "图二" } }));
});

it("不把另一版本回执当作本次已保存", async () => {
  render(panes(true));
  send.mockResolvedValueOnce({ ...item, status: "answered", version: 2 });
  fireEvent.change(screen.getByRole("textbox"), { target: { value: "保留" } });
  fireEvent.click(screen.getByRole("button", { name: "提交答复" }));
  expect(await screen.findByRole("alert")).toHaveTextContent("服务尚未确认作答");
  expect(screen.getByRole("textbox")).toHaveValue("保留");
  expect(answer).not.toHaveBeenCalled();
});

import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import { ApiError, type ApiRequest } from "../../api/client";
import { useArtifactNotes } from "./useArtifactNotes";
import type { ArtifactVersion } from "./preview";
import type { Note, NoteAction } from "./notes";

const version: ArtifactVersion = {
  project_id: "project", channel_id: "sales", id: "v1", artifact_id: "report", path: "说明.md",
  run_id: "r1", member_id: "editor", created_at: "2026-01-01T00:00:00Z", source: "native", version: 1, size: 56,
};

const note: Note = {
  id: "first", revision: 1, version_id: "v1", artifact_id: "report", version, created_at: version.created_at,
  updated_at: version.created_at, body: "分列退款", state: "draft", anchor: { kind: "line", label: "第 13 行", line: 13 },
};
const second = { ...note, id: "second", version_id: "table", artifact_id: "sales", body: "核对公式",
  version: { ...version, path: "订单.xlsx", id: "table", artifact_id: "sales" } };

function Work({ request, open, latest = version, revision, access }: {
  request: ApiRequest; revision?: number; access?: number; open?: () => void; latest?: ArtifactVersion;
}) {
  const notes = useArtifactNotes({ projectID: "project", version: latest, compare: version, turnRevision: revision, access, request, onOpen: open ?? vi.fn() });
  return <>
    {notes.toolbar}
    <button onClick={() => notes.preview.onAnnotate(note.anchor, "v1")}>标注文段</button>
    {notes.panel}
    <button onClick={() => notes.preview.onLocation?.("original")}>原版标记可见</button>
    <output>{notes.preview.focus?.anchor.label}</output>
  </>;
}

function setup(items: Note[], send: (body: NoteAction) => Promise<unknown>, latest = version) {
  const writes: NoteAction[] = [];
  const request: ApiRequest = async <T,>(path: string, options?: Parameters<ApiRequest>[1]) => {
    if (options?.method === "POST") {
      expect(path).toBe("/api/v1/projects/project/artifacts/notes");
      writes.push(options.body as NoteAction);
      return await send(options.body as NoteAction) as T;
    }
    return { items, next_cursor: "" } as T;
  };
  const open = vi.fn();
  const tree = render(<Work request={request} open={open} latest={latest} />);
  return { writes, open, tree, request };
}

const click = (name: string | RegExp) => fireEvent.click(screen.getByRole("button", { name }));

it("记录比较中实际审阅的旧版本，输入法确认不发送，重开仍能看见草稿", async () => {
  const list: Note[] = [];
  const { writes, tree, request } = setup(list, async () => {
    list.push(note);
    return { items: [note] };
  }, { ...version, id: "v3", version: 3 });
  click("标注文段");
  const field = screen.getByRole("textbox", { name: "修改意见" });
  fireEvent.change(field, { target: { value: note.body } });
  fireEvent.keyDown(field, { key: "Enter", isComposing: true });
  expect(writes).toHaveLength(0);
  click("保存草稿");
  await screen.findByText("已保存草稿");
  expect(writes).toEqual([{ action: "create", version_id: "v1", body: note.body, anchor: note.anchor }]);
  tree.unmount();
  render(<Work request={request} />);
  click(/^意见/);
  await screen.findByText(note.body);
  expect(writes).toHaveLength(1);
});

it("跨文件仅提交勾选项，连续点击只请求一次，网络结果不明时仍能核对", async () => {
  let reject!: (error: Error) => void;
  const { writes } = setup([note, second, { ...note, body: "保留意见", id: "other" }], () =>
    new Promise((_, fail) => { reject = fail; }));
  click(/^意见/);
  await screen.findByText(note.body);
  fireEvent.click(screen.getByLabelText("选择意见 分列退款"));
  fireEvent.change(screen.getByLabelText("筛选意见"), { target: { value: "draft" } });
  fireEvent.click(screen.getByLabelText("选择意见 核对公式"));
  fireEvent.change(screen.getByRole("textbox"), { target: { value: "以自然日统计" } });
  click("提交返工");
  click("提交返工");
  expect(writes).toEqual([{ action: "submit", items: [{ id: "first", revision: 1 },
    { id: "second", revision: 1 }], instruction: "以自然日统计" }]);
  await act(async () => reject(new ApiError(0, { code: "unavailable", message: "结果未知" })));
  expect(screen.getByRole("alert")).toHaveTextContent("结果未知");
  expect(screen.getByText("保留意见")).toBeVisible();
  expect(screen.getByRole("textbox")).toHaveValue("以自然日统计");
});

it("未定位时保留原版入口，报改不等于解决，用户可以批量解决", async () => {
  const items: Note[] = [note, second].map(n => ({ ...n, state: "reported", result_version_id: "v3" }));
  const { writes, open } = setup(items, async () => ({ items }), { ...version, version: 3, id: "v3" });
  click(/^意见/);
  await screen.findByText("已修改，待复核");
  click("在当前版定位");
  expect(screen.getByRole("button", { name: /位置待核对/ })).toBeVisible();
  expect(open).toHaveBeenCalledExactlyOnceWith("v3");
  click(/位置待核对/);
  expect(open).toHaveBeenCalledWith("v1");
  click(/^意见/);
  click("比较修改结果");
  expect(open).toHaveBeenCalledWith("v3", "v1");
  click("原版标记可见");
  expect(screen.getByRole("button", { name: "查看原版" })).toBeVisible();
  expect(screen.queryByText(/位置待核对/)).toBeNull();
  expect(writes).toHaveLength(0);
  click(/^意见/);
  fireEvent.change(screen.getByLabelText("筛选意见"), { target: { value: "pending" } });
  expect(within(screen.getByLabelText("审阅意见")).getAllByRole("article")).toHaveLength(2);
  click("全选当前列表");
  click("标记已解决");
  await waitFor(() => expect(writes).toEqual([{ action: "resolve", items: [
    { id: "first", revision: 1 }, { id: "second", revision: 1 },
  ] }]));
});

it("只允许用原意见关联的返工稿跨任务槽比较", async () => {
  const original = { ...version, source: "task", task_id: "task", path: "delegation-a/稿件.md" };
  const result = { ...original, id: "owner-version", path: "owner-b/稿件.md", artifact_id: "replacement" };
  const request: ApiRequest = vi.fn().mockResolvedValue({ items: [
    { ...note, version: original, state: "reported", result_version_id: result.id },
  ] });
  function Review({ after }: { after: ArtifactVersion }) {
    const notes = useArtifactNotes({ request, projectID: "project", version: after, compare: original, onOpen: vi.fn() });
    return <>{notes.toolbar}{notes.panel}<output>{notes.relatedResult ? "关联结果" : "独立成果"}</output></>;
  }
  const view = render(<Review after={result} />);
  click(/^意见/);
  fireEvent.change(screen.getByLabelText("筛选意见"), { target: { value: "pending" } });
  await screen.findByText("比较修改结果");
  expect(screen.getByText("独立成果")).toBeVisible();
  click("比较修改结果");
  expect(screen.getByText("关联结果")).toBeVisible();
  for (const after of [{ ...result, task_id: "other" }, { ...result, id: "unrelated" }, { ...result, source: "native" }]) {
    view.rerender(<Review after={after} />);
    expect(screen.getByText("独立成果")).toBeVisible();
  }
});

it("保存草稿时切换批注目标，迟到的回执保留新编辑器", async () => {
  let finish!: () => void;
  const { writes } = setup([], () => new Promise(resolve => { finish = () => resolve({ items: [note] }); }));
  click("批注文件");
  fireEvent.change(screen.getByRole("textbox", { name: "修改意见" }), { target: { value: "第一项" } });
  click("保存草稿");
  click("标注文段");
  await act(async () => finish());
  expect(screen.getByRole("textbox", { name: "修改意见" })).toHaveValue("");
  expect(screen.getByText("第 13 行")).toBeVisible();
  expect(writes).toHaveLength(1);
});

it("另起意见和切换未保存编辑时保留每条输入", async () => {
  setup([], async () => ({ items: [] }));
  click("批注文件");
  const editor = () => screen.getByRole("textbox", { name: "修改意见" });
  fireEvent.change(editor(), { target: { value: "统一金额单位" } });
  click("标注文段");
  fireEvent.change(editor(), { target: { value: "在此注明币种" } });
  click(/切换未保存意见/);
  expect(editor()).toHaveValue("统一金额单位");
  click(/切换未保存意见/);
  expect(editor()).toHaveValue("在此注明币种");
});

function reconnect(items: Note[] = []) {
  const list = vi.fn().mockResolvedValue({ items });
  const source = vi.fn().mockResolvedValue(version);
  const write = vi.fn();
  const request: ApiRequest = (path, options) => {
    if (options?.method && options.method !== "GET") return write(options);
    if (path === "/api/v1/projects/project/artifacts/versions/v1") return source();
    return list();
  };
  const latest = { ...version, id: "v3", version: 3 };
  const view = (access: number) => <Work request={request} latest={latest} access={access} />;
  const tree = render(view(1));
  return { list, source, write, refresh: (access: number) => tree.rerender(view(access)) };
}

it("重连时隐藏未保存意见，原版本仍可读才恢复输入", async () => {
  const { source, write, refresh } = reconnect();
  click("标注文段");
  fireEvent.change(screen.getByRole("textbox"), { target: { value: "保留原版修改" } });
  let finish!: () => void;
  source.mockImplementationOnce(() => new Promise(resolve => { finish = () => resolve(version); }));
  await act(async () => refresh(2));
  expect(source).toHaveBeenCalled();
  expect(screen.queryByRole("textbox")).toBeNull();
  expect(screen.queryByRole("button", { name: "保存草稿" })).toBeNull();
  await act(async () => finish());
  expect(await screen.findByRole("textbox")).toHaveValue("保留原版修改");
  expect(screen.getByText("说明.md · v1")).toBeVisible();
  source.mockRejectedValue(new ApiError(403, { code: "forbidden", message: "禁止访问" }));
  await act(async () => refresh(3));
  expect(screen.queryByRole("textbox")).toBeNull();
  expect(write).not.toHaveBeenCalled();
});

it.each([{ project_id: "other" }, { id: "v2" }])("重连读到不匹配的版本 %j 时不显示旧输入", async mismatch => {
  const { source, write, refresh } = reconnect();
  click("标注文段");
  fireEvent.change(screen.getByRole("textbox"), { target: { value: "仅限原项目" } });
  source.mockResolvedValue({ ...version, ...mismatch });
  await act(async () => refresh(2));
  expect(source).toHaveBeenCalled();
  expect(screen.queryByRole("textbox")).toBeNull();
  expect(write).not.toHaveBeenCalled();
});

it("重连后核对原批次再恢复勾选和整体要求，部分修订变化时不沿用原要求", async () => {
  const { list, write, refresh } = reconnect([note, second]);
  click(/^意见/);
  await screen.findByText(note.body);
  fireEvent.change(screen.getByLabelText("筛选意见"), { target: { value: "draft" } });
  click("全选当前列表");
  fireEvent.change(screen.getByRole("textbox"), { target: { value: "两条一并核对" } });
  refresh(2);
  expect(screen.queryByRole("textbox")).toBeNull();
  expect(screen.queryByRole("button", { name: "提交返工" })).toBeNull();
  expect(await screen.findByRole("textbox")).toHaveValue("两条一并核对");
  expect(screen.getByLabelText("选择意见 分列退款")).toBeChecked();
  expect(screen.getByLabelText("选择意见 核对公式")).toBeChecked();
  list.mockResolvedValue({ items: [note, { ...second, revision: 2, body: "新公式" }] });
  refresh(3);
  expect(await screen.findByLabelText("选择意见 新公式")).not.toBeChecked();
  expect(screen.queryByDisplayValue("两条一并核对")).toBeNull();
  click("全选当前列表");
  fireEvent.change(screen.getByRole("textbox"), { target: { value: "只在当前项目可见" } });
  list.mockRejectedValue(new ApiError(403, { code: "forbidden", message: "禁止访问" }));
  await act(async () => refresh(4));
  expect(screen.queryByRole("checkbox")).toBeNull();
  expect(screen.queryByRole("textbox")).toBeNull();
  expect(write).not.toHaveBeenCalled();
});

it("筛选到另一批次时不会在列表外解决意见", async () => {
  const items: Note[] = [note, second].map(n => ({ ...n, state: "reported", batch_id: n.id }));
  const { writes } = setup(items, async () => ({ items }));
  click(/^意见/);
  fireEvent.change(screen.getByLabelText("筛选意见"), { target: { value: "pending" } });
  fireEvent.click(await screen.findByLabelText("选择意见 分列退款"));
  const row = screen.getAllByRole("article").find(n => n.textContent?.includes("核对公式"))!;
  fireEvent.click(within(row).getByRole("button", { name: "同批意见" }));
  fireEvent.click(screen.getByLabelText("选择意见 核对公式"));
  expect(screen.getByText("其中 1 条在当前列表外")).toBeVisible();
  expect(screen.getByRole("button", { name: "标记已解决" })).toBeDisabled();
  click("只保留列表内");
  click("标记已解决");
  await waitFor(() => expect(writes).toEqual([{ action: "resolve", items: [{ id: "second", revision: 1 }] }]));
});

it("展开意见时跟随返工进度，收起后停止刷新", async () => {
  const pending = { ...note, state: "submitted" };
  const request = vi.fn().mockResolvedValue({ items: [pending] });
  const tree = render(<Work request={request} revision={1} />);
  click(/^意见/);
  await screen.findByText(note.body);
  request.mockResolvedValue({ items: [{ ...pending, state: "reported", revision: 3 }] });
  tree.rerender(<Work request={request} revision={2} />);
  await screen.findByText("已修改，待复核");
  request.mockResolvedValue({ items: [pending] });
  click("刷新");
  await waitFor(() => expect(screen.queryByText("已修改，待复核")).toBeNull());
  click("收起意见");
  request.mockClear();
  tree.rerender(<Work request={request} revision={3} />);
  expect(request).not.toHaveBeenCalled();
});

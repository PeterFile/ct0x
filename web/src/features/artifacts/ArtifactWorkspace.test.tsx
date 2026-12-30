import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { ApiError, type ApiRequest } from "../../api/client";
import { stubDialogMethods } from "../../test/dialog";
import type { ArtifactVersion, PreviewProps } from "./preview";
import ArtifactWorkspace from "./ArtifactWorkspace";
import { ArtifactLink, ArtifactNavigation } from "./ArtifactNavigation";

stubDialogMethods();

vi.mock("./ArtifactPreview", () => ({
  default: ({ version, url, compare, resourceURL }: PreviewProps) => (
    <article aria-label="预览内容">
      {compare && <span>{compare.url}</span>}
      <span>{url}</span>
      {version.resources?.length && <span>{resourceURL(version.resources[0].path)}</span>}
    </article>
  ),
}));

vi.mock("./useArtifactNotes", () => ({
  useArtifactNotes: () => ({ unresolved: new Set(["article"]), open: false, preview: { onAnnotate: vi.fn() } }),
}));

const target = { project_id: "project" };
const base = "/api/v1/projects/project/artifacts";
const scope = { ...target, channel_id: "chat", run_id: "run", file_key: "file" };
const article = (version: number): ArtifactVersion => ({
  ...scope, version, id: "v" + version, artifact_id: "article", path: "文稿/月报.md", member_id: "writer",
  member_name: "青松", task_id: "review", task_title: "修改月报", repository_id: "repo", repository_name: "文稿库",
  trigger_message_id: "user", reply_message_id: "answer", source: "native", size: 256,
  created_at: "2026-12-14T12:00:00Z", resources: [{ path: "文稿/图 1.png", size: 100 }],
});

const items: ArtifactVersion[] = [
  article(4),
  { ...article(3), artifact_id: "second", id: "p2", repository_id: "other", repository_name: "其他库", file_key: "f2" },
  { ...article(3), artifact_id: "poster", id: "poster", path: "海报.png", file_key: "f3" },
  { ...article(3), artifact_id: "research", id: "draft", private: true, path: "调研.md", file_key: "f4" },
];

function respond(path: string) {
  const params = new URL(path, "http://localhost").searchParams;
  if (path.startsWith(base + "/versions/")) return article(Number(path.at(-1)));
  if (params.has("artifact_id")) return { items: [article(4), article(3), article(2), article(1)] };
  return { items: items.filter(item => !params.has("file_key") || item.file_key === params.get("file_key")) };
}

function setup(reply = (path: string): unknown => respond(path), initial = target) {
  const load = vi.fn(async (path: string) => reply(path));
  const request = load as ApiRequest;
  const jump = vi.fn();
  const props = { target: initial, trigger: null, request, onJump: jump, onClose: vi.fn(), revision: 1, access: 1 };
  const view = render(<ArtifactWorkspace {...props} />);
  return { load, jump, refresh: () => view.rerender(<ArtifactWorkspace {...props} access={2} />) };
}

const button = (name: string | RegExp) => screen.getByRole("button", { name });
const preview = () => screen.findByRole("article", { name: "预览内容" });

describe("项目产物", () => {
  it("keeps task material separate and finds the right lineage among matching names", async () => {
    const { load } = setup();
    await screen.findByText("海报.png");
    expect(screen.getAllByText("月报.md")).toHaveLength(2);
    expect(screen.queryByText("调研.md")).toBeNull();
    fireEvent.click(button(/任务材料/));
    expect(screen.getByText("调研.md")).toBeVisible();
    fireEvent.click(button("查看全部"));
    fireEvent.change(screen.getByLabelText("文件类型"), { target: { value: "image" } });
    expect(screen.queryByText("月报.md")).toBeNull();
    fireEvent.click(button("查看全部"));
    fireEvent.click(button("未解决批注"));
    expect(button(/文稿库/)).toBeVisible();
    expect(screen.queryByText(/其他库/)).toBeNull();
    fireEvent.change(screen.getByRole("searchbox"), { target: { value: "年度报告" } });
    await waitFor(() => expect(load.mock.calls.some(([path]) => path.includes(encodeURIComponent("年度报告")))).toBe(true));
    expect(load.mock.calls.every(([path]) => !path.includes("/versions/"))).toBe(true);
  });

  it("loads the selected run and file, arbitrary versions and their pinned resources with source links", async () => {
    const { load, jump } = setup(undefined, scope);
    expect(await preview()).toHaveTextContent("/versions/v4/content");
    expect(load.mock.calls[0][0]).toContain("channel_id=chat&run_id=run&file_key=file");
    expect(await preview()).toHaveTextContent("resource=" + encodeURIComponent("文稿/图 1.png").replace("%20", "+"));
    fireEvent.click(await screen.findByRole("button", { name: "比较版本" }));
    fireEvent.change(await screen.findByLabelText("比较版本"), { target: { value: "v1" } });
    await waitFor(() => expect(screen.getByRole("article")).toHaveTextContent("/versions/v1/content"));
    fireEvent.change(screen.getByLabelText("查看版本"), { target: { value: "v3" } });
    await waitFor(() => expect(screen.getByRole("article")).toHaveTextContent("/versions/v3/content"));
    expect(await preview()).toHaveTextContent("/versions/v1/content");
    fireEvent.click(button("来源"));
    const details = within(screen.getByRole("region", { name: "版本 1 来源" }));
    fireEvent.click(details.getByRole("button", { name: "查看任务" }));
    expect(jump).toHaveBeenCalledWith(article(1), "task");
    fireEvent.click(details.getByRole("button", { name: "成员回复" }));
    expect(jump).toHaveBeenCalledWith(article(1), "message");
    fireEvent.click(details.getByRole("button", { name: "运行记录" }));
    expect(jump).toHaveBeenCalledWith(article(1), "run");
  });

  it("rejects an out-of-scope version and drops a previously readable version on permission change", async () => {
    let allowed = true;
    const { refresh } = setup(path => {
      if (!allowed && path.includes("/versions/")) return { ...article(4), project_id: "other" };
      return respond(path);
    }, scope);
    await preview();
    allowed = false;
    refresh();
    expect(screen.queryByRole("article")).toBeNull();
    expect(await screen.findByRole("alert")).toHaveTextContent("版本与所选产物不符");
    expect(screen.queryByRole("article")).toBeNull();
  });

  it("waits for asynchronous content to restore the reading position when leaving source details", async () => {
    const height = vi.spyOn(Element.prototype, "scrollHeight", "get").mockReturnValue(900);
    const viewport = vi.spyOn(Element.prototype, "clientHeight", "get").mockReturnValue(500);
    const width = vi.spyOn(Element.prototype, "scrollWidth", "get").mockReturnValue(500);
    try {
      setup(undefined, scope);
      const original = await preview();
      original.scrollTop = 140;
      fireEvent.scroll(original);
      fireEvent.click(button("来源"));
      height.mockReturnValue(500);
      fireEvent.click(button("返回内容"));
      const restored = await preview();
      expect(restored.scrollTop).toBe(0);
      height.mockReturnValue(900);
      restored.append("异步加载的正文");
      await waitFor(() => expect(restored.scrollTop).toBe(140));
    } finally {
      height.mockRestore();
      viewport.mockRestore();
      width.mockRestore();
    }
  });

  it("looks beyond the first page for matching formats and distinguishes errors from an empty result", async () => {
    let offline = true;
    setup(path => {
      if (offline) throw new ApiError(503, { code: "unavailable", message: "暂不可用" });
      if (path.includes("before=second")) return { items: [items[2]] };
      return { items: Array.from({ length: 100 }, (_, i) => ({ ...article(i), artifact_id: String(i) })), next_cursor: "second" };
    });
    expect(await screen.findByRole("alert")).toHaveTextContent("暂不可用");
    expect(screen.queryByText("暂无产物")).toBeNull();
    offline = false;
    fireEvent.click(button("重新读取产物"));
    await screen.findByRole("button", { name: "加载更多产物" });
    fireEvent.change(screen.getByLabelText("文件类型"), { target: { value: "image" } });
    expect(await screen.findByText("海报.png")).toBeVisible();
  });

  it("loads on demand and preserves the chat location and focus on browser back", async () => {
    const fetcher = vi.fn(async () => Response.json({ items: [] }));
    vi.stubGlobal("fetch", fetcher);
    history.replaceState({ awIndex: 7 }, "", "#aw?panel=tasks");
    render(<ArtifactNavigation revision={() => 0} onJump={vi.fn()}>
      <ArtifactLink target={target}>查看产物</ArtifactLink>
    </ArtifactNavigation>);
    expect(fetcher).not.toHaveBeenCalled();
    const origin = button("查看产物");
    origin.focus();
    fireEvent.click(origin);
    expect(await screen.findByText("暂无产物")).toBeVisible();
    expect(history.state.awIndex).toBe(8);
    await act(async () => history.back());
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(origin).toHaveFocus();
    expect(location.hash).toBe("#aw?panel=tasks");
    history.replaceState(null, "", "/");
    vi.unstubAllGlobals();
  });
});

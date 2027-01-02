import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import type { SkillSnapshot } from "../../api/types";
import OperationsPanel from ".";
import type { ApiRequest } from "./shared";

import { stubDialogMethods } from "../../test/dialog";
import { SettingsExit } from "../../shell/settingsExit";

stubDialogMethods();

const imports = "/api/v1/skill-imports";
const preview = imports + "/preview";
const scope = { project_id: "p", channel_id: "topic" };
const audit: SkillSnapshot = {
  id: "one", name: "audit", description: "核对原始材料", source: "user", source_uri: "import/local/audit",
  content: "逐项核对", content_sha256: "first", resources: ["references/审核.md"], created_at: "2026-12-01T10:12:30Z",
};
const project: SkillSnapshot = {
  ...audit, id: "two", source_uri: "import/git/source/audit", project_id: "p", source: "project_draft", commit: "first-commit",
};
const button = (name: string) => screen.getByRole("button", { name });
const findButton = (name: string) => screen.findByRole("button", { name });
const input = (name: string) => screen.getByRole("textbox", { name });
const fill = (name: string, value: string) => fireEvent.change(input(name), { target: { value } });
const check = (name: string) => screen.getByRole("checkbox", { name });
const watchToggle = () => screen.getByRole("switch", { name: "监听本地更新" });
type Options = Parameters<ApiRequest>[1];

afterEach(() => {
  history.replaceState(null, "", "/");
});

it("工作区先预览正文和资源，明确选择新增及更新项，跳过冲突和无变化的技能", async () => {
  const update = { ...audit, id: "next", name: "check", content_sha256: "second" };
  const items = [
    { skill: audit }, { skill: update, current_id: "old" },
    { skill: { ...audit, id: "same", name: "same" }, current_id: "same" },
    { skill: { ...audit, id: "other", name: "conflict", conflict: true } },
  ];
  let complete!: (value: unknown) => void;
  const response = new Promise(resolve => { complete = resolve; });
  const request = vi.fn(async (path: string, options?: Options) => {
    if (path === preview) return { kind: "local", location: "技能", items };
    if (path === imports && options?.method === "POST") return response;
    if (path === "/api/v1/skills/one") return audit;
    return { items: [] };
  });
  render(<OperationsPanel section="skills" revision={0} members={[]} request={request as ApiRequest} />);
  const trigger = await findButton("添加技能");
  expect(screen.getByRole("searchbox")).toBeVisible();
  fireEvent.click(trigger);
  expect(screen.getByRole("dialog", { name: "添加技能" })).toBeVisible();
  expect(screen.getByText(/所有项目可用/)).toBeVisible();
  fill("目录路径", " /home/我的技能 ");
  fill("子目录", " reports ");
  fireEvent.compositionStart(input("目录路径"));
  fireEvent.submit(button("预览导入").closest("form")!);
  expect(request.mock.calls.filter(([path]) => path === preview)).toHaveLength(0);
  fireEvent.compositionEnd(input("目录路径"));
  fireEvent.click(button("预览导入"));
  const row = within(await screen.findByRole("article", { name: "audit" }));
  expect(screen.getByRole("heading", { name: "找到 4 项技能" })).toHaveFocus();
  expect(watchToggle()).not.toBeChecked();
  expect(watchToggle()).toHaveAccessibleDescription("本地文件变化时仅提示，预览并确认后才会更新。");
  fireEvent.click(screen.getByText("监听本地更新"));
  expect(watchToggle()).toBeChecked();
  expect(row.getByText("工具权限")).toBeVisible();
  expect(row.getByText("references/审核.md")).toBeVisible();
  fireEvent.click(row.getByText("查看技能正文"));
  expect(row.getByText("逐项核对")).toBeVisible();
  expect(check("conflict")).toBeDisabled();
  expect(check("same")).toBeDisabled();
  expect(screen.getByText(/名称冲突/)).toBeVisible();
  expect(button("确认导入")).toBeDisabled();
  fireEvent.submit(button("确认导入").closest("form")!);
  expect(request.mock.calls.filter(([path]) => path === imports)).toHaveLength(0);
  fireEvent.click(button("全选可导入项"));
  expect(watchToggle()).toBeDisabled();
  expect(watchToggle()).toHaveAccessibleDescription("所选项包含已有技能。请单独选择新增技能以开启监听。");
  expect(watchToggle()).not.toBeChecked();
  expect(check("audit")).toBeChecked();
  expect(check("check")).toBeChecked();
  expect(check("conflict")).not.toBeChecked();
  fireEvent.click(check("check"));
  expect(check("check")).not.toBeChecked();
  expect(watchToggle()).toBeEnabled();
  expect(watchToggle()).not.toBeChecked();
  fireEvent.click(check("check"));
  fireEvent.click(button("确认导入"));
  expect(button("确认导入")).toBeDisabled();
  fireEvent.submit(button("确认导入").closest("form")!);
  const source = { kind: "local", location: "/home/我的技能", subdir: "reports" };
  expect(request.mock.calls.filter(([, opts]) => opts?.method === "POST").map(([path, opts]) => [path, opts?.body])).toEqual([
    [preview, source], [imports, { ...source, items: [
      { name: "audit", snapshot_id: "one", content_sha256: "first" },
      { name: "check", snapshot_id: "next", content_sha256: "second", current_id: "old" },
    ] }],
  ]);
  await act(async () => complete({ items: [audit, update] }));
  expect(await screen.findByText("已导入 2 项技能。")).toBeVisible();
  expect(await screen.findByRole("heading", { name: "audit" })).toBeVisible();
  fireEvent.click(button("关闭技能详情"));
  expect(button("添加技能")).toHaveFocus();
});

it.each([409, 412])("项目 Git 导入拒绝带凭据的地址，冲突 %i 后保留输入并要求重做预览", async status => {
  const request = vi.fn(async (path: string, options?: Options) => {
    if (path === preview) return {
      kind: "git", location: "https://example.org/project.git", commit: "resolved", items: [{ skill: project }],
    };
    if (path === imports && options?.method === "POST") throw { status, problem: { message: "来源已变更。" } };
    return { items: [] };
  });
  render(<OperationsPanel section="skills" revision={0} scope={scope} projectName="科研项目" members={[]} request={request as ApiRequest} />);
  fireEvent.click(button("导入技能"));
  expect(screen.getByText(/科研项目.*所有频道可用/)).toBeVisible();
  fireEvent.change(screen.getByRole("combobox", { name: "来源类型" }), { target: { value: "git" } });
  fill("仓库地址", "https://reader@example.org/project.git");
  fireEvent.click(button("预览导入"));
  expect(await screen.findByRole("alert")).toHaveTextContent(/凭据/);
  expect(request.mock.calls.some(([path]) => path === preview)).toBe(false);
  const location = "https://example.org/project.git";
  fill("仓库地址", location);
  fill("Git 引用", "main");
  fireEvent.click(button("预览导入"));
  expect(await screen.findByRole("checkbox", { name: "audit" })).toBeVisible();
  expect(screen.queryByText("resolved")).toBeNull();
  expect(screen.queryByRole("switch", { name: "监听本地更新" })).toBeNull();
  fireEvent.click(check("audit"));
  fill("子目录", "skills");
  expect(screen.queryByRole("button", { name: "确认导入" })).toBeNull();
  fireEvent.click(button("预览导入"));
  fireEvent.click(await screen.findByRole("checkbox", { name: "audit" }));
  fireEvent.click(button("确认导入"));
  expect(await screen.findByText(/来源已变更/)).toBeVisible();
  expect(input("仓库地址")).toHaveValue(location);
  expect(input("Git 引用")).toHaveValue("main");
  expect(input("子目录")).toHaveValue("skills");
  expect(screen.queryByRole("button", { name: "确认导入" })).toBeNull();
  expect(request.mock.calls.find(([path]) => path === imports)?.[1]?.body).toStrictEqual({
    project_id: "p", kind: "git", location, ref: "main", subdir: "skills", commit: "resolved",
    items: [{ name: "audit", snapshot_id: "two", content_sha256: "first" }],
  });
});

it("项目里检查工作区技能时只提交原快照，资源变化须确认，未变化时禁止再次提交", async () => {
  const changed = { ...audit, id: "new", content_sha256: "changed", tools: ["Read"], resources: ["scripts/verify.sh"] };
  let current = audit;
  const request = vi.fn(async (path: string, options?: Options) => {
    if (path === preview) return { kind: "local", location: "资料", items: [{ skill: changed, current_id: current.id }] };
    if (path === imports && options?.method === "POST") {
      current = changed;
      return { items: [current] };
    }
    return path.startsWith("/api/v1/skills/") ? current : { items: [current] };
  });
  render(<OperationsPanel section="skills" revision={0} scope={scope} members={[]} request={request as ApiRequest} />);
  fireEvent.click(await findButton("audit 工作区本地导入"));
  expect(await screen.findByText(/工作区技能库（所有项目可用）/)).toBeVisible();
  fireEvent.click(button("检查更新"));
  expect(await screen.findByText("scripts/verify.sh")).toBeVisible();
  expect(screen.getByText("新增工具要求：Read")).toBeVisible();
  expect(screen.getByText("references/审核.md")).toBeVisible();
  expect(request.mock.calls.filter(([path]) => path === imports)).toHaveLength(0);
  fireEvent.click(button("确认更新"));
  expect(await screen.findByText("技能已更新。")).toBeVisible();
  expect(await screen.findByText("scripts/verify.sh")).toBeVisible();
  expect(screen.queryByText("references/审核.md")).toBeNull();
  fireEvent.click(await findButton("检查更新"));
  expect(await screen.findByText("已是最新版本")).toBeVisible();
  expect(screen.queryByRole("button", { name: "确认更新" })).toBeNull();
  expect(request.mock.calls.filter(([, opts]) => opts?.method === "POST").map(([path, opts]) => [path, opts?.body])).toStrictEqual([
    [preview, { snapshot_id: "one" }],
    [imports, { snapshot_id: "one", items: [{ name: "audit", snapshot_id: "new", content_sha256: "changed", current_id: "one" }] }],
    [preview, { snapshot_id: "new" }],
  ]);
});

const localProject: SkillSnapshot = { ...audit, project_id: "p", source: "project_draft" };

it("目录已更换但内容相同时须手动勾选，过期后重新预览再授权，不新建版本", async () => {
  const first = "a".repeat(64);
  const next = "0123456789abcdef".repeat(4);
  const path = "/private/skills";
  let revision = first;
  const request = vi.fn(async (url: string, _options?: Options) => {
    if (url === preview) return { kind: "local", location: "技能", items: [
      { skill: localProject, current_id: localProject.id, directory_revision: revision },
      { skill: { ...localProject, name: "other", id: "other" }, current_id: "other" },
    ] };
    if (url === imports) {
      if (revision === first) {
        revision = next;
        throw { status: 412, problem: { message: "目录已变化，请重新预览。" } };
      }
      return { items: [localProject] };
    }
    return url.startsWith("/api/v1/skills/") ? localProject : { items: [localProject] };
  });
  render(<OperationsPanel section="skills" revision={0} scope={scope} members={[]} request={request as ApiRequest} />);
  fireEvent.click(button("导入技能"));
  fill("目录路径", path);
  for (const ticket of [first, next]) {
    fireEvent.click(button("预览导入"));
    const row = within(await screen.findByRole("article", { name: "audit" }));
    expect(check("audit")).toBeEnabled();
    expect(check("audit")).not.toBeChecked();
    expect(check("other")).toBeDisabled();
    expect(row.getByText("目录已更换")).toBeVisible();
    expect(row.getByText(/沿用现有监听设置.*不会新建版本/)).toBeVisible();
    expect(screen.queryByText(/Git 提交/)).toBeNull();
    expect(screen.queryByText(ticket, { exact: false })).toBeNull();
    expect(screen.queryByRole("switch", { name: "监听本地更新" })).toBeNull();
    expect(button("确认导入")).toBeDisabled();
    fireEvent.click(check("audit"));
    expect(button("确认导入")).toBeEnabled();
    fireEvent.click(button("确认导入"));
    if (ticket === first) {
      expect(await screen.findByRole("alert")).toHaveTextContent("请重新预览");
      expect(input("目录路径")).toHaveValue(path);
      expect(screen.queryByRole("button", { name: "确认导入" })).toBeNull();
    }
  }
  expect(await screen.findByText("已重新授权本地目录，未新建版本。")).toBeVisible();
  expect(request.mock.calls.filter(([url]) => url === imports).map(([, options]) => options?.body))
    .toStrictEqual([first, next].map(directory_revision => ({
      kind: "local", project_id: "p", location: path,
      items: [{ name: "audit", snapshot_id: "one", content_sha256: "first", current_id: "one", directory_revision }],
    })));
});

it("全选跳过已更换的目录，单独勾选并确认后才会授权并更新内容", async () => {
  const directory_revision = "a".repeat(64);
  const changed = { ...audit, id: "new", content_sha256: "changed", content: "新正文" };
  const items = [{ skill: changed, current_id: audit.id, directory_revision },
    { skill: { ...audit, name: "draft", id: "draft" } }, { skill: { ...audit, name: "review", id: "review" } }];
  const request = vi.fn(async (url: string, _options?: Options) => {
    if (url === preview) return { kind: "local", location: "资料", items };
    return url.startsWith("/api/v1/skills/") ? changed : { items: items.map(item => item.skill) };
  });
  render(<OperationsPanel section="skills" revision={0} members={[]} request={request as ApiRequest} />);
  fireEvent.click(await findButton("添加技能"));
  fill("目录路径", "/private/skills");
  fireEvent.click(button("预览导入"));
  fireEvent.click(await findButton("全选无需重新授权的技能"));
  expect(check("audit")).not.toBeChecked();
  expect(check("draft")).toBeChecked();
  expect(check("review")).toBeChecked();
  expect(screen.getByText(/沿用现有监听设置.*更新为预览版本/)).toBeVisible();
  fireEvent.click(check("audit"));
  expect(watchToggle()).toBeDisabled();
  fireEvent.click(button("取消全选"));
  expect(check("audit")).not.toBeChecked();
  expect(button("确认导入")).toBeDisabled();
  fireEvent.click(check("audit"));
  fireEvent.click(button("全选无需重新授权的技能"));
  expect(check("audit")).toBeChecked();
  expect(request.mock.calls.some(([url]) => url === imports)).toBe(false);
  fireEvent.click(button("确认导入"));
  expect(await screen.findByText("已导入 3 项技能。")).toBeVisible();
  expect(request.mock.calls.find(([url]) => url === imports)?.[1]?.body).toStrictEqual({
    kind: "local", location: "/private/skills", items: [
      { name: "audit", snapshot_id: "new", current_id: "one", content_sha256: "changed", directory_revision },
      { name: "draft", snapshot_id: "draft", content_sha256: "first" },
      { name: "review", snapshot_id: "review", content_sha256: "first" },
    ],
  });
});

it("目录授权只接受手动本地预览中的有效目录标识和当前快照", async () => {
  const directory_revision = "a".repeat(64);
  const valid = { skill: audit, current_id: audit.id, directory_revision };
  const local = (item: unknown) => ({ kind: "local", location: "技能", items: [item] });
  const invalidRevisions = [" ", 1, "a".repeat(63), "b".repeat(65), "A".repeat(64), "x".repeat(64)];
  const replies = [
    local(valid), local({ ...valid, current_id: undefined }),
    ...invalidRevisions.map(directory_revision => local({ ...valid, directory_revision })), {
      kind: "git", location: "仓库", commit: "git-commit",
      items: [{ ...valid, skill: { ...audit, source_uri: "import/git/audit" }, current_commit: "old" }],
    },
  ];
  const request = vi.fn(async (url: string) => {
    if (url === preview) return replies.shift();
    return url.startsWith("/api/v1/skills/") ? audit : { items: [audit] };
  });
  render(<OperationsPanel section="skills" revision={0} members={[]} request={request as ApiRequest} />);
  fireEvent.click(await findButton("audit 工作区本地导入"));
  fireEvent.click(await findButton("检查更新"));
  expect(await screen.findByRole("alert")).toHaveTextContent(/版本或范围不符/);
  expect(screen.queryByRole("button", { name: "确认更新" })).toBeNull();
  fireEvent.click(button("关闭技能详情"));
  fireEvent.click(await findButton("添加技能"));
  fill("目录路径", "/private/skills");
  for (const kind of ["local", ...invalidRevisions.map(() => "local"), "git"]) {
    if (kind === "git") fireEvent.change(screen.getByRole("combobox", { name: "来源类型" }), { target: { value: kind } });
    fireEvent.click(button("预览导入"));
    expect(await screen.findByRole("alert")).toHaveTextContent(/版本或范围不符/);
    expect(screen.queryByRole("button", { name: "确认导入" })).toBeNull();
  }
  expect(request.mock.calls.some(([url]) => url === imports)).toBe(false);
});

it("项目监听只提交项目和快照，过时后刷新服务端状态，归档后只读", async () => {
  const path = "/api/v1/skills/one/local-watch";
  let current = localProject;
  const request = vi.fn(async (url: string, _options?: Options) => {
    if (url === path) {
      current = { ...current, local_watch: "watching" };
      throw { status: 412, problem: { message: "当前版本已变化，请重新核对。" } };
    }
    return url.startsWith("/api/v1/skills/") ? current : { items: [current] };
  });
  const panel = (readOnly: boolean) => <OperationsPanel section="skills" revision={0} scope={scope}
    members={[]} request={request as ApiRequest} readOnly={readOnly} archivedScope={readOnly ? "project" : undefined} />;
  const view = render(panel(false));
  fireEvent.click(await findButton("audit 项目本地导入"));
  fireEvent.click(await screen.findByRole("switch", { name: "监听本地更新" }));
  expect(await screen.findByRole("alert")).toHaveTextContent("当前版本已变化");
  await waitFor(() => expect(watchToggle()).toBeChecked());
  expect(screen.queryByText("监听中")).toBeNull();
  view.rerender(panel(true));
  expect(watchToggle()).toBeChecked();
  expect(watchToggle()).toBeDisabled();
  expect(request.mock.calls.filter(([url]) => url === path)).toEqual([
    [path, { method: "PUT", body: { project_id: "p", enabled: true }, skillChecksum: "first" }],
  ]);
});

it("项目首次导入时可为所选技能开启监听，更新提醒保留原快照直到预览并确认", async () => {
  const current: SkillSnapshot = { ...localProject, local_watch: "watching" };
  const changed: SkillSnapshot = { ...current, id: "next", content_sha256: "next-sum", content: "新版正文" };
  let saved: SkillSnapshot | undefined;
  const request = vi.fn(async (path: string, _options?: Options) => {
    if (path === preview) return { kind: "local", location: "资料", items: saved ?
      [{ skill: changed, current_id: saved.id }] : [{ skill: localProject }] };
    if (path === imports) {
      saved = saved ? changed : current;
      return { items: [saved] };
    }
    return path.startsWith("/api/v1/skills/") ? saved : { items: saved ? [saved] : [] };
  });
  const panel = (revision: number) => <OperationsPanel section="skills" revision={revision} scope={scope}
    projectName="科研项目" members={[]} request={request as ApiRequest} />;
  const view = render(panel(0));
  fireEvent.click(button("导入技能"));
  fill("目录路径", "/private/skills");
  fireEvent.click(button("预览导入"));
  fireEvent.click(await screen.findByRole("checkbox", { name: "audit" }));
  expect(watchToggle()).not.toBeChecked();
  const form = button("确认导入").closest("form")!;
  fireEvent.click(watchToggle());
  expect(new FormData(form).getAll("watch_local")).toEqual(["on"]);
  act(() => form.reset());
  expect(watchToggle()).not.toBeChecked();
  expect(new FormData(form).has("watch_local")).toBe(false);
  fireEvent.click(watchToggle());
  expect(request.mock.calls.some(([path]) => path === imports)).toBe(false);
  fireEvent.click(button("确认导入"));
  await waitFor(() => expect(watchToggle()).toBeChecked());
  expect(screen.queryByText("监听中")).toBeNull();
  saved = { ...current, local_watch: "update" };
  view.rerender(panel(1));
  expect(await findButton("audit 项目本地导入 有更新")).toBeInTheDocument();
  const manage = within(screen.getByRole("region", { name: "管理导入的技能" }));
  expect(await manage.findByText("有更新")).toBeVisible();
  fireEvent.click(screen.getByText("查看工作方式"));
  expect(screen.getByText("逐项核对")).toBeVisible();
  expect(screen.queryByText("新版正文")).toBeNull();
  const open = button("检查更新");
  fireEvent.click(open);
  const previewTitle = await screen.findByRole("heading", { name: "更新预览" });
  expect(previewTitle).toHaveFocus();
  fireEvent.keyDown(previewTitle, { key: "Escape", isComposing: true });
  expect(button("确认更新")).toBeEnabled();
  fireEvent.keyDown(previewTitle, { key: "Escape" });
  expect(open).toHaveFocus();
  expect(screen.queryByText("新版正文")).toBeNull();
  fireEvent.click(open);
  fireEvent.click(await findButton("取消更新"));
  expect(open).toHaveFocus();
  expect(request.mock.calls.filter(([path]) => path === imports)).toHaveLength(1);
  fireEvent.click(open);
  fireEvent.click(await findButton("确认更新"));
  expect(await screen.findByText("技能已更新。")).toBeVisible();
  await waitFor(() => expect(screen.getByLabelText("技能正文")).toHaveTextContent("新版正文"));
  fireEvent.click(screen.getByText("查看工作方式"));
  expect(await screen.findByText("新版正文")).toBeVisible();
  await waitFor(() => expect(watchToggle()).toBeChecked());
  expect(screen.queryByText("监听中")).toBeNull();
  expect(request.mock.calls.filter(([path]) => path === imports).map(([, opts]) => opts?.body)).toStrictEqual([
    { project_id: "p", kind: "local", location: "/private/skills", watch_local: true,
      items: [{ name: "audit", snapshot_id: "one", content_sha256: "first" }] },
    { project_id: "p", snapshot_id: "one",
      items: [{ name: "audit", snapshot_id: "next", content_sha256: "next-sum", current_id: "one" }] },
  ]);
});

it("从项目管理工作区技能时监听失败可重试，来源不可用仍可停用、查阅快照和回滚", async () => {
  let current: SkillSnapshot = audit;
  let failed = false;
  const watch = "/api/v1/skills/one/local-watch";
  const prior = { ...audit, id: "prior", content: "旧版正文", content_sha256: "old" };
  const request = vi.fn(async (path: string, _options?: Options) => {
    if (path === watch) {
      if (!failed) {
        failed = true;
        throw { status: 503, problem: { message: "暂时无法修改监听。" } };
      }
      current = current.local_watch ? audit : { ...audit, local_watch: "unavailable" };
      return current;
    }
    if (path === preview) throw { status: 412, problem: { message: "无法访问本地目录。" } };
    if (path.includes("/versions?")) return { kind: "local", location: "资料", current_id: audit.id, items: [audit, prior] };
    if (path.endsWith("/rollback")) current = prior;
    return path.startsWith("/api/v1/skills/") ? current : { items: [current] };
  });
  render(<OperationsPanel section="skills" revision={0} scope={scope} members={[]} request={request as ApiRequest} />);
  fireEvent.click(await findButton("audit 工作区本地导入"));
  const toggle = await screen.findByRole("switch", { name: "监听本地更新" });
  fireEvent.click(toggle);
  expect(await screen.findByRole("alert")).toHaveTextContent("暂时无法修改监听");
  expect(toggle).not.toBeChecked();
  fireEvent.click(toggle);
  const manage = within(screen.getByRole("region", { name: "管理导入的技能" }));
  expect(await manage.findByText("来源不可用")).toBeVisible();
  expect(toggle).toBeChecked();
  expect(toggle).toHaveAccessibleDescription("请检查本地目录和读取权限。当前版本仍保留。");
  fireEvent.click(screen.getByText("查看工作方式"));
  expect(screen.getByText("逐项核对")).toBeVisible();
  fireEvent.click(button("检查更新"));
  expect(await screen.findByRole("alert")).toHaveTextContent("无法访问本地目录");
  expect(manage.getByText(/工作区技能库.*重新输入目录路径.*关闭监听无需重新授权/)).toBeVisible();
  fireEvent.click(button("恢复"));
  expect(await screen.findByText("当前版本")).toBeVisible();
  const versions = await screen.findAllByRole("article", { name: /^技能版本/ });
  fireEvent.click(within(versions[1]).getByRole("button"));
  expect(screen.getAllByRole("switch", { name: "监听本地更新" })).toHaveLength(1);
  expect(button("回滚到此版本")).toBeEnabled();
  fireEvent.click(toggle);
  expect(await screen.findByText("已关闭本地更新监听。")).toBeVisible();
  await waitFor(() => {
    const refreshed = within(screen.getByRole("region", { name: "管理导入的技能" }));
    const refreshedToggle = refreshed.getByRole("switch", { name: "监听本地更新" });
    expect(refreshedToggle).toBeEnabled();
    expect(refreshedToggle).not.toBeChecked();
    expect(refreshed.queryByText("来源不可用")).toBeNull();
  });
  fireEvent.click(button("回滚到此版本"));
  fireEvent.click(button("确认回滚"));
  expect(await screen.findByText("技能已回滚，正文和资源已恢复。")).toBeVisible();
  await waitFor(() => expect(screen.getByLabelText("技能正文")).toHaveTextContent("旧版正文"));
  fireEvent.click(screen.getByText("查看工作方式"));
  expect(await screen.findByText("旧版正文")).toBeVisible();
  expect(request.mock.calls.filter(([path]) => path === watch).map(([, options]) => options)).toEqual([
    { method: "PUT", body: { enabled: true }, skillChecksum: "first" },
    { method: "PUT", body: { enabled: true }, skillChecksum: "first" },
    { method: "PUT", body: { enabled: false }, skillChecksum: "first" },
  ]);
});

it("分页核对项目历史，回滚需再次确认原版本和资源，失败后保留选择", async () => {
  const prior = { ...project, id: "prior/1", commit: "prior-commit", content_sha256: "prior", resources: ["assets/说明.txt"] };
  const versions = "/api/v1/skills/two/versions?project_id=p&limit=10";
  const rollback = "/api/v1/skills/prior%2F1/rollback";
  let current = project;
  let fail = true;
  const request = vi.fn(async (path: string, options?: Options) => {
    if (path.startsWith(versions)) {
      const more = path.endsWith("&before=next%2Fpage");
      return { current_id: project.id, current_commit: project.commit, kind: "git", location: "资料", ref: "main", subdir: "docs",
        items: [more ? prior : project], next_cursor: more ? "" : "next/page" };
    }
    if (path === rollback && options?.method === "POST") {
      if (fail) throw { status: 500, problem: { message: "暂时无法回滚。" } };
      current = prior;
      return current;
    }
    return path.startsWith("/api/v1/skills/") ? current : { items: [current] };
  });
  render(<OperationsPanel section="skills" revision={0} scope={scope} members={[]} request={request as ApiRequest} />);
  fireEvent.click(await findButton("audit 项目 Git 导入"));
  fireEvent.click(await findButton("恢复"));
  expect(screen.queryByRole("switch", { name: "监听本地更新" })).toBeNull();
  expect(await screen.findByText("当前版本")).toBeVisible();
  expect(screen.queryByRole("button", { name: "回滚到此版本" })).toBeNull();
  fireEvent.click(button("下一页版本"));
  await waitFor(() => expect(screen.queryByText("当前版本")).toBeNull());
  const nextRow = screen.getByRole("article", { name: /^技能版本/ });
  fireEvent.click(within(nextRow).getByRole("button"));
  expect(await screen.findByText("assets/说明.txt")).toBeVisible();
  fireEvent.click(button("回滚到此版本"));
  expect(request.mock.calls.filter(([path]) => path === rollback)).toHaveLength(0);
  fireEvent.click(button("取消回滚"));
  expect(screen.queryByRole("button", { name: "确认回滚" })).toBeNull();
  fireEvent.click(button("回滚到此版本"));
  fireEvent.click(button("确认回滚"));
  expect(await screen.findByText(/暂时无法回滚/)).toBeVisible();
  fail = false;
  fireEvent.click(button("确认回滚"));
  expect(await screen.findByText("技能已回滚，正文和资源已恢复。")).toBeVisible();
  expect(await screen.findByText("assets/说明.txt")).toBeVisible();
  expect(screen.queryByText("references/审核.md")).toBeNull();
  expect(request.mock.calls.filter(([path]) => path === rollback).map(([, opts]) => opts?.body)).toStrictEqual([
    { project_id: "p", current_id: "two", current_commit: "first-commit" },
    { project_id: "p", current_id: "two", current_commit: "first-commit" },
  ]);
});

it("项目归档后仍能查阅历史，无法导入、更新或回滚", async () => {
  const request = vi.fn(async (path: string) => {
    if (path.includes("/versions?")) return {
      current_id: "two", current_commit: project.commit, kind: "git", location: "仓库",
      items: [{ ...project, id: "old", resources: ["docs/提示.md"] }],
    };
    return path.startsWith("/api/v1/skills/") ? project : { items: [project] };
  });
  render(<OperationsPanel section="skills" revision={0} scope={scope} readOnly archivedScope="project"
    members={[]} request={request as ApiRequest} />);
  expect(button("导入技能")).toBeDisabled();
  fireEvent.click(await findButton("audit 项目 Git 导入"));
  expect(await findButton("检查更新")).toBeDisabled();
  fireEvent.click(button("恢复"));
  const versionRow = await screen.findByRole("article", { name: /^技能版本/ });
  fireEvent.click(within(versionRow).getByRole("button"));
  expect(await screen.findByText("docs/提示.md")).toBeVisible();
  expect(button("回滚到此版本")).toBeDisabled();
});

it("Git 内容未变时可更新提交，历史保留首次导入提交，恢复时校验当前提交", async () => {
  const expectCurrentCommit = (commit: string) => waitFor(() => {
    expect(current.commit).toBe(commit);
    expect(screen.queryByText(commit)).toBeNull();
  });
  const next = { ...project, commit: "third-commit" };
  let current = project;
  const request = vi.fn(async (path: string, options?: Options) => {
    if (path === preview) return {
      kind: "git", location: "repo", commit: next.commit, items: [{ skill: next, current_id: current.id, current_commit: current.commit }],
    };
    if (path === imports && options?.method === "POST") {
      current = next;
      return { items: [current] };
    }
    if (path.includes("/versions?")) return {
      kind: "git", location: "repo", current_id: current.id, current_commit: current.commit, items: [project],
    };
    if (path.endsWith("/rollback")) {
      current = project;
      return current;
    }
    return path.startsWith("/api/v1/skills/") ? current : { items: [current] };
  });
  render(<OperationsPanel section="skills" revision={0} scope={scope} members={[]} request={request as ApiRequest} />);
  fireEvent.click(await findButton("audit 项目 Git 导入"));
  fireEvent.click(await findButton("检查更新"));
  expect(await screen.findByText("仅更新来源版本")).toBeVisible();
  fireEvent.click(button("确认更新"));
  expect(await screen.findByText("来源版本已更新，工作方式和资源未变。")).toBeVisible();
  await expectCurrentCommit("third-commit");
  expect(screen.queryByRole("button", { name: "确认更新" })).toBeNull();
  fireEvent.click(button("检查更新"));
  expect(await screen.findByText("已是最新版本")).toBeVisible();
  fireEvent.click(button("恢复"));
  const version = within(await screen.findByRole("article", { name: /^技能版本/ }));
  fireEvent.click(version.getByRole("button"));
  expect(version.getByText("当前内容")).toBeVisible();
  expect(version.queryByText("first-commit")).toBeNull();
  fireEvent.click(button("恢复初始版本"));
  fireEvent.click(button("确认回滚"));
  expect(await screen.findByText("已恢复初始来源版本，工作方式和资源未变。")).toBeVisible();
  await expectCurrentCommit("first-commit");
  expect(request.mock.calls.find(([path]) => path === imports)?.[1]?.body).toStrictEqual({
    project_id: "p", snapshot_id: "two", commit: "third-commit",
    items: [{ name: "audit", content_sha256: "first", snapshot_id: "two", current_id: "two", current_commit: "first-commit" }],
  });
  expect(request.mock.calls.find(([path]) => path.endsWith("/rollback"))?.[1]).toEqual({
    method: "POST", body: { project_id: "p", current_id: "two", current_commit: "third-commit" }, skillCommit: "first-commit",
  });
});

it("Git 版本内容相同但当前提交已变化时必须重新读取，不能沿用旧授权", async () => {
  let current = project;
  const request = vi.fn(async (path: string, options?: Options) => {
    if (path === preview) return {
      kind: "git", location: "repo", commit: "incoming", items: [{ skill: project, current_id: current.id, current_commit: current.commit }],
    };
    if (path.includes("/versions?")) return {
      kind: "git", location: "repo", current_id: current.id, current_commit: current.commit, items: [project],
    };
    if (options?.method === "POST") throw new Error(path);
    return path.startsWith("/api/v1/skills/") ? current : { items: [current] };
  });
  render(<OperationsPanel section="skills" revision={0} scope={scope} members={[]} request={request as ApiRequest} />);
  fireEvent.click(await findButton("audit 项目 Git 导入"));
  expect(await findButton("检查更新")).toBeEnabled();
  expect(screen.queryByText("first-commit")).toBeNull();
  current = { ...project, commit: "external" };
  fireEvent.click(button("检查更新"));
  expect(await screen.findByRole("alert")).toHaveTextContent(/版本或范围不符/);
  expect(screen.queryByRole("button", { name: "确认更新" })).toBeNull();
  fireEvent.click(button("恢复"));
  expect(await screen.findByText(/当前版本已更改/)).toBeVisible();
  const version = within(await screen.findByRole("article", { name: /^技能版本/ }));
  fireEvent.click(version.getByRole("button"));
  expect(button("恢复初始版本")).toBeDisabled();
  fireEvent.click(button("查看当前版本"));
  await waitFor(() => expect(screen.queryByText(/当前版本已更改/)).toBeNull());
  expect(screen.queryByText("external")).toBeNull();
  expect(request.mock.calls.some(([path]) => path === imports || path.endsWith("/rollback"))).toBe(false);
});

it("Git 预览缺少提交、跨项目或刷新失败时不暴露结果，重新预览沿用原输入", async () => {
  const result = { kind: "git", location: "仓库", items: [{ skill: project }] };
  const replies = [result, { ...result, commit: "ok" }, undefined, {
    ...result, commit: "ok", items: [{ skill: { ...project, source: "user", project_id: undefined } }],
  }];
  const request = vi.fn(async (path: string) => {
    if (path !== preview) return { items: [] };
    const reply = replies.shift();
    if (!reply) throw { status: 503, problem: { message: "仓库暂不可用。" } };
    return reply;
  });
  render(<OperationsPanel section="skills" revision={0} members={[]} request={request as ApiRequest} />);
  fireEvent.click(await findButton("添加技能"));
  fireEvent.change(screen.getByRole("combobox", { name: "来源类型" }), { target: { value: "git" } });
  fill("仓库地址", "/home/repo");
  for (const reason of [/预览与所选/, /预览与所选/, /仓库暂不可用/]) {
    fireEvent.click(button("预览导入"));
    expect(await screen.findByRole("alert")).toHaveTextContent(reason);
    expect(input("仓库地址")).toHaveValue("/home/repo");
    expect(screen.queryByText("references/审核.md")).toBeNull();
    expect(screen.queryByRole("button", { name: "确认导入" })).toBeNull();
  }
  fireEvent.click(button("预览导入"));
  expect(await screen.findByRole("checkbox", { name: "audit" })).not.toBeChecked();
  expect(request.mock.calls.some(([path]) => path === imports)).toBe(false);
});

it("切换来源或当前版本后拒绝旧授权，跨范围历史不显示，允许重新读取", async () => {
  const other = { ...audit, id: "other", source_uri: "import/local/other", resources: ["other.txt"] };
  let invalid = true;
  const request = vi.fn(async (path: string) => {
    if (path === preview) return { kind: "local", location: "资料", items: [{ skill: other, current_id: audit.id }] };
    if (path.includes("/versions?")) {
      const item = invalid ? { ...other, project_id: "other" } : { ...audit, id: "previous" };
      return { kind: "local", current_id: "latest", location: "资料", items: [item] };
    }
    if (path.startsWith("/api/v1/skills/latest")) return { ...audit, id: "latest", content: "新版本" };
    return path.startsWith("/api/v1/skills/") ? audit : { items: [audit] };
  });
  render(<OperationsPanel section="skills" revision={0} members={[]} request={request as ApiRequest} />);
  fireEvent.click(await findButton("audit 工作区本地导入"));
  fireEvent.click(await findButton("检查更新"));
  expect(await screen.findByRole("alert")).toHaveTextContent(/预览与所选/);
  expect(screen.queryByRole("button", { name: "确认更新" })).toBeNull();
  fireEvent.click(button("恢复"));
  expect(await screen.findByRole("alert")).toHaveTextContent(/范围不符/);
  expect(screen.queryByText("other.txt")).toBeNull();
  invalid = false;
  fireEvent.click(button("重新读取版本历史"));
  expect(await screen.findByText(/当前版本已更改/)).toBeVisible();
  const version = within(await screen.findByRole("article", { name: /^技能版本/ }));
  fireEvent.click(version.getByRole("button"));
  expect(button("回滚到此版本")).toBeDisabled();
  fireEvent.click(button("查看当前版本"));
  expect(await screen.findByText("新版本")).toBeVisible();
  expect(screen.getByRole("region", { name: "技能正文" })).toHaveTextContent("新版本");
  expect(request.mock.calls.some(([path]) => path === imports || path.endsWith("/rollback"))).toBe(false);
});

it("版本历史默认折叠超过 3 条的记录，可展开显示更多，展开后仍隐藏技术标识", async () => {
  const history = [1, 2, 3, 4].map(index => ({
    ...audit,
    id: `v${index}`,
    description: `修订 ${index}`,
    content_sha256: `sha-${index}`.padEnd(16, "0"),
    created_at: `2026-12-0${index}T10:00:00Z`,
  }));
  const request = vi.fn(async (path: string) => {
    if (path.includes("/versions?")) return { kind: "local", location: "资料", current_id: "v1", items: history };
    return path.startsWith("/api/v1/skills/") ? history[0] : { items: [history[0]] };
  });
  render(<OperationsPanel section="skills" revision={0} members={[]} request={request as ApiRequest} />);
  fireEvent.click(await findButton("audit 工作区本地导入"));
  fireEvent.click(await findButton("恢复"));
  expect(await screen.findAllByRole("article", { name: /^技能版本/ })).toHaveLength(3);
  expect(screen.queryByText("修订 4")).toBeNull();
  fireEvent.click(button("显示更多"));
  expect(screen.getAllByRole("article", { name: /^技能版本/ })).toHaveLength(4);
  expect(screen.queryByText(history[3].content_sha256)).toBeNull();
  const fourth = within(screen.getAllByRole("article", { name: /^技能版本/ })[3]);
  fireEvent.click(fourth.getByRole("button"));
  expect(fourth.queryByText("查看技术标识")).toBeNull();
  expect(fourth.queryByText(history[3].content_sha256)).toBeNull();
  expect(fourth.getByText("查看技能正文")).toBeVisible();
});

it("全局技能库将筛选词与选中子视图同步到 URL 并支持恢复", async () => {
  history.replaceState(null, "", "/#aw?page=skills&q=audit&skill=one");
  const request = vi.fn(async (path: string) => {
    if (path.startsWith("/api/v1/skills/one")) return audit;
    return { items: [audit] };
  });
  render(<OperationsPanel section="skills" revision={0} members={[]} request={request as ApiRequest} />);
  expect(await screen.findByRole("heading", { name: "audit" })).toBeVisible();
  fireEvent.click(button("关闭技能详情"));
  expect(screen.getByRole("searchbox", { name: "搜索技能" })).toHaveValue("audit");
  expect(location.hash).toBe("#aw?page=skills&q=audit");
  fireEvent.click(button("添加技能"));
  expect(location.hash).toBe("#aw?page=skills&q=audit&skill=import");
  fireEvent.click(button("关闭技能详情"));
  expect(location.hash).toBe("#aw?page=skills&q=audit");
});

it("无效技能链接保留检索词和来源私聊，不读取越级路径", async () => {
  const direct = "a".repeat(32);
  history.replaceState(null, "", "/#aw?page=skills&direct=" + direct + "&q=audit&skill=..");
  const request = vi.fn(async (_path: string) => ({ items: [audit] }));
  render(<OperationsPanel section="skills" revision={0} members={[]} request={request as ApiRequest} />);
  expect(await screen.findByRole("button", { name: "audit 工作区本地导入" })).toBeVisible();
  expect(request.mock.calls.map(([path]) => path)).toEqual(["/api/v1/installed-skills?q=audit&limit=100"]);
  fireEvent.click(button("添加技能"));
  expect(location.hash).toBe("#aw?page=skills&direct=" + direct + "&q=audit&skill=import");
});

it("手动技能在切换来源和历史前进后退时保留名称、用途和正文，仅确认保存后清空", async () => {
  history.replaceState(null, "", "/#aw?page=skills");
  const name = "monthly-final-check";
  const description = "核对月报";
  const content = "逐项核实产出。\n  核对总计。";
  const saved = { ...audit, name, description, content };
  const request = vi.fn(async (path: string, _options?: Options) =>
    path === "/api/v1/skills" || path === "/api/v1/skills/one" ? saved : { items: [] });
  render(<OperationsPanel section="skills" revision={0} members={[]} request={request as ApiRequest} />);
  const source = (value: string) => fireEvent.change(screen.getByRole("combobox", { name: "来源类型" }), { target: { value } });
  fireEvent.click(await findButton("添加技能"));
  const origin = location.hash;
  source("draft");
  fireEvent.click(await findButton("手动填写"));
  fill("技能名称", name);
  fill("技能用途", description);
  fill("工作方式", content);
  const expectDraft = () => {
    expect(input("技能名称")).toHaveValue(name);
    expect(input("技能用途")).toHaveValue(description);
    expect(input("工作方式")).toHaveValue(content);
  };
  source("git");
  expect(input("仓库地址")).toBeVisible();
  source("draft");
  expectDraft();
  const visit = (hash: string) => act(() => {
    history.replaceState(null, "", hash);
    window.dispatchEvent(new PopStateEvent("popstate"));
  });
  visit("#aw?page=skills");
  expect(screen.queryByRole("dialog", { name: "添加技能" })).toBeNull();
  expect(screen.getByText(/技能草稿仅保留在此页/)).toBeVisible();
  visit(origin);
  expectDraft();
  const storage = JSON.stringify([history.state, location.href, localStorage, sessionStorage]);
  expect(storage).not.toContain(name);
  expect(storage).not.toContain(description);
  expect(storage).not.toContain("逐项核实产出");
  expect(request.mock.calls.filter(([, opts]) => opts?.method === "POST")).toHaveLength(0);
  fireEvent.click(button("确认保存"));
  await screen.findByRole("dialog", { name: "技能详情" });
  expect(request.mock.calls.filter(([, opts]) => opts?.method === "POST")).toHaveLength(1);
  fireEvent.click(button("关闭技能详情"));
  expect(screen.queryByText(/技能草稿仅保留在此页/)).toBeNull();
  fireEvent.click(button("添加技能"));
  source("draft");
  fireEvent.click(await findButton("手动填写"));
  expect(input("技能名称")).toHaveValue("");
  expect(input("工作方式")).toHaveValue("");
});

it("离开技能页前可保留草稿或明确放弃，未确认时阻止卸载且不提交", async () => {
  const leave = vi.fn();
  const guard = { current: null as ((next: () => void) => void) | null };
  const read = vi.fn(async (_path: string, _options?: Options) => ({ items: [] }));
  render(<SettingsExit.Provider value={guard}>
    <OperationsPanel section="skills" revision={0} members={[]} request={read as ApiRequest} />
  </SettingsExit.Provider>);
  const unload = () => window.dispatchEvent(new Event("beforeunload", { cancelable: true }));
  fireEvent.click(await findButton("添加技能"));
  fireEvent.change(screen.getByRole("combobox", { name: "来源类型" }), { target: { value: "draft" } });
  fireEvent.click(await findButton("手动填写"));
  expect(unload()).toBe(true);
  fill("工作方式", "临时检查");
  expect(unload()).toBe(false);
  fireEvent.click(button("关闭技能详情"));
  act(() => guard.current!(leave));
  expect(button("保留草稿")).toHaveFocus();
  fireEvent.click(button("保留草稿"));
  expect(leave).not.toHaveBeenCalled();
  fireEvent.click(button("添加技能"));
  expect(input("工作方式")).toHaveValue("临时检查");
  fireEvent.click(button("关闭技能详情"));
  act(() => guard.current!(leave));
  fireEvent.click(button("确认放弃"));
  expect(leave).toHaveBeenCalledOnce();
  expect(guard.current).toBeNull();
  expect(unload()).toBe(true);
  expect(read.mock.calls.some(([, options]) => options?.method === "POST")).toBe(false);
});

it("描述和起草人切换来源后仍在，生成无法确认时可沿用描述手写且不重复付费请求", async () => {
  const bot = { name: "校对", id: "bot", updated_at: "2026-11-30T00:00:00Z" };
  const read = vi.fn(async (path: string, _options?: Options) => {
    if (path.startsWith("/api/v1/bots")) return { items: [bot] };
    if (path === "/api/v1/skill-drafts") return { chat_id: "chat", turn_id: "turn", bot_id: bot.id };
    if (path.endsWith("/activity")) return { turn_id: "unrelated", state: "succeeded" };
    return { items: [] };
  });
  render(<OperationsPanel section="skills" revision={0} members={[]} request={read as ApiRequest} />);
  fireEvent.click(await findButton("添加技能"));
  const source = (value: string) => fireEvent.change(screen.getByRole("combobox", { name: "来源类型" }), { target: { value } });
  source("draft");
  fireEvent.change(await screen.findByRole("combobox", { name: "起草 Agent" }), { target: { value: bot.id } });
  fill("描述一个新技能", "核对月报总额");
  source("local");
  source("draft");
  expect(await screen.findByRole("combobox", { name: "起草 Agent" })).toHaveValue(bot.id);
  expect(input("描述一个新技能")).toHaveValue("核对月报总额");
  fireEvent.click(button("生成草稿"));
  await screen.findByText(/无法确认生成结果/);
  source("git");
  source("draft");
  await screen.findByText(/无法确认生成结果/);
  fireEvent.click(button("手动填写"));
  expect(input("工作方式")).toHaveValue("核对月报总额");
  expect(read.mock.calls.filter(([, opts]) => opts?.method === "POST").map(([path]) => path)).toEqual(["/api/v1/skill-drafts"]);
});

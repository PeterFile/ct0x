import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import type { SkillSnapshot } from "../../api/types";
import OperationsPanel from ".";
import type { ApiRequest } from "./shared";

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
const input = (name: string) => screen.getByRole("textbox", { name });
const fill = (name: string, value: string) => fireEvent.change(input(name), { target: { value } });
const check = (name: string) => screen.getByRole("checkbox", { name });
type Options = Parameters<ApiRequest>[1];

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
  const trigger = button("导入技能");
  fireEvent.click(trigger);
  expect(screen.getByRole("region", { name: "技能详情" })).toHaveFocus();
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
  expect(check("audit")).toBeChecked();
  expect(check("check")).toBeChecked();
  expect(check("conflict")).not.toBeChecked();
  fireEvent.click(check("check"));
  expect(check("check")).not.toBeChecked();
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
  fireEvent.click(button("返回技能列表"));
  expect(trigger).toHaveFocus();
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
  expect(await screen.findByText("resolved")).toBeVisible();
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
  const changed = { ...audit, id: "new", content_sha256: "changed", resources: ["scripts/verify.sh"] };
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
  fireEvent.click(await screen.findByRole("button", { name: "audit 工作区 · 本地导入" }));
  expect(await screen.findByText(/工作区技能库.*所有项目可用/)).toBeVisible();
  fireEvent.click(button("检查更新"));
  expect(await screen.findByText("scripts/verify.sh")).toBeVisible();
  expect(screen.getByText("references/审核.md")).toBeVisible();
  expect(request.mock.calls.filter(([path]) => path === imports)).toHaveLength(0);
  fireEvent.click(button("确认更新"));
  expect(await screen.findByText("技能已更新。")).toBeVisible();
  expect(await screen.findByText("scripts/verify.sh")).toBeVisible();
  expect(screen.queryByText("references/审核.md")).toBeNull();
  fireEvent.click(await screen.findByRole("button", { name: "检查更新" }));
  expect(await screen.findByText("已是最新版本")).toBeVisible();
  expect(screen.queryByRole("button", { name: "确认更新" })).toBeNull();
  expect(request.mock.calls.filter(([, opts]) => opts?.method === "POST").map(([path, opts]) => [path, opts?.body])).toStrictEqual([
    [preview, { snapshot_id: "one" }],
    [imports, { snapshot_id: "one", items: [{ name: "audit", snapshot_id: "new", content_sha256: "changed", current_id: "one" }] }],
    [preview, { snapshot_id: "new" }],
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
  fireEvent.click(await screen.findByRole("button", { name: "audit 项目 · Git 导入" }));
  fireEvent.click(await screen.findByRole("button", { name: "版本历史" }));
  expect(await screen.findByText("当前版本")).toBeVisible();
  expect(screen.queryByRole("button", { name: "回滚到此版本" })).toBeNull();
  fireEvent.click(button("下一页版本"));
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
  fireEvent.click(await screen.findByRole("button", { name: "audit 项目 · Git 导入" }));
  expect(await screen.findByRole("button", { name: "检查更新" })).toBeDisabled();
  fireEvent.click(button("版本历史"));
  expect(await screen.findByText("docs/提示.md")).toBeVisible();
  expect(button("回滚到此版本")).toBeDisabled();
});

it("Git 内容未变时可更新提交，历史保留首次归档提交，恢复时校验当前提交", async () => {
  const expectCurrentCommit = (commit: string) => waitFor(() => {
    const field = screen.getByText("当前提交").parentElement!;
    expect(within(field).getByText(commit)).toBeVisible();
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
  fireEvent.click(await screen.findByRole("button", { name: "audit 项目 · Git 导入" }));
  fireEvent.click(await screen.findByRole("button", { name: "检查更新" }));
  expect(await screen.findByText("仅更新 Git 提交")).toBeVisible();
  fireEvent.click(button("确认更新"));
  expect(await screen.findByText("Git 提交已更新，正文和资源未变。")).toBeVisible();
  await expectCurrentCommit("third-commit");
  expect(screen.queryByRole("button", { name: "确认更新" })).toBeNull();
  fireEvent.click(button("检查更新"));
  expect(await screen.findByText("已是最新版本")).toBeVisible();
  fireEvent.click(button("版本历史"));
  const version = within(await screen.findByRole("article"));
  expect(version.getByText("首次归档提交")).toBeVisible();
  expect(version.getByText("first-commit")).toBeVisible();
  fireEvent.click(button("恢复首次提交"));
  fireEvent.click(button("确认回滚"));
  expect(await screen.findByText("已恢复首次归档提交，正文和资源未变。")).toBeVisible();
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
  fireEvent.click(await screen.findByRole("button", { name: "audit 项目 · Git 导入" }));
  expect(await screen.findByText("first-commit")).toBeVisible();
  current = { ...project, commit: "external" };
  fireEvent.click(button("检查更新"));
  expect(await screen.findByRole("alert")).toHaveTextContent(/版本或范围不符/);
  expect(screen.queryByRole("button", { name: "确认更新" })).toBeNull();
  fireEvent.click(button("版本历史"));
  expect(await screen.findByText(/当前版本已更改/)).toBeVisible();
  expect(button("恢复首次提交")).toBeDisabled();
  fireEvent.click(button("查看当前版本"));
  expect(await screen.findByText("external")).toBeVisible();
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
  fireEvent.click(button("导入技能"));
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
  fireEvent.click(await screen.findByRole("button", { name: "audit 工作区 · 本地导入" }));
  fireEvent.click(await screen.findByRole("button", { name: "检查更新" }));
  expect(await screen.findByRole("alert")).toHaveTextContent(/预览与所选/);
  expect(screen.queryByRole("button", { name: "确认更新" })).toBeNull();
  fireEvent.click(button("版本历史"));
  expect(await screen.findByRole("alert")).toHaveTextContent(/范围不符/);
  expect(screen.queryByText("other.txt")).toBeNull();
  invalid = false;
  fireEvent.click(button("重新读取版本历史"));
  expect(await screen.findByText(/当前版本已更改/)).toBeVisible();
  expect(button("回滚到此版本")).toBeDisabled();
  fireEvent.click(button("查看当前版本"));
  expect(await screen.findByText("新版本")).toBeVisible();
  expect(request.mock.calls.some(([path]) => path === imports || path.endsWith("/rollback"))).toBe(false);
});

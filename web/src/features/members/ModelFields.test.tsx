import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import type { ProviderStatus } from "../../api/types";
import { providerStatus } from "../../test/provider";
import { setLocale } from "../../i18n";
import { saveModel } from "../accounts/defaultModel";
import { AgentDirectory, ModelFields } from "./ModelFields";

const base: ProviderStatus = {
  ...providerStatus,
  models: [{ id: "group/model-first", thinking_levels: ["off", "none", "high"], is_default: true, default_thinking_level: "none" }],
};
const orbit: ProviderStatus = {
  ...base, id: "orbit", display_name: "Orbit", transport: "rpc", models: undefined, install: "installed", version: "3.0",
  capabilities: { ...base.capabilities, connection_config: true },
  connection: {
    candidates: [{ provider: "group", model: "model", local_http: true }],
    resolved_model: { provider: "group", model: "model" },
  },
};

const trigger = () => screen.getByRole("button", { name: /^选择 Agent/ });
const search = () => screen.getByRole("searchbox");
const button = (name: string | RegExp) => screen.getByRole("button", { name });
const fields = () => Object.fromEntries(new FormData(screen.getByRole<HTMLFormElement>("form")));

it("模型浮层只回填一次，取消或点到外面时不应用草稿", async () => {
  const apply = vi.fn();
  render(<form aria-label="成员"><ModelFields providers={[base, orbit]} onApply={apply} /></form>);
  expect(trigger()).toHaveTextContent(/^选择 Agent \*$/);
  fireEvent.click(trigger());
  expect(trigger()).toHaveAttribute("aria-expanded", "true");
  expect(document.querySelector("dialog")).toBeNull();
  fireEvent.click(button("Orbit"));
  fireEvent.click(button("应用选择"));
  expect(trigger()).toHaveFocus();
  expect(trigger()).toHaveAttribute("aria-expanded", "false");
  expect(fields()).toMatchObject({ provider: "orbit" });
  expect(trigger()).toHaveTextContent("Orbit 默认模型 默认推理");
  expect(screen.queryByText(/HTTP 会明文传输/)).toBeNull();
  expect(apply).toHaveBeenCalledExactlyOnceWith({ agent: "orbit", model: "", level: "" });
  fireEvent.click(trigger());
  fireEvent.change(search(), { target: { value: "local" } });
  expect(search()).toHaveValue("local");
  await waitFor(() => expect(search()).toHaveFocus());
  fireEvent.click(button("本机助手"));
  fireEvent.pointerDown(document.body);
  expect(trigger()).toHaveAttribute("aria-expanded", "false");
  expect(fields()).toMatchObject({ provider: "orbit" });
  expect(apply).toHaveBeenCalledOnce();
});

it("跨 Agent 精确匹配优先，预览不回填，选择本地模型不显示 HTTP 提醒", async () => {
  const submit = vi.fn();
  render(<form aria-label="成员" onSubmit={submit}><ModelFields providers={[base, orbit]}
    initial={{ provider_id: "local", model: "group/model-first", thinking_level: "off" }} /></form>);
  const original = fields();
  fireEvent.click(trigger());
  expect(button("本机助手")).toHaveAccessibleDescription("未安装");
  expect(button("无 默认")).toHaveAttribute("aria-pressed", "false");
  expect(button("关闭")).toHaveAttribute("aria-pressed", "true");
  fireEvent.change(search(), { target: { value: "group/model" } });
  expect(button("Orbit")).toHaveAttribute("aria-pressed", "false");
  expect(button("Orbit")).toHaveAttribute("data-preview", "true");
  expect(screen.getByText("预览")).toBeVisible();
  expect(button("应用选择")).toBeDisabled();
  expect(screen.queryByRole("group", { name: "推理级别" })).toBeNull();
  expect(screen.queryByText(/HTTP 会明文传输/)).toBeNull();
  fireEvent.keyDown(search(), { key: "Enter", keyCode: 229 });
  expect(fields()).toEqual(original);
  expect(search()).toHaveValue("group/model");
  fireEvent.keyDown(search(), { key: "Enter" });
  expect(button("Orbit")).toHaveAttribute("aria-pressed", "true");
  expect(screen.queryByText(/HTTP 会明文传输/)).toBeNull();
  expect(screen.queryByRole("alert")).toBeNull();
  expect(fields()).toEqual(original);
  fireEvent.click(button("应用选择"));
  expect(fields()).toEqual({ provider: "orbit", model: "group/model", thinking: "", account: "" });
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  expect(screen.queryByText(/HTTP 会明文传输/)).toBeNull();
  expect(trigger()).toHaveFocus();
  expect(submit).not.toHaveBeenCalled();
});

it("目录未到、读取失败和搜索无匹配保留不同原因及查询，不覆盖已保存的选择", () => {
  const retry = vi.fn();
  const view = (loading: boolean, error?: string, providers: ProviderStatus[] = []) =>
    <AgentDirectory value={{ retry, loading, error }}><form aria-label="成员">
      <ModelFields providers={providers} initial={{ provider_id: "local", model: "old", thinking_level: "original" }} />
    </form></AgentDirectory>;
  const { rerender } = render(view(true));
  const original = fields();
  fireEvent.keyDown(trigger(), { key: "ArrowDown", isComposing: true });
  expect(screen.queryByRole("dialog")).toBeNull();
  fireEvent.keyDown(trigger(), { key: "ArrowDown" });
  expect(screen.getByRole("status")).toHaveTextContent("正在读取 Agent 目录");
  fireEvent.change(search(), { target: { value: "local" } });
  fireEvent.keyDown(search(), { key: "Enter" });
  expect(button("应用选择")).toBeDisabled();
  rerender(view(false, "连接已断开"));
  expect(screen.getByRole("alert")).toHaveTextContent("连接已断开");
  expect(screen.queryByRole("status")).toBeNull();
  expect(button("应用选择")).toBeDisabled();
  fireEvent.click(button("重试"));
  expect(retry).toHaveBeenCalledOnce();
  rerender(view(false, "更新失败", [base]));
  expect(screen.getByRole("alert")).toHaveTextContent("更新失败 当前显示上次读取的目录。");
  expect(search()).toHaveValue("local");
  expect(button("本机助手")).toBeEnabled();
  fireEvent.click(button("重试"));
  expect(retry).toHaveBeenCalledTimes(2);
  expect(fields()).toEqual(original);
  rerender(view(false, undefined, [base]));
  expect(screen.queryByRole("alert")).toBeNull();
  expect(search()).toHaveValue("local");
  fireEvent.change(search(), { target: { value: "missing" } });
  expect(screen.getByRole("status")).toHaveTextContent("没有匹配");
  expect(button("应用选择")).toBeDisabled();
  fireEvent.change(search(), { target: { value: "" } });
  expect(button(/original 已保存 当前型号未列出/)).toBeDisabled();
  fireEvent.click(button(/old.*不在当前目录/));
  const custom = screen.getByLabelText("模型 ID");
  expect(custom).toHaveFocus();
  expect(custom).toHaveValue("old");
  fireEvent.change(custom, { target: { value: "  " } });
  expect(button("应用选择")).toBeDisabled();
  expect(screen.getByText("请输入模型 ID")).toBeVisible();
  fireEvent.click(button("取消"));
  expect(fields()).toEqual(original);
});

it("默认和手动型号均无 HTTP 提醒，手动输入只在应用时去空白并重置推理", () => {
  render(<form aria-label="成员"><ModelFields providers={[base, orbit]} /></form>);
  fireEvent.click(trigger());
  fireEvent.click(button("Orbit"));
  expect(screen.queryByText(/HTTP 会明文传输/)).toBeNull();
  expect(button(/沿用 Agent 默认模型/)).toHaveAttribute("aria-pressed", "true");
  expect(button("group/model 默认")).toHaveAttribute("aria-pressed", "false");
  fireEvent.click(button("自定义模型"));
  const custom = screen.getByLabelText("模型 ID");
  fireEvent.change(custom, { target: { value: "  local/new/version  " } });
  expect(screen.queryByRole("group", { name: "推理级别" })).toBeNull();
  expect(screen.queryByText(/HTTP 会明文传输/)).toBeNull();
  fireEvent.click(button("应用选择"));
  expect(fields()).toMatchObject({ provider: "orbit", model: "local/new/version", thinking: "" });
  fireEvent.click(trigger());
  expect(button(/local\/new\/version.*当前选择.*不在当前目录/)).toHaveAttribute("aria-pressed", "true");
  expect(screen.queryByText(/已保存/)).toBeNull();
});

it("切换语言只翻译模型选项，不改服务商名称、未应用选择或表单值", () => {
  const view = () => <form aria-label="成员"><ModelFields providers={[base]}
    initial={{ provider_id: "local", model: "group/model-first", thinking_level: "off" }} /></form>;
  const { rerender } = render(view());
  fireEvent.click(trigger());
  fireEvent.click(button("高"));
  try {
    setLocale("en-US");
    rerender(view());
    expect(button("本机助手")).toHaveAccessibleDescription("Not installed");
    expect(button("High")).toHaveAttribute("aria-pressed", "true");
    expect(button("Off")).toHaveAttribute("aria-pressed", "false");
    expect(fields()).toMatchObject({ provider: "local", model: "group/model-first", thinking: "off" });
    fireEvent.click(button("Apply selection"));
    expect(fields()).toMatchObject({ provider: "local", model: "group/model-first", thinking: "high" });
  } finally {
    setLocale("zh-CN");
  }
  rerender(view());
  expect(trigger()).toHaveTextContent("本机助手 group/model-first 高");
});

it("新建偏好等目录就绪后应用，已有成员和模板保持原模型与推理选择", async () => {
  await saveModel({ provider_id: orbit.id, model: "group/model" });
  try {
    const view = (providers: ProviderStatus[]) => <form aria-label="新建"><ModelFields newAgent providers={providers} /></form>;
    const { rerender } = render(view([]));
    expect(fields()).toMatchObject({ provider: "", model: "" });
    rerender(view([orbit]));
    expect(fields()).toMatchObject({ provider: orbit.id, model: "group/model" });
    rerender(<form key="existing" aria-label="已有成员"><ModelFields providers={[base, orbit]}
      initial={{ provider_id: base.id, model: "existing", thinking_level: "high" }} /></form>);
    expect(fields()).toMatchObject({ provider: base.id, model: "existing", thinking: "high" });
    rerender(<form key="template" aria-label="模板"><ModelFields providers={[orbit]} /></form>);
    expect(fields()).toMatchObject({ provider: "", model: "" });
  } finally { await saveModel(); }
});

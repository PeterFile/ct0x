import { setLocale } from "../../i18n";
import { render, screen } from "@testing-library/react";
import { expect, it } from "vitest";
import type { ProviderStatus } from "../../api/types";
import { providerStatus } from "../../test/provider";
import { ProviderSummary } from "./ProviderReport";

const status: ProviderStatus = {
  ...providerStatus, id: "codex", display_name: "Codex", install: "installed", account: "logged_out", connectivity: "limited",
  version: "v2", transport: "pty", path: "/opt/codex",
  native_execution: { ready: false, reason: "原生运行需要本机权限。" },
  capabilities: { ...providerStatus.capabilities, terminal: true },
  observed_capabilities: { ...providerStatus.observed_capabilities, resume: true, compact: true, usage: true },
  evidence: "本机检测返回权限限制", checked_at: "0001-01-01T00:00:00Z",
  connectivity_evidence: { outcome: "model_rate_limited", observed_at: "2026-12-02T18:02:12.123+08:00" },
};

it("健康服务商不渲染顶部异常横幅，不暴露本地诊断", () => {
  const healthy: ProviderStatus = {
    ...providerStatus, id: "codex", display_name: "Codex", install: "installed", account: "logged_in", connectivity: "available",
    version: "v2", transport: "rpc", path: "/opt/codex", evidence: "已读取本机版本", checked_at: "2026-12-03T10:00:03Z",
    connection: {
      config_revision: "stat:0123456789abcdef".repeat(10),
      resolved_model: { provider: "openai", model: "gpt-5" },
    },
  };
  render(<ProviderSummary status={healthy} />);
  expect(screen.queryByRole("alert")).toBeNull();
  expect(screen.queryByText("本机发现说明")).toBeNull();
  expect(screen.queryByText(/stat:0123456789abcdef/)).toBeNull();
  expect(screen.queryByText(/\/opt\/codex|已读取本机版本|诊断详情/)).toBeNull();
});

it("保留登录、限流和权限说明，屏蔽原始路径、探测记录和执行细节", () => {
  render(<ProviderSummary status={status} />);
  const alert = screen.getByRole("alert");
  expect(alert).toHaveTextContent("当前未登录，请先在本机完成登录。");
  expect(alert).toHaveTextContent("模型请求被限流");
  expect(alert).toHaveTextContent("此终端仅供人工控制，不能用于成员执行。");
  expect(alert).toHaveTextContent("当前无法运行此服务，请检查本机权限。");
  expect(screen.queryByText(/\/opt\/codex|诊断详情|MCP|本机检测返回权限限制|原生运行需要本机权限|0001-/)).toBeNull();
});

it.each([
  ["codex", "提供方选择已保存，尚未完成检测", "服务商选择已保存，检测尚未完成。"],
  ["Pi", "模型选择已保存，尚未完成检测", "Pi 模型选择已保存，检测尚未完成。"],
])("只在 %s 确认选择但尚未检测时显示一次临时回执", (id, evidence, text) => {
  const saved: ProviderStatus = {
    ...providerStatus, id: id.toLowerCase(), display_name: id, install: "installed", path: "/selected", version: "v2", evidence,
    checked_at: "0001-01-01T00:00:00Z",
  };
  const view = (value: ProviderStatus) => <ProviderSummary status={value} />;
  const { rerender } = render(view(saved));
  expect(screen.getByRole("status")).toHaveTextContent(text);
  expect(screen.queryByText("诊断详情")).toBeNull();
  expect(screen.getAllByText(/选择已保存/)).toHaveLength(1);
  expect(screen.queryByText("/selected")).toBeNull();
  rerender(view({ ...saved, checked_at: "2026-12-21T11:00:00Z", evidence: "只核验了本机版本" }));
  expect(screen.queryByText(/选择已保存/)).toBeNull();
  expect(screen.queryByText("只核验了本机版本")).toBeNull();
});

it("检测发现的风险仍保持可见，普通介绍不占据配置区", () => {
  const healthy: ProviderStatus = { ...providerStatus, install: "installed", account: "logged_in" };
  const { rerender } = render(<ProviderSummary status={healthy} description="版本需要额外权限。" />);
  expect(screen.getByRole("alert")).toHaveTextContent("此服务有额外限制，连接前请查看服务说明。");
  rerender(<ProviderSummary status={healthy} description="本机发现的开发工具" />);
  expect(screen.queryByRole("alert")).toBeNull();
  expect(screen.queryByText("本机发现的开发工具")).toBeNull();
});

it("英文界面翻译检测状态并隐藏原始诊断", async () => {
  await setLocale("en-US");
  try {
    render(<ProviderSummary status={status} />);
    expect(screen.getByRole("alert")).toHaveTextContent("Model request rate limited");
    expect(screen.queryByText(/Diagnostic details|本机检测返回权限限制|MCP/)).toBeNull();
  } finally {
    await setLocale("zh-CN");
  }
});

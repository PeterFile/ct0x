import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { fireEvent, render, screen } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import { AlertBanner } from "./Alert";
import { Badge } from "./Badge";
import { EmptyState } from "./EmptyState";

it("受控提醒保留操作与关闭请求，交由调用方确定可见状态", () => {
  const change = vi.fn();
  const retry = vi.fn();
  render(<AlertBanner open variant="danger" title="载入失败" action={{ label: "重试", onClick: retry }}
    dismissible onOpenChange={change}>网络不可用</AlertBanner>);
  fireEvent.click(screen.getByRole("button", { name: "重试" }));
  expect(retry).toHaveBeenCalledOnce();
  fireEvent.click(screen.getByRole("button", { name: "关闭提示" }));
  expect(change).toHaveBeenCalledExactlyOnceWith(false);
  expect(screen.getByRole("alert")).toHaveTextContent("载入失败网络不可用");
});

it.each(["按钮", "链接"])("提醒操作%s禁用时变淡且不可触发，恢复后可以重试", kind => {
  const styles = readFileSync(resolve(import.meta.dirname, "notices.css"), "utf8");
  const retry = vi.fn();
  const href = kind === "链接" ? "#retry" : undefined;
  const banner = (disabled: boolean) => <>
    <style>{styles}</style>
    <AlertBanner title="载入失败" action={{ label: "重试", onClick: retry, href, disabled }} />
  </>;
  const { rerender } = render(banner(true));
  const action = screen.getByText("重试");
  if (href) {
    expect(action).toHaveAttribute("aria-disabled", "true");
    expect(action).not.toHaveAttribute("href");
  } else {
    expect(action).toBeDisabled();
  }
  expect(action).toHaveStyle({ opacity: "var(--opacity-disabled)", cursor: "not-allowed", scale: "none" });
  fireEvent.click(action);
  expect(retry).not.toHaveBeenCalled();

  rerender(banner(false));
  const enabled = screen.getByRole(href ? "link" : "button", { name: "重试" });
  if (href) expect(enabled).toHaveAttribute("href", href);
  expect(enabled).not.toHaveStyle({ opacity: "var(--opacity-disabled)" });
  fireEvent.click(enabled);
  expect(retry).toHaveBeenCalledOnce();
});

it("空态支持不同标题级别和次要操作，加载中不重复提交", () => {
  const save = vi.fn();
  const panel = (loading: boolean) => <EmptyState variant="error" title="暂无结果" headingAs="h4"
    primaryAction={{ label: "重试", onClick: save, loading }} secondaryAction={{ label: "帮助", href: "/help" }} />;
  const { rerender } = render(panel(true));
  expect(screen.getByRole("heading", { name: "暂无结果", level: 4 })).toBeInTheDocument();
  expect(screen.getByRole("link", { name: "帮助" })).toHaveAttribute("href", "/help");
  fireEvent.click(screen.getByRole("button", { name: "重试", busy: true }));
  expect(save).not.toHaveBeenCalled();
  rerender(panel(false));
  fireEvent.click(screen.getByRole("button", { name: "重试" }));
  expect(save).toHaveBeenCalledOnce();
});

it("状态切换的退场文字不会重复出现在按钮的可访问名称中", () => {
  const row = (label: string) => <button type="button">文件 <Badge>{label}</Badge></button>;
  const { rerender } = render(row("编辑中"));
  expect(screen.getByRole("button")).toHaveAccessibleName("文件 编辑中");
  rerender(row("已编辑"));
  expect(screen.getByRole("button")).toHaveAccessibleName("文件 已编辑");
  expect(screen.queryByRole("status")).toBeNull();
});

it("长徽章在容器内省略文字，按钮保留完整的状态名称", () => {
  const label = "等待处理" + "文件变更".repeat(12);
  render(<button type="button">任务 <Badge dot>{label}</Badge></button>);
  const text = screen.getByText(label);
  expect(text.closest(".ui-badge")).toHaveClass("max-w-full");
  expect(text).toHaveClass("truncate");
  expect(screen.getByRole("button")).toHaveAccessibleName("任务 " + label);
});

it("徽章只在启用播报时暴露实时状态，更新标签只播报最新值", () => {
  const { rerender } = render(<Badge tone="warning" dot>排队中</Badge>);
  expect(screen.queryByRole("status")).toBeNull();
  rerender(<Badge live tone="accent" dot>处理中</Badge>);
  expect(screen.getByRole("status")).toHaveTextContent("处理中");
  rerender(<Badge live tone="success" dot>已完成</Badge>);
  expect(screen.getByRole("status")).toHaveTextContent(/^已完成$/);
});

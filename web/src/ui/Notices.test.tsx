import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { MotionConfig } from "motion/react";
import { expect, it, vi } from "vitest";
import { AlertBanner } from "./Alert";
import { Badge } from "./Badge";
import { EmptyState } from "./EmptyState";

it.each(["关闭提示", "重试", "浏览"])("按住%s切换减少动态效果后恢复原尺寸，保留焦点和操作", async name => {
  const action = vi.fn();
  const view = (reduce: boolean) => <MotionConfig reducedMotion={reduce ? "always" : "never"}>
    <AlertBanner open title="请稍后重试" dismissible onOpenChange={action} />
    <EmptyState title="尚未添加项目" primaryAction={{ label: "重试", onClick: action }}
      secondaryAction={{ label: "浏览", href: "#list", onClick: action }} />
  </MotionConfig>;
  const { rerender } = render(view(false));
  const trigger = screen.getByRole(name === "浏览" ? "link" : "button", { name });
  const scale = () => getComputedStyle(trigger).transform || "none";
  trigger.focus();
  fireEvent.pointerDown(trigger, { pointerType: "mouse", button: 0 });
  await waitFor(() => expect(scale()).toContain("scale("));
  rerender(view(true));
  fireEvent.pointerUp(trigger, { pointerType: "mouse", button: 0 });
  await waitFor(() => expect(scale()).toBe("none"));
  rerender(view(false));
  expect(trigger).toHaveFocus();
  expect(scale()).toBe("none");
  expect(action).not.toHaveBeenCalled();
  fireEvent.click(trigger);
  expect(action).toHaveBeenCalledOnce();
});

it("减少动态效果时立即显示最新徽章、空态和提醒，不隐藏加载标记", () => {
  const view = (done: boolean) => <MotionConfig reducedMotion="always">
    <Badge dot>{done ? "已送达" : "发送中"}</Badge>
    <AlertBanner open={done} title="发送成功" />
    <EmptyState title="无其他记录" primaryAction={{ label: "读取", loading: true }} />
  </MotionConfig>;
  const { rerender } = render(view(false));
  rerender(view(true));
  for (const text of ["已送达", "发送成功", "无其他记录"]) expect(screen.getByText(text)).toBeVisible();
  const busy = screen.getByRole("button", { name: "读取" });
  expect(busy).toBeDisabled();
  expect(busy.querySelector("svg")).toBeVisible();
  expect(busy.querySelector("style")).toBeNull();
});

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

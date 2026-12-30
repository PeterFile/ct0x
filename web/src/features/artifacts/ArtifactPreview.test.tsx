import { fireEvent, render, screen } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import Preview from "./ArtifactPreview";
import type { PreviewProps } from "./preview";

vi.mock("./HtmlPreview", () => ({ default: () => <p>历史页面内容</p> }));
vi.mock("./TextPreview", () => ({ default: ({ mode }: { mode: string }) => <p>{mode === "source" ? "历史源码内容" : "文档"}</p> }));

const props: PreviewProps = {
  version: { id: "a", artifact_id: "file", version: 1, project_id: "p", channel_id: "c",
    run_id: "r", member_id: "m", path: "site/index.html", size: 21, source: "native", created_at: "" },
  url: "/v1", onAnnotate: vi.fn(), resourceURL: path => path,
};

it("定位网页意见时区分源码行和页面选文，仍能手动切换", async () => {
  const focused: PreviewProps = { ...props, focus: {
    id: "first", version_id: "a", anchor: { kind: "line", line: 4, label: "第 4 行" },
  } };
  const view = render(<Preview {...focused} />);
  expect(await screen.findByText("历史源码内容")).toBeVisible();
  fireEvent.click(screen.getByRole("button", { name: "页面" }));
  expect(await screen.findByText("历史页面内容")).toBeVisible();
  view.rerender(<Preview {...focused} focus={{ ...focused.focus! }} />);
  expect(await screen.findByText("历史源码内容")).toBeVisible();
  fireEvent.click(screen.getByRole("button", { name: "页面" }));
  expect(await screen.findByText("历史页面内容")).toBeVisible();
  fireEvent.click(screen.getByRole("button", { name: "源码" }));
  expect(await screen.findByText("历史源码内容")).toBeVisible();
  view.rerender(<Preview {...props} focus={{
    id: "second", version_id: "a", anchor: { kind: "text", target: "#title", quote: "标题", label: "页面文字" },
  }} />);
  expect(await screen.findByText("历史页面内容")).toBeVisible();
});

it("未知文件只提供原件下载，避免主动执行", () => {
  const { container } = render(<Preview {...props} version={{ ...props.version, path: "unknown.bin" }} />);
  expect(screen.getByText("此格式暂不支持在线预览")).toBeVisible();
  expect(screen.getByRole("link", { name: /下载 v1/ })).toHaveAttribute("download", "unknown.bin");
  expect(container.querySelector("iframe,embed,object,script")).toBeNull();
});

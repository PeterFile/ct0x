import { fireEvent, render, screen } from "@testing-library/react";
import { expect, it } from "vitest";
import { Facts, TechnicalFacts } from "./shared";

it("没有可读字段时不占空行，也不提供空的技术标识开关", () => {
  const rows = [["未提供", null], ["未传", undefined], ["空白", " \n "], ["无记录", []], ["未满足", false]] as const;
  const { container } = render(<><Facts rows={rows} /><TechnicalFacts rows={rows} /></>);
  expect(container).toBeEmptyDOMElement();
});

it("保留零值、明确的不适用和未知，技术值保持原样可选取", () => {
  const original = "  worktree/归档  ";
  render(<>
    <Facts rows={[["耗时", 0], ["费用", "未知"], ["范围", "不适用"], ["版本", "未取得"], ["说明", " "]]} />
    <TechnicalFacts description="本次记录" rows={[
      ["路径", original], ["位置", 0], ["轮次", null], ["原文", <a href="#source">定位消息</a>],
    ]} />
  </>);
  expect(screen.getByText("耗时").nextSibling).toHaveTextContent("0");
  for (const value of ["未知", "不适用", "未取得"]) expect(screen.getByText(value)).toBeVisible();
  expect(screen.queryByText("说明")).toBeNull();
  const label = screen.getByText("查看技术标识");
  expect(label).toHaveAccessibleDescription("本次记录");
  expect(screen.getByText("路径")).not.toBeVisible();
  fireEvent.click(label);
  expect(screen.getByText("路径").nextElementSibling?.querySelector("code")?.textContent).toBe(original);
  expect(screen.getByText("位置").nextElementSibling?.querySelector("code")).toHaveTextContent("0");
  expect(screen.getByRole("link", { name: "定位消息" })).toHaveAttribute("href", "#source");
  expect(screen.queryByText("轮次")).toBeNull();
});

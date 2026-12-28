import { fireEvent, render, screen } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import { formatDateTime, formatShortDateTime } from "./format";
import { Facts, PickList, RecordView, TechnicalFacts, TimeHint } from "./RecordDisplay";

it("Facts 与 TechnicalFacts 过滤空白字段并保留零值、可展开技术标识", () => {
  const emptyRows = [["未提供", null], ["未传", undefined], ["空白", " \n "], ["无记录", []], ["未满足", false]] as const;
  const { container, rerender } = render(<><Facts rows={emptyRows} /><TechnicalFacts rows={emptyRows} /></>);
  expect(container).toBeEmptyDOMElement();

  const original = "  worktree/归档  ";
  rerender(<>
    <Facts rows={[["耗时", 0], ["费用", "未知"], ["范围", "不适用"], ["版本", "未取得"], ["说明", " "]]} />
    <TechnicalFacts description="本次记录" rows={[
      ["路径", original], ["位置", 0], ["轮次", null], ["原文", <a href="#source">定位消息</a>],
    ]} />
  </>);
  expect(screen.getByText("耗时").nextSibling).toHaveTextContent("0");
  for (const text of ["未知", "不适用", "未取得"]) expect(screen.getByText(text)).toBeVisible();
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

it("TimeHint 输出可点击时间戳与清晰中文 aria-label 和 aria-description，处理零值与无效时间", () => {
  const at = "2026-12-20T11:30:19Z";
  const sameDay = "2026-12-20T09:00:00Z";
  const full = formatDateTime(at);
  const { rerender } = render(<TimeHint at={at} label="记录于" short />);
  const button = screen.getByRole("button", { name: `记录于 ${full}` });
  expect(button).toHaveAttribute("data-tip-on-click");
  expect(button).toHaveAttribute("data-tip", `${full} ${at}`);
  expect(button).toHaveAccessibleDescription(`${full} ${at}`);
  expect(button.querySelector("time")).toHaveAttribute("datetime", at);
  expect(button.querySelector("time")).toHaveTextContent(formatShortDateTime(at));

  rerender(<TimeHint at={at} sameDayAs={sameDay} />);
  const sameDayButton = screen.getByRole("button", { name: full });
  expect(sameDayButton).toHaveAccessibleDescription(`${full} ${at}`);

  rerender(<TimeHint at="0001-01-01T00:00:00Z" />);
  const zero = screen.getByRole("button", { name: "未检测" });
  expect(zero).toHaveAccessibleDescription("0001-01-01T00:00:00Z");

  rerender(<TimeHint at="invalid-time" />);
  const invalid = screen.getByRole("button", { name: "无效时间" });
  expect(invalid).toHaveAccessibleDescription("invalid-time");

  rerender(<TimeHint at="0001-01-01T00:00:00Z" empty="时间未检测" fallbackAsText />);
  expect(screen.queryByRole("button")).toBeNull();
  expect(screen.getByText("时间未检测")).toBeVisible();
});

it("PickList 渲染空态与选中态，RecordView 在进入和退出详情时管理焦点", () => {
  const pick = vi.fn();
  const select = vi.fn();
  const { rerender } = render(
    <RecordView listLabel="条目列表" detailLabel="条目详情" createLabel="新建条目" selected={undefined} onSelect={select}
      list={<PickList items={[]} onPick={pick} render={item => item.id} empty="暂无条目" />}>
      <p>详情正文</p>
    </RecordView>,
  );
  expect(screen.getByText("暂无条目")).toBeVisible();
  expect(screen.queryByRole("status")).toBeNull();
  expect(screen.queryByRole("heading", { name: "暂无条目" })).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "新建条目" }));
  expect(select).toHaveBeenCalledWith(null);

  const view = (selected?: string) => (
    <RecordView listLabel="条目列表" detailLabel="条目详情" selected={selected} onSelect={select}
      list={<PickList items={[{ id: "a", title: "第一项" }]} selected={selected} onPick={pick} render={item => item.title} empty="暂无条目" />}>
      <p>详情正文</p>
    </RecordView>
  );
  rerender(view());
  const row = screen.getByRole("button", { name: "第一项" });
  fireEvent.click(row);
  expect(pick).toHaveBeenCalledWith({ id: "a", title: "第一项" });
  rerender(view("a"));
  expect(row).toHaveAttribute("aria-pressed", "true");
  const detail = screen.getByRole("region", { name: "条目详情" });
  expect(detail).toHaveFocus();
  const back = screen.getByRole("button", { name: "返回条目列表" });
  expect(back.parentElement).toBe(detail);
  fireEvent.click(back);
  expect(select).toHaveBeenLastCalledWith(undefined);
  rerender(view());
  expect(detail).not.toBeInTheDocument();
  expect(row).toHaveAttribute("aria-pressed", "false");
  expect(row).toHaveFocus();
});

it.each([true, false])("退出新建时回焦到原入口，入口禁用后回到搜索，不提交外层表单，显示文字=%s", showCreateLabel => {
  const select = vi.fn();
  const submit = vi.fn();
  const view = (selected?: null, disabled = false) => <form onSubmit={event => { event.preventDefault(); submit(); }}>
    <RecordView listLabel="技能列表" detailLabel="技能详情" createLabel="新建技能" selected={selected}
      toolbar={<input type="search" aria-label="搜索技能" />} showCreateLabel={showCreateLabel}
      createDisabled={disabled} onSelect={select} list={null}>
      <p>草稿</p>
    </RecordView>
  </form>;
  const { rerender } = render(view());
  const create = screen.getByRole("button", { name: "新建技能" });
  if (!showCreateLabel) expect(create).toHaveAttribute("data-tip", "新建");
  fireEvent.click(create);
  expect(select).toHaveBeenCalledExactlyOnceWith(null);
  rerender(view(null));
  expect(screen.getByRole("region", { name: "技能详情" })).toHaveFocus();
  fireEvent.click(screen.getByRole("button", { name: "退出新建" }));
  expect(select).toHaveBeenLastCalledWith(undefined);
  rerender(view());
  expect(create).toHaveFocus();
  fireEvent.click(create);
  rerender(view(null, true));
  expect(create).toBeDisabled();
  fireEvent.click(screen.getByRole("button", { name: "返回技能列表" }));
  rerender(view(undefined, true));
  expect(screen.getByRole("searchbox", { name: "搜索技能" })).toHaveFocus();
  expect(submit).not.toHaveBeenCalled();
});

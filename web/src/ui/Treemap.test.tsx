import { act, fireEvent, render, screen } from "@testing-library/react";
import { MotionConfig } from "motion/react";
import { expect, it, vi } from "vitest";
import { Treemap, type TreemapNode } from "./Treemap";
import { treemapLayout } from "./treemapLayout";

const node = (id: string, value: number, children?: TreemapNode[]) => ({ id, label: id, value, children });

it("按正权重分区，同权项顺序不变，子项按父块归一化并显示全图占比", () => {
  const data = [node("乙", 10, [node("甲组", 1), node("乙组", 3)]), node("甲", 90), node("空", 0)];
  const { rerender } = render(<Treemap aria-label="任务" data={data} />);
  const tiles = screen.getAllByRole("img");
  expect(tiles).toHaveLength(4);
  expect(tiles[0]).toHaveAccessibleName("甲，数值 90，占比 90%");
  expect(tiles[1]).toHaveTextContent("乙10");
  expect(tiles[1]).not.toHaveTextContent("·");
  expect(tiles[2]).toHaveAccessibleName("乙组，数值 3，占比 8%");
  act(() => tiles[2].focus());
  expect(screen.getByRole("tooltip")).toHaveTextContent("乙组数值3占比8%");
  fireEvent.keyDown(tiles[2], { key: "ArrowDown" });
  expect(tiles[3]).toHaveFocus();
  expect(screen.getByRole("tooltip")).toHaveTextContent("甲组数值1占比3%");
  fireEvent.keyDown(tiles[3], { key: "Escape" });
  expect(screen.queryByRole("tooltip")).toBeNull();
  expect(tiles[3]).toHaveFocus();
  rerender(<Treemap aria-label="任务" data={[node("乙", 2), node("甲", 2)]} />);
  const pair = screen.getAllByRole("img");
  expect(pair[0]).toHaveAccessibleName("乙，数值 2，占比 50%");
  expect(pair[1]).toHaveAccessibleName("甲，数值 2，占比 50%");
});

it("零值和无效权重不占面积，单项填满画布，空数据清除当前提示", () => {
  const invalid = [node("零", 0), node("负", -5), node("缺报", NaN), node("无效", Infinity)];
  const { container, rerender } = render(<Treemap aria-label="项目" data={[...invalid, node("唯一", 1)]} />);
  const tile = screen.getByRole("img");
  expect(tile).toHaveAccessibleName("唯一，数值 1，占比 100%");
  expect(tile).toHaveStyle({ width: "100%", height: "100%" });
  fireEvent.pointerEnter(tile);
  expect(screen.getByRole("tooltip")).toHaveTextContent("唯一");
  rerender(<Treemap aria-label="项目" data={invalid} />);
  expect(container).toBeEmptyDOMElement();
  rerender(<Treemap aria-label="项目" data={[node("唯一", 2)]} />);
  expect(screen.getByRole("img")).toHaveAccessibleName("唯一，数值 2，占比 100%");
  expect(screen.queryByRole("tooltip")).toBeNull();
});

it("鼠标离开后关闭提示，方向键只预览，按回车或空格和点击使用原始标识", () => {
  const select = vi.fn();
  const data = [node("", 4), node("次项", 1)];
  render(<MotionConfig reducedMotion="always">
    <Treemap aria-label="分布" data={data} selection={{ selected: "次项", select }} />
  </MotionConfig>);
  const [first, second] = screen.getAllByRole("option");
  expect(second).toHaveAttribute("tabindex", "0");
  expect(second).toHaveAttribute("aria-selected", "true");
  expect(first).toHaveAttribute("tabindex", "-1");
  fireEvent.pointerEnter(second);
  expect(screen.getByRole("tooltip")).toHaveTextContent("次项");
  fireEvent.pointerLeave(second);
  expect(screen.queryByRole("tooltip")).toBeNull();
  act(() => second.focus());
  fireEvent.keyDown(second, { key: "Home" });
  expect(first).toHaveFocus();
  fireEvent.keyDown(first, { key: "Enter", isComposing: true });
  expect(select).not.toHaveBeenCalled();
  fireEvent.keyDown(first, { key: "Enter" });
  fireEvent.keyDown(first, { key: "End" });
  fireEvent.keyDown(second, { key: " " });
  fireEvent.click(first);
  expect(select.mock.calls).toEqual([[""], ["次项"], [""]]);
});

it("窄图内 200 个正值均有面积，不重叠且不越界", () => {
  const rows = Array.from({ length: 200 }, (_, i) => node(String(i), i + 1));
  const tiles = treemapLayout(rows, 240, 135);
  expect(tiles).toHaveLength(200);
  for (const [i, tile] of tiles.entries()) {
    expect(tile.width).toBeGreaterThan(0);
    expect(tile.height).toBeGreaterThan(0);
    expect(tile.left).toBeGreaterThanOrEqual(0);
    expect(tile.top).toBeGreaterThanOrEqual(0);
    expect(tile.left + tile.width).toBeLessThanOrEqual(240.001);
    expect(tile.top + tile.height).toBeLessThanOrEqual(135.001);
    expect(tiles.slice(i + 1).some(next => tile.left < next.left + next.width && next.left < tile.left + tile.width &&
      tile.top < next.top + next.height && next.top < tile.top + tile.height)).toBe(false);
  }
});

it("极小项的间隔随面积收缩，保留可读的精确值", () => {
  const rows = [node("大项", 1e18), node("小项", 2), node("最小项", 1)];
  const tiles = treemapLayout(rows, 240, 120);
  for (const tile of tiles) {
    expect(tile.width).toBeGreaterThan(0);
    expect(tile.height).toBeGreaterThan(0);
    expect(tile.left + tile.width).toBeLessThanOrEqual(240.001);
    expect(tile.top + tile.height).toBeLessThanOrEqual(120.001);
  }
  render(<Treemap aria-label="项目" data={rows} />);
  const tiny = screen.getByRole("img", { name: "最小项，数值 1，占比 <1%" });
  act(() => tiny.focus());
  expect(screen.getByRole("tooltip")).toHaveTextContent("最小项数值1占比<1%");
});

it("占比模式按余数分配百分比，色块只展示名称和占比，轻触后保留精确值", () => {
  const data = ["甲", "乙", "丙"].map(id => node(id, 12480));
  render(<Treemap aria-label="分布" data={data} labelMode="share" valueLabel="Token" format={n => n.toLocaleString("en-US")} />);
  const tiles = screen.getAllByRole("img");
  expect(tiles.map(tile => tile.textContent)).toEqual(["甲34%", "乙33%", "丙33%"]);
  expect(tiles[0]).toHaveAccessibleName("甲，Token 12,480，占比 34%");
  fireEvent.pointerDown(tiles[0], { pointerType: "touch" });
  fireEvent.pointerLeave(tiles[0], { pointerType: "touch" });
  expect(screen.getByRole("tooltip")).toHaveTextContent("甲Token12,480占比34%");
  fireEvent.pointerDown(document.body);
  expect(screen.queryByRole("tooltip")).toBeNull();
});

it("占比模式不把极小正值说成零，单分类仍可用键盘取得精确读数", () => {
  const { rerender } = render(<Treemap aria-label="分布" data={[node("甲", 2000), node("乙", 1)]} labelMode="share" />);
  expect(screen.getAllByRole("img")[1]).toHaveAccessibleName("乙，数值 1，占比 <1%");
  rerender(<Treemap aria-label="分布" data={[node("甲", 2000)]} labelMode="share" />);
  const only = screen.getByRole("img");
  expect(only.textContent).toBe("甲100%");
  act(() => only.focus());
  expect(screen.getByRole("tooltip")).toHaveTextContent("甲数值2000占比100%");
  fireEvent.keyDown(only, { key: "Escape" });
  expect(screen.queryByRole("tooltip")).toBeNull();
});

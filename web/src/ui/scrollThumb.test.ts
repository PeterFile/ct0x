import { expect, it } from "vitest";
import { scrollThumb } from "./scrollThumb";

it("内容缩短后保留真实差值，横纵滚动容器均可据此隐藏滑块", () => {
  expect(scrollThumb(200, 160, 188).range).toBe(-40);
  expect(scrollThumb(200, 200, 188).range).toBe(0);
});

it("按实际可见比例计算小数像素，拖动行程与滑块长度合计为轨道长度", () => {
  const { length, travel, range } = scrollThumb(121.5, 405, 320.5);
  expect(length).toBeCloseTo(96.15);
  expect(travel).toBeCloseTo(224.35);
  expect(range).toBe(283.5);
  expect(scrollThumb(.13, .5, 400).length).toBeCloseTo(104);
});

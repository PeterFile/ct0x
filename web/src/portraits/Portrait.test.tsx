import { render, waitFor } from "@testing-library/react";
import { expect, it } from "vitest";
import { defaultAppearance, shapes, tints } from "./appearance";
import { Portrait } from "./Portrait";

it.each(shapes)("$name 的空闲、工作和回复姿态有不同的双眼轮廓，各自使用独立蒙版", async shape => {
  const appearance = { shape, tint: tints[2] };
  const { container } = render(<>
    <Portrait appearance={appearance} size={36} mood="idle" />
    <Portrait appearance={appearance} size={36} mood="working" />
    <Portrait appearance={appearance} size={36} mood="responding" />
  </>);
  await waitFor(() => {
    for (const side of ["first", "last"]) {
      const eyes = container.querySelectorAll(`.avatar-eyes path[d]:${side}-child`);
      expect(new Set(Array.from(eyes, eye => eye.getAttribute("d"))).size).toBe(3);
    }
  });
  const faces = container.querySelectorAll(".avatar-art");
  const masks = Array.from(faces, face => face.querySelector("mask")!.id);
  expect(new Set(masks).size).toBe(3);
  faces.forEach((face, index) => {
    expect(face).toHaveAttribute("data-shape", shape.id);
    expect(face).toHaveAttribute("fill", shape.id === "pumpkin" ? "#FF6700" : appearance.tint.color);
    expect(face.querySelector("[mask]")).toHaveAttribute("mask", `url(#${masks[index]})`);
  });
});

it("思考的三点、等待的五个环绕点和待答的感叹号共用成员自己的中心轮廓", async () => {
  const appearance = defaultAppearance("a");
  const { container, rerender } = render(<Portrait appearance={appearance} size={22} mood="thinking" />);
  const center = () => container.querySelector(".avatar-core path")?.getAttribute("d");
  await waitFor(() => expect(container.querySelectorAll(".avatar-symbol circle")).toHaveLength(2));
  const core = center();
  expect(core).toMatch(/^M/);
  expect(container.querySelector(".avatar-eyes")).toBeNull();
  rerender(<Portrait appearance={appearance} size={22} mood="waiting" />);
  expect(container.querySelectorAll(".avatar-symbol circle")).toHaveLength(5);
  expect(center()).toBe(core);
  rerender(<Portrait appearance={appearance} size={22} mood="question" />);
  expect(container.querySelector(".avatar-symbol circle")).toBeNull();
  expect(container.querySelector(".avatar-symbol path")).toHaveAttribute("d");
  expect(center()).toBe(core);
  rerender(<Portrait appearance={defaultAppearance("b")} size={22} mood="question" />);
  await waitFor(() => expect(center()).toMatch(/^M/));
  expect(center()).not.toBe(core);
});

it.each(["blocked", "completed"] as const)("%s 表情改变双眼，回到历史头像时恢复原状", mood => {
  const appearance = defaultAppearance("a");
  const { container, rerender } = render(<Portrait appearance={appearance} size={28} mood={mood} />);
  expect(container.querySelectorAll("mask .avatar-expression path[d]")).toHaveLength(2);
  rerender(<Portrait appearance={appearance} size={28} />);
  expect(container.querySelector(".avatar-expression")).toBeNull();
  expect(container.querySelectorAll("mask .avatar-eyes path[d]")).toHaveLength(2);
  expect(container.querySelector(".avatar-art")).not.toHaveAttribute("data-mood");
});

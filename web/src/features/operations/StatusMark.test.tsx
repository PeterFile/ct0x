import { render } from "@testing-library/react";
import { expect, it } from "vitest";
import { Avatar } from "../../Avatar";
import { StatusMark } from "./StatusMark";

it("任务与头像分别随执行状态退出运行指示", () => {
  const view = render(<><StatusMark state="running" /><Avatar id="a" mood="working" size={40} /></>);
  const rings = () => view.container.querySelectorAll(".status-mark[data-state=running] circle, [data-mood=working] .avatar-mark path");
  expect(rings()).toHaveLength(2);
  view.rerender(<><StatusMark state="completed" /><Avatar id="a" mood="completed" size={40} /></>);
  expect(rings()).toHaveLength(0);
});

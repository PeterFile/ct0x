import { render, waitFor } from "@testing-library/react";
import { expect, it } from "vitest";
import { Avatar } from "../../Avatar";
import { StatusMark } from "./StatusMark";

it("任务运行时保留独立的缺口圆环，完成时圆环闭合并显示勾号", async () => {
  const view = render(<><StatusMark state="running" /><Avatar id="a" mood="working" size={40} /></>);
  expect(view.container.querySelector(".status-mark[data-state=running] circle")).toHaveAttribute("stroke-dasharray");
  expect(view.container.querySelector(".status-mark path")).toBeNull();
  await waitFor(() => expect(view.container.querySelector(".avatar-art[data-mood=working] > svg path")).toHaveAttribute("d"));
  view.rerender(<><StatusMark state="completed" /><Avatar id="a" mood="completed" size={40} /></>);
  expect(view.container.querySelector(".status-mark[data-state=running], .avatar-art[data-mood=working]")).toBeNull();
  expect(view.container.querySelector(".status-mark[data-state=completed] circle")).not.toHaveAttribute("stroke-dasharray");
  expect(view.container.querySelector(".status-mark path")).toHaveAttribute("d");
  expect(view.container.querySelector(".avatar-art[data-mood=completed] > svg path")).toHaveAttribute("d");
});

import { act, render, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import type { LiveRunActivity } from "../../api/liveActivity";
import { MemberActivity } from "../members/MemberActivity";
import { ActiveAvatar } from "../members/MemberAvatar";
import { LiveStep } from "./LiveActivity";
import { progressKey } from "./ProgressVisibility";

const run: LiveRunActivity = {
  member_id: "member", turn_id: "turn", text: "正在核对", closed: false, sequence: 1,
  state: "running", phase: "working", cropped: false, steerable: true,
  parts: [{ kind: "tool", order: 1, at: 0, tool: { kind: "read", state: "running", index: 1, summary: "原文.md" } }],
};

afterEach(() => vi.unstubAllGlobals());

it("只有相同轮次和完整目标在聊天可见时才合并名单目标与正文动作", () => {
  let visible: (ratio: number) => void;
  let resize: () => void;
  vi.stubGlobal("IntersectionObserver", class {
    constructor(notify: IntersectionObserverCallback) {
      visible = ratio => act(() => notify([{
        intersectionRatio: ratio, isIntersecting: ratio > 0, intersectionRect: { width: 100 },
      } as IntersectionObserverEntry], this as unknown as IntersectionObserver));
    }
    observe() {}
    disconnect() {}
  });
  vi.stubGlobal("ResizeObserver", class {
    constructor(notify: () => void) { resize = () => act(notify); }
    observe() {}
    disconnect() {}
  });
  function view(other = run, parallel = false, show = true) {
    return <MemberActivity runs={new Map([[run.turn_id, run]])} fresh offline={false} decisions={[]}>
      {show && <div className="live-progress"><LiveStep run={run} target="聊天" fresh /></div>}
      <ActiveAvatar id={other.member_id} bodyTurn={progressKey(other)} name="林" />
      <LiveStep run={other} target="名单" roster parallel={parallel} fresh />
    </MemberActivity>;
  }
  const { rerender, container } = render(view());
  const label = container.querySelector(".live-progress .live-step-action")!;
  const summary = screen.getByRole("button", { name: /^名单/ });
  const avatar = screen.getByRole("img").querySelector(".avatar-art")!;
  let width = 90;
  Object.defineProperties(label, { clientWidth: { get: () => width }, scrollWidth: { value: 90 } });
  expect(summary).toHaveTextContent("原文.md");
  visible!(1);
  expect(summary).not.toHaveTextContent("原文.md");
  expect(summary).toHaveAccessibleName(/原文.md.*进行中/);
  expect(avatar).not.toHaveAttribute("data-mood");
  width = 72;
  resize!();
  expect(summary).toHaveTextContent("原文.md");
  width = 90;
  resize!();
  expect(summary).not.toHaveTextContent("原文.md");
  rerender(view({ ...run, turn_id: "other" }));
  expect(summary).toHaveTextContent("原文.md");
  rerender(view({ ...run, parts: [{ kind: "tool", at: 1, order: 2, tool: { kind: "read", state: "running", index: 2, summary: "附件.md" } }] }));
  expect(summary).toHaveTextContent("附件.md");
  rerender(view(run, true));
  expect(summary).toHaveTextContent("原文.md");
  rerender(view());
  visible!(0.7);
  expect(summary).toHaveTextContent("原文.md");
  expect(screen.getByRole("img").querySelector(".avatar-art")).toHaveAttribute("data-mood", "working");
  visible!(1);
  rerender(view(run, false, false));
  expect(summary).toHaveTextContent("原文.md");
  expect(screen.getByRole("img")).toHaveAccessibleName("林 · 正在执行");
});

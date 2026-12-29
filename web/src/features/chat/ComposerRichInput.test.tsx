import { useRef, useState } from "react";
import { act, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { ComposerRichInput, type ComposerCompletionAnimation } from "./ComposerRichInput";
import type { ComposerToken } from "./composerTokens";

afterEach(() => {
  vi.restoreAllMocks();
  vi.useRealTimers();
});

function Harness({
  initialValue = "",
  tokens = [],
  completion = null,
  onCompletionSettled,
}: {
  initialValue?: string;
  tokens?: ComposerToken[];
  completion?: ComposerCompletionAnimation | null;
  onCompletionSettled?: (tokenId: string) => void;
}) {
  const [value, setValue] = useState(initialValue);
  const textareaRef = useRef<HTMLTextAreaElement>(null);
  return (
    <ComposerRichInput
      textareaRef={textareaRef}
      value={value}
      placeholder="描述任务，或 @ 提及 Bot"
      ariaLabel="消息"
      tokens={tokens}
      completion={completion}
      onCompletionSettled={onCompletionSettled}
      onChange={event => setValue(event.target.value)}
      onKeyDown={vi.fn()}
    />
  );
}

describe("ComposerRichInput", () => {
  it("animates newly typed characters and preserves native textarea value and accessibility", () => {
    vi.useFakeTimers();
    const { container } = render(<Harness />);
    const input = screen.getByRole<HTMLTextAreaElement>("textbox", { name: "消息" });
    expect(container.querySelector(".composer-rich-placeholder")).toHaveTextContent("描述任务，或 @ 提及 Bot");

    fireEvent.change(input, { target: { value: "h" } });
    expect(input).toHaveValue("h");
    expect(container.querySelectorAll(".composer-char-enter")).toHaveLength(1);
    expect(container.querySelector(".composer-char-enter")).toHaveTextContent("h");

    act(() => {
      vi.advanceTimersByTime(220);
    });
    expect(container.querySelectorAll(".composer-char-enter")).toHaveLength(0);
    expect(container.querySelector(".composer-rich-mirror")).toHaveTextContent("h");
  });

  it("keeps surrogate-pair emoji intact inside a single animated span and clears anims on large paste", () => {
    vi.useFakeTimers();
    const { container } = render(<Harness />);
    const input = screen.getByRole<HTMLTextAreaElement>("textbox", { name: "消息" });

    fireEvent.change(input, { target: { value: "😀" } });
    const animated = container.querySelectorAll(".composer-char-enter");
    expect(animated).toHaveLength(1);
    expect(animated[0]).toHaveTextContent("😀");

    fireEvent.change(input, { target: { value: "😀 pasted long content" } });
    expect(container.querySelectorAll(".composer-char-enter")).toHaveLength(0);
  });

  it("renders skill tokens as neutral pills and member or task tokens as blue pills", () => {
    const tokens: ComposerToken[] = [
      { id: "s1", kind: "skill", start: 0, end: 10, text: "/summarize", entityId: "skill-1" },
      { id: "m1", kind: "member", start: 15, end: 22, text: "@Gemini", entityId: "member-1" },
    ];
    const { container } = render(
      <Harness initialValue="/summarize ask @Gemini now" tokens={tokens} />,
    );
    const pills = container.querySelectorAll<HTMLSpanElement>(".composer-token");
    expect(pills).toHaveLength(2);
    expect(pills[0]).toHaveAttribute("data-kind", "skill");
    expect(pills[0]).toHaveTextContent("/summarize");
    expect(pills[1]).toHaveAttribute("data-kind", "member");
    expect(pills[1]).toHaveTextContent("@Gemini");
  });

  it("reveals autocomplete suffix character-by-character before blooming into a pill without resetting on parent rerender", () => {
    let now = 1000;
    const rafQueue: FrameRequestCallback[] = [];
    vi.stubGlobal("requestAnimationFrame", vi.fn((cb: FrameRequestCallback) => {
      rafQueue.push(cb);
      return rafQueue.length;
    }));
    vi.stubGlobal("cancelAnimationFrame", vi.fn());

    const token: ComposerToken = {
      id: "m1",
      kind: "member",
      start: 4,
      end: 11,
      text: "@Gemini",
      entityId: "gemini",
    };
    const onSettled = vi.fn();
    const completion: ComposerCompletionAnimation = { tokenId: "m1", prefixLength: 3, startedAt: now };
    const { container, rerender } = render(
      <Harness
        initialValue="ask @Gemini"
        tokens={[token]}
        completion={completion}
        onCompletionSettled={onSettled}
      />,
    );

    expect(screen.getByRole("textbox", { name: "消息" })).toHaveValue("ask @Gemini");
    expect(container.querySelector(".composer-token-typing")).toHaveTextContent("@Ge");
    expect(container.querySelector(".composer-token")).toBeNull();

    act(() => {
      now += 26;
      rafQueue.shift()?.(now);
    });
    expect(container.querySelector(".composer-token-typing")).toHaveTextContent("@Gemi");

    rerender(
      <Harness
        initialValue="ask @Gemini"
        tokens={[{ ...token }]}
        completion={completion}
        onCompletionSettled={() => onSettled("rerendered")}
      />,
    );
    expect(container.querySelector(".composer-token-typing")).toHaveTextContent("@Gemi");

    act(() => {
      now += 140;
      rafQueue.shift()?.(now);
    });
    expect(onSettled).toHaveBeenCalledWith("rerendered");
    expect(container.querySelector(".composer-token")).toHaveTextContent("@Gemini");
  });
});

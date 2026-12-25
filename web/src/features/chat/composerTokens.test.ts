import { describe, expect, it } from "vitest";
import {
  computeInsertedCharRange,
  detectComposerTrigger,
  extractChannelScope,
  findAtomicTokenAtCaret,
  findTokenReopenTrigger,
  reconcileTokens,
  removeTokenRange,
  replaceTextRange,
  segmentComposerText,
  stepSpring,
  type ComposerToken,
} from "./composerTokens";

describe("composerTokens", () => {
  it("extracts project and channel scope from channel API paths", () => {
    expect(extractChannelScope("/api/v1/projects/p1/channels/c1")).toEqual({
      project_id: "p1",
      channel_id: "c1",
    });
    expect(extractChannelScope("/api/v1/projects/proj%201/channels/ch%2F2")).toEqual({
      project_id: "proj 1",
      channel_id: "ch/2",
    });
    expect(extractChannelScope("/api/v1/projects/p1")).toBeUndefined();
  });

  it("detects slash triggers at line start or after whitespace and ignores paths or URLs", () => {
    expect(detectComposerTrigger("/", 1)).toEqual({ kind: "slash", start: 0, end: 1, query: "" });
    expect(detectComposerTrigger("/sum", 4)).toEqual({ kind: "slash", start: 0, end: 4, query: "sum" });
    expect(detectComposerTrigger("请运行 /skill-a", 12)).toEqual({ kind: "slash", start: 4, end: 12, query: "skill-a" });
    expect(detectComposerTrigger("第一行\n/导出", 7)).toEqual({ kind: "slash", start: 4, end: 7, query: "导出" });
    expect(detectComposerTrigger("a/b", 3)).toBeNull();
    expect(detectComposerTrigger("https://example.com/a", 21)).toBeNull();
    expect(detectComposerTrigger("/summarize ", 11)).toBeNull();
  });

  it("detects at triggers for bots, tasks, and filenames with dots, hyphens, and paths", () => {
    expect(detectComposerTrigger("@", 1)).toEqual({ kind: "at", start: 0, end: 1, query: "" });
    expect(detectComposerTrigger("问一下 @Gemini", 11)).toEqual({ kind: "at", start: 4, end: 11, query: "Gemini" });
    expect(detectComposerTrigger("查看 @sage-towel-sample.webp", 26)).toEqual({
      kind: "at",
      start: 3,
      end: 26,
      query: "sage-towel-sample.webp",
    });
    expect(detectComposerTrigger("对比 @web/src/App.tsx", 19)).toEqual({
      kind: "at",
      start: 3,
      end: 19,
      query: "web/src/App.tsx",
    });
    expect(detectComposerTrigger("email@example.com", 17)).toBeNull();
    expect(detectComposerTrigger("@@", 2)).toBeNull();
  });

  it("detects hash task triggers while rejecting markdown headings, entities, and URL fragments", () => {
    expect(detectComposerTrigger("看 #导出", 5)).toEqual({ kind: "hash", start: 2, end: 5, query: "导出" });
    for (const sample of ["##", "## 标题", "&#123;", "https://x.com/#top", "foo#bar"]) {
      expect(detectComposerTrigger(sample, sample.length)).toBeNull();
    }
  });

  it("segments text with committed tokens and shifts or drops tokens across edits", () => {
    const initial = "/summarize 请问 @Gemini 核对";
    const tokens: ComposerToken[] = [
      { id: "k1", kind: "skill", start: 0, end: 10, text: "/summarize", entityId: "s1" },
      { id: "m1", kind: "member", start: 14, end: 21, text: "@Gemini", entityId: "u1" },
    ];
    expect(segmentComposerText(initial, tokens)).toEqual([
      { kind: "token", token: tokens[0] },
      { kind: "text", start: 10, end: 14, text: " 请问 " },
      { kind: "token", token: tokens[1] },
      { kind: "text", start: 21, end: 24, text: " 核对" },
    ]);

    const inserted = "/summarize 现在请问 @Gemini 核对";
    const shifted = reconcileTokens(initial, inserted, tokens);
    expect(shifted).toEqual([
      tokens[0],
      { ...tokens[1], start: 16, end: 23 },
    ]);

    const editedInside = "/summarize 请问 @Gem 核对";
    expect(reconcileTokens(initial, editedInside, tokens)).toEqual([tokens[0]]);
  });

  it("identifies atomic token deletion and reopen trigger when caret lands on chip end", () => {
    const text = "安排给 @Marcus Reed";
    const token: ComposerToken = {
      id: "m2",
      kind: "member",
      start: 4,
      end: 16,
      text: "@Marcus Reed",
      entityId: "marcus",
    };
    expect(findAtomicTokenAtCaret(text, [token], 16)).toEqual(token);
    expect(findAtomicTokenAtCaret(text, [token], 15)).toBeUndefined();
    expect(findTokenReopenTrigger(text, [token], 16)).toEqual({
      token,
      trigger: { kind: "at", start: 4, end: 16, query: "Marcus Reed" },
    });

    const removed = removeTokenRange(text, [token], token);
    expect(removed).toEqual({ value: "安排给 ", caret: 4, tokens: [] });
  });

  it("tracks newly inserted character indices and replaces text ranges cleanly", () => {
    expect(computeInsertedCharRange("hello", "hello!")).toEqual({ start: 5, end: 6 });
    expect(computeInsertedCharRange("helo", "hello")).toEqual({ start: 3, end: 4 });
    expect(computeInsertedCharRange("hello", "hell")).toBeNull();
    expect(replaceTextRange("问 @Ge 然后", 2, 5, "@Gemini")).toEqual({
      value: "问 @Gemini 然后",
      caret: 9,
    });
  });

  it("converges spring physics smoothly to target at 60fps within 200ms", () => {
    let state = { value: 0, velocity: 0, settled: false };
    let frames = 0;
    while (!state.settled && frames < 30) {
      state = stepSpring(state, 52, 1 / 60);
      frames++;
    }
    expect(state.settled).toBe(true);
    expect(state.value).toBe(52);
    expect(frames).toBeGreaterThanOrEqual(4);
    expect(frames).toBeLessThanOrEqual(20);
  });
});

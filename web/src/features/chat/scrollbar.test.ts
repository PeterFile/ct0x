import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { describe, expect, it } from "vitest";

const srcRoot = resolve(import.meta.dirname, "../..");
const readCss = (rel: string) => readFileSync(resolve(srcRoot, rel), "utf8");

function ruleBody(css: string, selector: string): string {
  const escaped = selector.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
  const match = css.match(new RegExp(`(?:^|\\n)\\s*${escaped}\\s*\\{([^}]*)\\}`));
  expect(match, `missing CSS rule for ${selector}`).not.toBeNull();
  return match![1];
}

describe("scrollbar stability and main chat auto-hide styles", () => {
  it("reserves a stable vertical scrollbar gutter on .im-context and resets it on narrow viewports", () => {
    const shell = readCss("shell/shell.css");
    const desktop = ruleBody(shell, ".im-context");
    expect(desktop).toMatch(/overflow-y:\s*auto/);
    expect(desktop).toMatch(/overflow-x:\s*hidden/);
    expect(desktop).toMatch(/scrollbar-gutter:\s*stable/);
    expect(desktop).toMatch(/overscroll-behavior:\s*contain/);
    const narrow = shell.match(/@media\s*\(width\s*<\s*44rem\)\s*\{[\s\S]*?\n\}/);
    expect(narrow?.[0]).toMatch(/\.im-context\s*\{[^}]*scrollbar-gutter:\s*auto/);
  });

  it("hides .message-history scrollbar at rest with a stable gutter and shows it only when data-scrolling is true", () => {
    const chat = readCss("features/chat/chat.css");
    const rest = ruleBody(chat, ".message-history");
    expect(rest).toMatch(/scrollbar-gutter:\s*stable/);
    expect(rest).toMatch(/scrollbar-color:\s*transparent\s+transparent/);
    expect(chat).toMatch(/\.message-history::-webkit-scrollbar-thumb[\s\S]*?background:\s*transparent/);
    const active = ruleBody(chat, '.message-history[data-scrolling="true"]');
    expect(active).toMatch(/scrollbar-color:\s*var\(--color-scrollbar\)\s+transparent/);
    const activeThumb = ruleBody(chat, '.message-history[data-scrolling="true"]::-webkit-scrollbar-thumb');
    expect(activeThumb).toMatch(/background:\s*var\(--color-scrollbar\)/);
    const activeThumbHover = ruleBody(chat, '.message-history[data-scrolling="true"]::-webkit-scrollbar-thumb:hover');
    expect(activeThumbHover).toMatch(/background:\s*var\(--color-scrollbar-hover\)/);
    const narrow = chat.match(/@media\s*\(width\s*<\s*44rem\)\s*\{[\s\S]*?\n\}/);
    expect(narrow?.[0]).toMatch(/\.message-history\s*\{[^}]*scrollbar-gutter:\s*auto/);
  });

  it("reserves stable scrollbar gutters on history results, channel list, and subarea dialog body", () => {
    const historySearch = readCss("features/chat/history-search.css");
    expect(ruleBody(historySearch, ".history-results.ws-stack")).toMatch(/scrollbar-gutter:\s*stable/);
    expect(ruleBody(historySearch, ".im-context:has(.history-search)")).toMatch(/scrollbar-gutter:\s*auto/);

    const projectTree = readCss("features/workspace/project-tree.css");
    expect(ruleBody(projectTree, ".channel-list")).toMatch(/scrollbar-gutter:\s*stable/);

    const subareas = readCss("features/chat/subareas.css");
    expect(ruleBody(subareas, ".subarea-dialog .ui-dialog-body")).toMatch(/scrollbar-gutter:\s*stable/);
  });

  it("keeps desktop split-pane chat padding stable and avoids panel-switch width jumps or width transitions", () => {
    const chat = readCss("features/chat/chat.css");
    const subareas = readCss("features/chat/subareas.css");
    const shell = readCss("shell/shell.css");

    expect(chat).not.toMatch(/@container\s+chat\s*\(\s*max-width:\s*480px\s*\)/);
    expect(chat).toMatch(/@container\s+chat\s*\(\s*max-width:\s*360px\s*\)/);
    expect(subareas).not.toMatch(/@container\s+chat\s*\(\s*max-width:\s*480px\s*\)/);
    expect(subareas).toMatch(/@container\s+chat\s*\(\s*max-width:\s*360px\s*\)/);

    expect(shell).not.toMatch(/\[data-context=members\][^{]*--detail-width/);
    expect(ruleBody(shell, ".ws-main")).not.toMatch(/transition:/);
    expect(ruleBody(shell, ".im-chat")).not.toMatch(/transition:/);
    expect(ruleBody(shell, ".im-context")).not.toMatch(/transition:/);
    expect(ruleBody(shell, ".im-subarea-split")).not.toMatch(/transition:/);
  });

  it("aligns right-panel header height, horizontal padding, and scrollbar gutter across tasks, members, and sessions", () => {
    const shell = readCss("shell/shell.css");
    const operations = readCss("features/operations/operations.css");
    const historySearch = readCss("features/chat/history-search.css");
    const chat = readCss("features/chat/chat.css");

    const contextHeader = ruleBody(shell, ".im-chat-header, .im-context-header");
    expect(contextHeader).toMatch(/height:\s*var\(--header-height\)/);
    expect(contextHeader).toMatch(/padding-inline:\s*14px\s+10px/);
    expect(contextHeader).not.toContain("border-bottom");
    expect(ruleBody(shell, ".im-context-header")).toMatch(/border-bottom:\s*var\(--border-rule\)/);

    const opsTitle = ruleBody(operations, ".im-context .ops-title");
    expect(opsTitle).toMatch(/min-height:\s*calc\(var\(--header-height\)\s*-\s*var\(--rule-width\)\)/);
    expect(opsTitle).toMatch(/height:\s*calc\(var\(--header-height\)\s*-\s*var\(--rule-width\)\)/);
    expect(opsTitle).toMatch(/padding:\s*0\s+10px\s+0\s+14px/);

    const historyHeader = ruleBody(historySearch, ".history-header");
    expect(historyHeader).toMatch(/height:\s*var\(--header-height\)/);
    expect(historyHeader).toMatch(/padding:\s*0\s+10px\s+0\s+14px/);

    expect(ruleBody(chat, ".im-context:has(> section > .task-panel)")).toMatch(/scrollbar-gutter:\s*auto/);
    expect(ruleBody(chat, ".task-panel > .ops")).toMatch(/scrollbar-gutter:\s*stable/);
  });

  it("reserves stable scrollbar gutters for task detail scroll panes and hands off outer gutters", () => {
    const operations = readCss("features/operations/operations.css");

    for (const selector of [".im-context:has(.task-overview)", ".task-panel > .ops:has(.task-overview)"]) {
      const container = ruleBody(operations, selector);
      expect(container).toMatch(/overflow-y:\s*hidden/);
      expect(container).toMatch(/scrollbar-gutter:\s*auto/);
    }

    const detailPanes = [
      ".task-body",
      ".task-overview",
      ".im-context .ops-split:has(.task-overview) .ops-index",
    ];
    for (const selector of detailPanes) {
      const pane = ruleBody(operations, selector);
      expect(pane).toMatch(/overflow-y:\s*auto/);
      expect(pane).toMatch(/overflow-x:\s*hidden/);
      expect(pane).toMatch(/scrollbar-gutter:\s*stable/);
    }

    const narrow = operations.match(/@media\s*\(width\s*<\s*44rem\)\s*\{[\s\S]*?\n\}/);
    expect(narrow, "missing narrow viewport @media (width < 44rem) rule").not.toBeNull();
    for (const selector of detailPanes) {
      expect(ruleBody(narrow![0], selector)).toMatch(/scrollbar-gutter:\s*auto/);
    }
  });
});

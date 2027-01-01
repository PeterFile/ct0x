import { readdirSync, readFileSync } from "node:fs";
import { relative, resolve } from "node:path";
import { fireEvent, render, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { useIconTips } from "./useIconTips";
import { formatTokens, tokenHint } from "./format";

function Tools() {
  useIconTips();
  return <>
    <button className="icon-button" aria-label="关闭"><svg /></button>
    <button className="icon-button" aria-label="子区" data-tip="子区"><svg /></button>
    <button title="保留文字说明">文字</button>
    <button data-tip="2026/12/20 18:25:15" data-tip-on-click>18:25</button>
    <button data-tip="全名">全名</button>
    <button data-tip="搜索" data-tip-side="above">搜索成员</button>
    <button data-tip="子项"><span>子项</span></button>
  </>;
}

function walkTsx(dir: string): string[] {
  const files: string[] = [];
  for (const entry of readdirSync(dir, { withFileTypes: true })) {
    const full = resolve(dir, entry.name);
    if (entry.isDirectory()) files.push(...walkTsx(full));
    else if (entry.isFile() && entry.name.endsWith(".tsx") && !/\.(test|spec)\.tsx$/.test(entry.name)) files.push(full);
  }
  return files.sort();
}

function readBalanced(source: string, openIndex: number): number {
  let depth = 0;
  let quote: string | null = null;
  for (let i = openIndex; i < source.length; i++) {
    const ch = source[i];
    if (quote) {
      if (ch === "\\" && i + 1 < source.length) { i++; continue; }
      if (ch === quote) quote = null;
      continue;
    }
    if (ch === '"' || ch === "'" || ch === "`") { quote = ch; continue; }
    if (ch === "{") depth++;
    else if (ch === "}") {
      depth--;
      if (depth === 0) return i;
    }
  }
  return -1;
}

function findTagStart(source: string, from: number): number {
  let depth = 0;
  let quote: string | null = null;
  for (let i = from - 1; i >= 0; i--) {
    const ch = source[i];
    if (quote) {
      if (ch === quote && source[i - 1] !== "\\") quote = null;
      continue;
    }
    if (ch === '"' || ch === "'" || ch === "`") { quote = ch; continue; }
    if (ch === "}") depth++;
    else if (ch === "{") depth--;
    else if (ch === "<" && depth === 0) return i;
  }
  return -1;
}

function findTagEnd(source: string, from: number): number {
  let depth = 0;
  let quote: string | null = null;
  for (let i = from; i < source.length; i++) {
    const ch = source[i];
    if (quote) {
      if (ch === "\\" && i + 1 < source.length) { i++; continue; }
      if (ch === quote) quote = null;
      continue;
    }
    if (ch === '"' || ch === "'" || ch === "`") { quote = ch; continue; }
    if (ch === "{") depth++;
    else if (ch === "}") depth--;
    else if (ch === ">" && depth === 0) return i;
  }
  return -1;
}

function stripNested(tag: string): string {
  let out = "";
  let quote: string | null = null;
  for (let i = 0; i < tag.length; i++) {
    const ch = tag[i];
    if (quote) {
      if (ch === "\\" && i + 1 < tag.length) { i++; continue; }
      if (ch === quote) quote = null;
      continue;
    }
    if (ch === '"' || ch === "'") { quote = ch; out += " "; continue; }
    if (ch === "{") {
      const end = readBalanced(tag, i);
      if (end < 0) break;
      i = end;
      out += " ";
      continue;
    }
    out += ch;
  }
  return out;
}

function extractConditionalStrings(raw: string): string[] | null {
  let expr = raw.trim().replace(/^t(?=\()/, "");
  while (expr.startsWith("(") && expr.endsWith(")")) {
    let depth = 0;
    let quote: string | null = null;
    let wraps = true;
    for (let i = 0; i < expr.length; i++) {
      const ch = expr[i];
      if (quote) {
        if (ch === "\\" && i + 1 < expr.length) { i++; continue; }
        if (ch === quote) quote = null;
        continue;
      }
      if (ch === '"' || ch === "'" || ch === "`") { quote = ch; continue; }
      if (ch === "(") depth++;
      else if (ch === ")") {
        depth--;
        if (depth === 0 && i < expr.length - 1) { wraps = false; break; }
      }
    }
    if (!wraps) break;
    expr = expr.slice(1, -1).trim();
  }
  if (expr === "undefined") return [];
  const literal = expr.match(/^(["'])((?:\\.|(?!\1).)*)\1$/);
  if (literal) return [literal[2]];
  let parens = 0;
  let brackets = 0;
  let braces = 0;
  let ternary = 0;
  let question = -1;
  let colon = -1;
  let quote: string | null = null;
  for (let i = 0; i < expr.length; i++) {
    const ch = expr[i];
    if (quote) {
      if (ch === "\\" && i + 1 < expr.length) { i++; continue; }
      if (ch === quote) quote = null;
      continue;
    }
    if (ch === '"' || ch === "'" || ch === "`") { quote = ch; continue; }
    if (ch === "(") parens++;
    else if (ch === ")") parens--;
    else if (ch === "[") brackets++;
    else if (ch === "]") brackets--;
    else if (ch === "{") braces++;
    else if (ch === "}") braces--;
    else if (parens === 0 && brackets === 0 && braces === 0) {
      if (ch === "?" && expr[i + 1] !== "." && expr[i + 1] !== "?") {
        if (question === -1) question = i;
        ternary++;
      } else if (ch === ":" && question !== -1) {
        ternary--;
        if (ternary === 0) { colon = i; break; }
      }
    }
  }
  if (question === -1 || colon === -1) return null;
  const left = extractConditionalStrings(expr.slice(question + 1, colon));
  const right = extractConditionalStrings(expr.slice(colon + 1));
  return left && right ? [...left, ...right] : null;
}

afterEach(() => vi.useRealTimers());

it("工具栏首次停留 300ms 才提示，组内跨空隙切换即时显示，离组或按 Escape 后重新等待", () => {
  vi.useFakeTimers();
  render(<>
    <Tools />
    <div className="message-actions"><button data-tip="回复">回</button><button data-tip="复制">拷贝</button></div>
    <div className="message-actions"><button data-tip="更多">菜单</button></div>
  </>);
  const reply = screen.getByText("回");
  const copy = screen.getByText("拷贝");
  const other = screen.getByText("菜单");
  const gap = reply.parentElement!;
  fireEvent.pointerOver(reply);
  vi.advanceTimersByTime(299);
  expect(screen.queryByRole("tooltip")).toBeNull();
  fireEvent.pointerOut(reply, { relatedTarget: copy });
  fireEvent.pointerOver(copy);
  vi.advanceTimersByTime(299);
  expect(screen.queryByRole("tooltip")).toBeNull();
  vi.advanceTimersByTime(1);
  expect(screen.getByRole("tooltip")).toHaveTextContent("复制");
  fireEvent.pointerOut(copy, { relatedTarget: gap });
  fireEvent.pointerOver(gap);
  fireEvent.pointerOut(gap, { relatedTarget: reply });
  fireEvent.pointerOver(reply);
  expect(screen.getByRole("tooltip")).toHaveTextContent("回复");
  fireEvent.pointerOut(reply, { relatedTarget: other });
  fireEvent.pointerOver(other);
  expect(screen.queryByRole("tooltip")).toBeNull();
  vi.advanceTimersByTime(300);
  expect(screen.getByRole("tooltip")).toHaveTextContent("更多");
  fireEvent.keyDown(document, { key: "Escape" });
  fireEvent.pointerOut(other, { relatedTarget: other.parentElement });
  fireEvent.pointerOver(other);
  expect(screen.queryByRole("tooltip")).toBeNull();
});

it("同组内没有实际显示提示的控件不能触发热切换，触摸和拖动不提示", () => {
  vi.useFakeTimers();
  render(<div role="toolbar"><Tools /></div>);
  const name = screen.getByText("全名");
  const area = screen.getByRole("button", { name: "子区" });
  Object.defineProperty(name, "innerText", { value: "全名" });
  fireEvent.pointerOver(name);
  vi.advanceTimersByTime(300);
  fireEvent.pointerOut(name, { relatedTarget: area });
  fireEvent.pointerOver(area);
  expect(screen.queryByRole("tooltip")).toBeNull();
  fireEvent.pointerOut(area);
  fireEvent.pointerOver(area, { pointerType: "touch" });
  vi.advanceTimersByTime(500);
  expect(screen.queryByRole("tooltip")).toBeNull();
  fireEvent.pointerOver(area, { pointerType: "mouse", buttons: 1 });
  vi.advanceTimersByTime(500);
  expect(screen.queryByRole("tooltip")).toBeNull();
});

it("选择成员后将搜索提示放在控件上方，顶部空间不足时才放到下方", () => {
  vi.useFakeTimers();
  render(<Tools />);
  const button = screen.getByText("搜索成员");
  const rect = vi.spyOn(button, "getBoundingClientRect");
  for (const [top, side] of [[200, "above"], [4, "below"]] as const) {
    rect.mockReturnValue(new DOMRect(20, top, 36, 36));
    fireEvent.pointerOver(button);
    vi.advanceTimersByTime(300);
    expect(screen.getByRole("tooltip")).toHaveAttribute("data-side", side);
    fireEvent.pointerOut(button);
  }
});

it("仅带 aria-label 的纯图标按钮悬停和聚焦时都不弹出提示", () => {
  vi.useFakeTimers();
  render(<Tools />);
  const close = screen.getByRole("button", { name: "关闭" });
  fireEvent.pointerOver(close);
  vi.advanceTimersByTime(300);
  expect(screen.queryByRole("tooltip")).toBeNull();
  fireEvent.pointerOut(close);
  fireEvent.keyDown(document.body, { key: "Tab" });
  close.focus();
  fireEvent.keyUp(close, { key: "Tab" });
  vi.advanceTimersByTime(300);
  expect(screen.queryByRole("tooltip")).toBeNull();
});

it("缩写 Token 可悬停、聚焦或轻触查看完整整数，Esc 只关闭提示", () => {
  vi.useFakeTimers();
  render(<><Tools /><span {...tokenHint(1_042_400)}>{formatTokens(1_042_400)}</span></>);
  const amount = screen.getByText("1.04M");
  expect(amount).toHaveAccessibleDescription("1,042,400 Token");
  expect(amount.tabIndex).toBe(0);
  fireEvent.pointerOver(amount);
  vi.advanceTimersByTime(300);
  expect(screen.getByRole("tooltip")).toHaveTextContent("1,042,400 Token");
  fireEvent.pointerOut(amount);
  expect(screen.queryByRole("tooltip")).toBeNull();
  amount.focus();
  vi.advanceTimersByTime(300);
  expect(screen.getByRole("tooltip")).toHaveTextContent("1,042,400 Token");
  expect(fireEvent.keyDown(amount, { key: "Escape" })).toBe(false);
  expect(screen.queryByRole("tooltip")).toBeNull();
  fireEvent.pointerDown(amount, { pointerType: "touch" });
  fireEvent.click(amount);
  expect(screen.getByRole("tooltip")).toHaveTextContent("1,042,400 Token");
  fireEvent.pointerDown(document.body);
  expect(screen.queryByRole("tooltip")).toBeNull();
});

it("原始 Token 刷新时更新精确提示，读数失效时收起", async () => {
  const metric = (value?: number) => <><Tools /><span {...tokenHint(value)}>{formatTokens(value)}</span></>;
  const view = render(metric(1_042_400));
  fireEvent.click(screen.getByText("1.04M"));
  expect(screen.getByRole("tooltip")).toHaveTextContent("1,042,400 Token");
  view.rerender(metric(1_042_401));
  await Promise.resolve();
  expect(screen.getByRole("tooltip")).toHaveTextContent("1,042,401 Token");
  view.rerender(metric());
  await Promise.resolve();
  expect(screen.queryByRole("tooltip")).toBeNull();
  expect(screen.getByText("暂不可用")).not.toHaveAttribute("tabindex");
});

it("只为明确允许点按的时间在点按后显示完整提示，悬停和聚焦时不弹出，Esc 和滚动关闭", () => {
  vi.useFakeTimers();
  render(<Tools />);
  const time = screen.getByRole("button", { name: "18:25" });
  fireEvent.pointerOver(time);
  vi.advanceTimersByTime(300);
  expect(screen.queryByRole("tooltip")).toBeNull();
  fireEvent.pointerOut(time);
  fireEvent.keyDown(document.body, { key: "Tab" });
  time.focus();
  fireEvent.keyUp(time, { key: "Tab" });
  vi.advanceTimersByTime(300);
  expect(screen.queryByRole("tooltip")).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "子区" }));
  expect(screen.queryByRole("tooltip")).toBeNull();
  fireEvent.click(time);
  expect(screen.getByRole("tooltip")).toHaveTextContent("2026/12/20 18:25:15");
  expect(fireEvent.keyDown(time, { key: "Escape" })).toBe(false);
  expect(screen.queryByRole("tooltip")).toBeNull();
  expect(fireEvent.keyDown(time, { key: "Escape" })).toBe(true);
  fireEvent.click(time);
  expect(fireEvent.keyDown(screen.getByText("文字"), { key: "Escape" })).toBe(true);
  fireEvent.click(time);
  expect(fireEvent.keyDown(time, { key: "Escape", isComposing: true })).toBe(true);
  fireEvent.click(time);
  fireEvent.scroll(document);
  expect(screen.queryByRole("tooltip")).toBeNull();
});

it("从搜索结果定位后，滚动触发的悬停不会覆盖键盘打开的发送时间", () => {
  vi.useFakeTimers();
  render(<div><Tools /></div>);
  const time = screen.getByRole("button", { name: "18:25" });
  const other = screen.getByRole("button", { name: "子区" });
  time.focus();
  fireEvent.click(time, { detail: 0 });
  fireEvent.scroll(time.parentElement!);
  fireEvent.pointerOut(time, { relatedTarget: other });
  fireEvent.pointerOver(other, { relatedTarget: time });
  vi.advanceTimersByTime(300);
  expect(screen.getByRole("tooltip")).toHaveTextContent("2026/12/20 18:25:15");
  time.blur();
  expect(screen.queryByRole("tooltip")).toBeNull();
});

it("键盘打开原始时间后忽略未移动锚点的延迟聚焦滚动，真正移动或在其他区域滚动时仍关闭", () => {
  render(<div><Tools /></div>);
  const button = screen.getByRole("button", { name: "18:25" });
  const host = button.parentElement!;
  const rect = vi.spyOn(button, "getBoundingClientRect").mockReturnValue(new DOMRect(12, 120, 100, 30));
  button.focus();
  fireEvent.click(button, { detail: 0 });
  fireEvent.scroll(host);
  fireEvent.scroll(host);
  expect(screen.getByRole("tooltip")).toHaveTextContent("2026/12/20 18:25:15");
  expect(fireEvent.keyDown(button, { key: "Escape" })).toBe(false);
  expect(screen.queryByRole("tooltip")).toBeNull();
  expect(button).toHaveFocus();
  fireEvent.click(button, { detail: 0 });
  rect.mockReturnValue(new DOMRect(12, 100, 100, 30));
  fireEvent.scroll(host);
  expect(screen.queryByRole("tooltip")).toBeNull();
  fireEvent.click(button, { detail: 0 });
  fireEvent.scroll(screen.getByText("文字"));
  expect(screen.queryByRole("tooltip")).toBeNull();
  fireEvent.click(button, { detail: 1 });
  fireEvent.scroll(host);
  expect(screen.queryByRole("tooltip")).toBeNull();
});

it("仅对声明 data-tip 的控件显示悬停和聚焦提示，离开、滚动和卸载时清除", () => {
  vi.useFakeTimers();
  const view = render(<Tools />);
  const area = screen.getByRole("button", { name: "子区" });
  fireEvent.pointerOver(area);
  fireEvent.pointerOut(area);
  vi.advanceTimersByTime(300);
  expect(screen.queryByRole("tooltip")).toBeNull();
  fireEvent.pointerOver(area);
  vi.advanceTimersByTime(300);
  expect(screen.getByRole("tooltip")).toHaveTextContent("子区");
  fireEvent.scroll(document);
  expect(screen.queryByRole("tooltip")).toBeNull();
  fireEvent.pointerOver(screen.getByText("文字"));
  vi.advanceTimersByTime(300);
  expect(screen.queryByRole("tooltip")).toBeNull();
  const named = screen.getByText("全名");
  Object.defineProperty(named, "innerText", { value: "全名" });
  fireEvent.pointerOver(named);
  vi.advanceTimersByTime(300);
  expect(screen.queryByRole("tooltip")).toBeNull();
  fireEvent.pointerOut(named);
  Object.defineProperty(named, "scrollWidth", { value: 100 });
  fireEvent.pointerOver(named);
  vi.advanceTimersByTime(300);
  expect(screen.getByRole("tooltip")).toHaveTextContent("全名");
  fireEvent.pointerOut(named);
  const child = screen.getByText("子项");
  Object.defineProperty(child.parentElement, "innerText", { value: "子项" });
  Object.defineProperty(child, "scrollWidth", { value: 200 });
  fireEvent.pointerOver(child);
  vi.advanceTimersByTime(300);
  expect(screen.getByRole("tooltip")).toHaveTextContent("子项");
  fireEvent.pointerOut(child);
  fireEvent.keyDown(document.body, { key: "Tab" });
  area.focus();
  fireEvent.keyUp(area, { key: "Tab" });
  vi.advanceTimersByTime(300);
  expect(screen.getByRole("tooltip")).toHaveTextContent("子区");
  fireEvent.pointerOut(area);
  area.setAttribute("aria-expanded", "true");
  fireEvent.pointerOver(area);
  vi.advanceTimersByTime(300);
  expect(screen.queryByRole("tooltip")).toBeNull();
  view.unmount();
  expect(screen.queryByRole("tooltip")).toBeNull();
});

it("检查翻译函数内与条件分支内的原始提示，不放过未知表达式", () => {
  expect(extractConditionalStrings('t(active ? "关闭" : "打开")')).toEqual(["关闭", "打开"]);
  expect(extractConditionalStrings('active ? t("关闭") : t("打开")')).toEqual(["关闭", "打开"]);
  expect(extractConditionalStrings('t(dynamic)')).toBeNull();
});

it("所有悬停 data-tip 中文文案不超过 3 个字，且不残留 data-tip-on-focus", () => {
  const srcRoot = resolve(import.meta.dirname, "..");
  const violations: string[] = [];
  let hoverCount = 0;

  for (const file of walkTsx(srcRoot)) {
    const rel = relative(srcRoot, file).replaceAll("\\", "/");
    if (rel === "features/members/MemberAvatar.tsx") continue;
    const source = readFileSync(file, "utf8");
    if (/(?<![\w-])data-tip-on-focus\b/.test(source)) {
      violations.push(`${rel}: unexpected data-tip-on-focus`);
    }
    for (const match of source.matchAll(/(?<![\w-])data-tip\s*=/g)) {
      const start = match.index;
      const valueStart = start + match[0].length;
      const tagStart = findTagStart(source, start);
      const tagEnd = findTagEnd(source, valueStart);
      if (tagStart < 0 || tagEnd < 0) {
        violations.push(`${rel}: could not parse JSX tag around index ${start}`);
        continue;
      }
      const tag = source.slice(tagStart, tagEnd + 1);
      if (/(?<![\w-])data-tip-on-click\b/.test(stripNested(tag))) continue;
      hoverCount++;
      const lead = source[valueStart];
      if (lead === '"' || lead === "'") {
        const end = source.indexOf(lead, valueStart + 1);
        const text = source.slice(valueStart + 1, end);
        const length = Array.from(text).length;
        if (length === 0 || length > 3) violations.push(`${rel}: data-tip="${text}" (${length} chars)`);
      } else if (lead === "{") {
        const end = readBalanced(source, valueStart);
        const expr = source.slice(valueStart + 1, end).trim();
        const values = extractConditionalStrings(expr);
        if (values) {
          for (const text of values) {
            const length = Array.from(text).length;
            if (length === 0 || length > 3) violations.push(`${rel}: data-tip branch "${text}" (${length} chars)`);
          }
        } else if (rel === "features/accounts/RoutingSettings.tsx" && expr === "t(action)") {
          const arrayMatch = source.match(/\(\[([^\]]+)\]\s*as const\)\.map\(\(action\b/);
          const items = arrayMatch ? [...arrayMatch[1].matchAll(/"([^"]*)"/g)].map(item => item[1]) : [];
          if (!items.length || items.some(text => Array.from(text).length === 0 || Array.from(text).length > 3)) {
            violations.push(`${rel}: unchecked dynamic data-tip={${expr}}`);
          }
        } else {
          violations.push(`${rel}: unchecked dynamic data-tip={${expr}}`);
        }
      } else {
        violations.push(`${rel}: unexpected data-tip syntax at index ${start}`);
      }
    }
  }

  expect(hoverCount).toBeGreaterThan(0);
  expect(violations).toEqual([]);
});

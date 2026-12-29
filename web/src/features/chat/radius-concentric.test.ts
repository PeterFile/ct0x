import { readdirSync, readFileSync } from "node:fs";
import { relative, resolve } from "node:path";
import { describe, expect, it } from "vitest";

const srcRoot = resolve(import.meta.dirname, "../..");
const scopedDirs = ["shell", "features/chat", "features/inbox", "features/trace"] as const;

type LeafBlock = {
  line: number;
  body: string;
};

function stripCommentsKeepLines(source: string): string {
  return source.replace(/\/\*[\s\S]*?\*\//g, match => match.replace(/[^\n]/g, " "));
}

function collectCssFiles(): Array<{ name: string; source: string }> {
  const files: Array<{ name: string; source: string }> = [];
  for (const dir of scopedDirs) {
    const absDir = resolve(srcRoot, dir);
    for (const entry of readdirSync(absDir, { withFileTypes: true })) {
      if (!entry.isFile() || !entry.name.endsWith(".css")) continue;
      const full = resolve(absDir, entry.name);
      files.push({
        name: relative(srcRoot, full).replaceAll("\\", "/"),
        source: stripCommentsKeepLines(readFileSync(full, "utf8")),
      });
    }
  }
  return files.sort((a, b) => a.name.localeCompare(b.name));
}

function extractLeafBlocks(source: string): LeafBlock[] {
  const blocks: LeafBlock[] = [];
  const stack: number[] = [];
  for (let i = 0; i < source.length; i++) {
    const ch = source[i];
    if (ch === "{") {
      stack.push(i);
    } else if (ch === "}" && stack.length > 0) {
      const start = stack.pop()!;
      const body = source.slice(start + 1, i);
      if (!body.includes("{")) {
        const line = source.slice(0, start).split("\n").length;
        blocks.push({ line, body });
      }
    }
  }
  return blocks;
}

function isAllowedRadiusValue(value: string): boolean {
  const cleaned = value.replace(/\s+/g, " ").trim();
  if (cleaned === "0" || cleaned === "inherit" || cleaned === "50%") return true;
  if (/\b9999?px\b/.test(cleaned)) return false;
  let depth = 0;
  let token = "";
  const parts: string[] = [];
  for (const ch of cleaned) {
    if (ch === "(") depth++;
    else if (ch === ")") depth--;
    if (ch === " " && depth === 0) {
      if (token) parts.push(token);
      token = "";
    } else {
      token += ch;
    }
  }
  if (token) parts.push(token);
  return parts.every(part => {
    if (part === "0" || part === "inherit" || part === "50%") return true;
    if (/^var\(--radius-[\w-]+\)$/.test(part)) return true;
    return /^(?:calc|min|max|clamp)\(/.test(part) && part.includes("var(--radius-");
  });
}

function extractCssBlock(source: string, selector: string): string {
  const escaped = selector.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
  const match = source.match(new RegExp(`(?:^|\\n)\\s*${escaped}\\s*\\{([^}]*)\\}`));
  expect(match, `missing CSS block for ${selector}`).not.toBeNull();
  return match![1];
}

const cssFiles = collectCssFiles();
const readCss = (rel: string): string => {
  const found = cssFiles.find(file => file.name === rel);
  expect(found, `missing scoped stylesheet ${rel}`).toBeDefined();
  return found!.source;
};

describe("core shell, chat, inbox, and trace concentric border radii", () => {
  it("uses only radius tokens or concentric calc expressions and exempts every circle or pill with corner-shape: round", () => {
    expect(cssFiles.length).toBeGreaterThanOrEqual(19);

    const rawViolations: string[] = [];
    const missingExemptions: string[] = [];
    let exemptedBlocks = 0;

    for (const file of cssFiles) {
      for (const block of extractLeafBlocks(file.source)) {
        const declarations = block.body.split(";").map(item => item.trim()).filter(Boolean);
        let needsRound = false;
        let hasRound = false;

        for (const decl of declarations) {
          const cornerMatch = decl.match(/^corner-shape\s*:\s*(.+)$/);
          if (cornerMatch && cornerMatch[1].trim() === "round") {
            hasRound = true;
          }
          const radiusMatch = decl.match(/^border(?:-[a-z-]+)?-radius\s*:\s*(.+)$/);
          if (!radiusMatch) continue;
          const value = radiusMatch[1].trim();
          if (!isAllowedRadiusValue(value)) {
            rawViolations.push(`${file.name}:${block.line}: ${value}`);
          }
          if (/\b50%/.test(value) || value.includes("var(--radius-pill)")) {
            needsRound = true;
          }
        }

        if (needsRound) {
          exemptedBlocks++;
          if (!hasRound) {
            missingExemptions.push(`${file.name}:${block.line}`);
          }
        }
      }
    }

    expect(rawViolations).toEqual([]);
    expect(missingExemptions).toEqual([]);
    expect(exemptedBlocks).toBeGreaterThanOrEqual(21);
  });

  it("enforces concentric 3-layer composer radii and tokenized outgoing chat bubbles", () => {
    const chat = readCss("features/chat/chat.css");
    const fileTray = readCss("features/chat/composer-file-tray.css");
    const richInput = readCss("features/chat/composer-rich-input.css");

    expect(extractCssBlock(chat, '.message[data-outgoing="true"] > .message-body > .chat-markdown')).toContain(
      "border-radius: var(--radius-overlay) var(--radius-overlay) var(--radius-xs) var(--radius-overlay);",
    );
    expect(
      extractCssBlock(
        chat,
        '.message[data-outgoing="true"]:not([data-grouped="true"]):has(+ .message[data-outgoing="true"][data-grouped="true"]) > .message-body > .chat-markdown',
      ),
    ).toContain("border-radius: var(--radius-overlay) var(--radius-overlay) var(--radius-sm) var(--radius-overlay);");
    expect(
      extractCssBlock(
        chat,
        '.message[data-outgoing="true"][data-grouped="true"]:has(+ .message[data-outgoing="true"][data-grouped="true"]) > .message-body > .chat-markdown',
      ),
    ).toContain("border-radius: var(--radius-overlay) var(--radius-sm) var(--radius-sm) var(--radius-overlay);");
    expect(
      extractCssBlock(
        chat,
        '.message[data-outgoing="true"][data-grouped="true"]:not(:has(+ .message[data-outgoing="true"][data-grouped="true"])) > .message-body > .chat-markdown',
      ),
    ).toContain("border-radius: var(--radius-overlay) var(--radius-sm) var(--radius-xs) var(--radius-overlay);");

    expect(extractCssBlock(chat, ".message-composer")).toContain("border-radius: var(--radius-card);");

    const composerWithFiles = extractCssBlock(chat, '.message-composer[data-has-files="true"]');
    expect(composerWithFiles).toContain("border: 1px solid var(--color-composer-shell-border);");
    expect(composerWithFiles).toContain("padding: 0 5px 5px;");
    expect(composerWithFiles).toContain("border-radius: var(--radius-surface);");

    expect(extractCssBlock(chat, ".composer-shell")).toContain("border-radius: var(--radius-card);");
    expect(extractCssBlock(chat, '.message-composer[data-has-files="true"] .composer-shell')).toContain(
      "border-radius: calc(var(--radius-surface) - 6px);",
    );
    expect(extractCssBlock(chat, ".composer-context")).toContain(
      "border-radius: calc(var(--radius-card) - 1px) calc(var(--radius-card) - 1px) 0 0;",
    );
    expect(extractCssBlock(chat, '.message-composer[data-has-files="true"] .composer-context')).toContain(
      "border-radius: calc(var(--radius-surface) - 7px) calc(var(--radius-surface) - 7px) 0 0;",
    );
    expect(extractCssBlock(chat, ".composer-add-button")).toContain("border-radius: calc(var(--radius-card) - 6px);");

    const sendButton = extractCssBlock(chat, ".composer-toolbar > .composer-send");
    expect(sendButton).toContain("border-radius: var(--radius-pill);");
    expect(sendButton).toContain("corner-shape: round;");

    expect(extractCssBlock(fileTray, ".composer-file-tray")).toContain(
      "border-radius: calc(var(--radius-surface) - 1px) calc(var(--radius-surface) - 1px) 0 0;",
    );
    expect(extractCssBlock(richInput, ".composer-token")).toContain("border-radius: var(--radius-sm);");
  });

  it("enforces concentric radii on composer-popover, question-card, channel-search-popover, and trace dialog", () => {
    const popover = readCss("features/chat/composer-popover.css");
    expect(extractCssBlock(popover, ".composer-popover")).toContain("border-radius: var(--radius-card);");
    expect(extractCssBlock(popover, ".composer-popover-items")).toContain("padding: 5px;");
    const popoverHighlight = extractCssBlock(popover, ".composer-popover-highlight");
    expect(popoverHighlight).toContain("left: 5px;");
    expect(popoverHighlight).toContain("right: 5px;");
    expect(popoverHighlight).toContain("border-radius: calc(var(--radius-card) - 6px);");
    expect(extractCssBlock(popover, ".composer-popover-item")).toContain("border-radius: calc(var(--radius-card) - 6px);");

    const questionCard = readCss("features/inbox/question-card.css");
    const questionForm = extractCssBlock(questionCard, ".question-card .question-form");
    expect(questionForm).toContain("padding: 8px;");
    expect(questionForm).toContain("border-radius: var(--radius-overlay);");
    expect(extractCssBlock(questionCard, ".question-card .question-form .native-operation")).toContain(
      "border-radius: calc(var(--radius-overlay) - 8px);",
    );
    expect(extractCssBlock(questionCard, ".question-card .question-form .question-link")).toContain(
      "border-radius: calc(var(--radius-overlay) - 8px);",
    );
    const narrowQuestion = questionCard.match(/@container\s*\(max-width:\s*300px\)\s*\{[\s\S]*?\n\}/);
    expect(narrowQuestion?.[0]).toContain(".question-card .question-form { padding: 8px; }");

    const shell = readCss("shell/shell.css");
    const searchPopover = extractCssBlock(shell, ".channel-search-popover");
    expect(searchPopover).toContain("padding: 5px;");
    expect(searchPopover).toContain("border: var(--border-strong);");
    expect(searchPopover).toContain("border-radius: var(--radius-card);");
    expect(extractCssBlock(shell, ".channel-search-popover button")).toContain(
      "border-radius: calc(var(--radius-card) - 6px);",
    );

    const trace = readCss("features/trace/trace.css");
    expect(extractCssBlock(trace, ".trace-dialog")).toContain("border-radius: var(--radius-modal);");
    expect(extractCssBlock(trace, ".trace-title-icon")).toContain("border-radius: var(--radius-sm);");
    expect(extractCssBlock(trace, ".trace-metrics > div")).toContain("border-radius: var(--radius-control);");
    expect(extractCssBlock(trace, ".trace-avatar-well")).toContain("border-radius: var(--radius-sm);");
    const narrowTrace = trace.match(/@media\s*\(max-width:\s*700px\)\s*\{[\s\S]*?\n\}/);
    expect(narrowTrace?.[0]).toContain("border-radius: 0;");
    expect(narrowTrace?.[0]).toContain(".trace-metrics > div { padding: 6px 8px; border-radius: var(--radius-sm); }");
  });
});

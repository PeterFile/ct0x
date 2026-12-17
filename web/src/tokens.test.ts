import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { describe, expect, it } from "vitest";

const root = resolve(import.meta.dirname);
const mainSource = readFileSync(resolve(root, "main.tsx"), "utf8");
const tokensSource = readFileSync(resolve(root, "tokens.css"), "utf8");
const stylesSource = readFileSync(resolve(root, "styles.css"), "utf8");

function relativeLuminance(hex: string): number {
  const clean = hex.slice(1);
  const channels = [0, 2, 4].map(offset => {
    const channel = Number.parseInt(clean.slice(offset, offset + 2), 16) / 255;
    return channel <= 0.03928 ? channel / 12.92 : ((channel + 0.055) / 1.055) ** 2.4;
  });
  return 0.2126 * channels[0] + 0.7152 * channels[1] + 0.0722 * channels[2];
}

describe("design tokens and base cascade", () => {
  it("imports tokens.css and styles.css before App", () => {
    const tokensIndex = mainSource.indexOf('import "./tokens.css"');
    const stylesIndex = mainSource.indexOf('import "./styles.css"');
    const appIndex = mainSource.indexOf('import { App } from "./App"');
    expect(tokensIndex).toBeGreaterThan(-1);
    expect(stylesIndex).toBeGreaterThan(tokensIndex);
    expect(appIndex).toBeGreaterThan(stylesIndex);
  });

  it("defines unique tokens with a strictly monotonic dark elevation ladder", () => {
    const rootBlock = tokensSource.split("@media")[0];
    const definitions = [...rootBlock.matchAll(/^\s*(--[\w-]+)\s*:\s*([^;]+);/gm)];
    const map = new Map<string, string>();
    for (const [, name, value] of definitions) {
      expect(map.has(name)).toBe(false);
      map.set(name, value.trim());
    }
    const ladder = [
      "--color-canvas",
      "--color-inset",
      "--color-aside",
      "--color-panel",
      "--color-surface",
      "--color-composer",
      "--color-raised",
      "--color-floating",
      "--color-selected",
    ];
    const luminances = ladder.map(name => relativeLuminance(map.get(name)!));
    for (let i = 1; i < luminances.length; i++) {
      expect(luminances[i]).toBeGreaterThan(luminances[i - 1]);
    }
  });

  it("keeps styles.css free of raw colors and dangling token references", () => {
    expect(stylesSource.match(/#[0-9a-fA-F]{3,8}\b/g)).toBeNull();
    expect(stylesSource.match(/\brgba?\(/g)).toBeNull();
    const defined = new Set([...tokensSource.matchAll(/(--[\w-]+)\s*:/g)].map(match => match[1]));
    for (const [, name] of stylesSource.matchAll(/var\((--[\w-]+)/g)) {
      expect(defined.has(name), `missing token ${name}`).toBe(true);
    }
  });

  it("scopes danger hover to buttons and excludes range inputs from text-field borders", () => {
    expect(stylesSource).not.toMatch(/^\.danger:hover/m);
    expect(stylesSource).toContain("button.danger:hover:not(:disabled)");
    expect(stylesSource).toContain("[type=range]");
  });
});

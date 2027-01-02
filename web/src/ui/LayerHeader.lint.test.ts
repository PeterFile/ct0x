import { readdirSync, readFileSync } from "node:fs";
import { resolve } from "node:path";
import { expect, it } from "vitest";
import { styleRules } from "../test/styleRules";

function headerViolations(css: string) {
  const errors: string[] = [];
  for (const { selectorText, style } of styleRules(css)) {
    if (/\.ui-layer-header\b|\.(ui-dialog|ui-drawer|ui-layer-panel)\b\s*>?\s*header\b/.test(selectorText)) {
      for (const property of ["overflow", "overflow-x", "overflow-y", "overflow-inline", "overflow-block"]) {
        const value = style.getPropertyValue(property);
        if (value && value !== "visible") errors.push(selectorText + " " + property + ": " + value);
      }
      for (const property of ["height", "block-size", "max-height", "max-block-size"]) {
        const value = style.getPropertyValue(property);
        if (value && value !== (property.startsWith("max-") ? "none" : "auto")) {
          errors.push(selectorText + " 标题必须能随内容换行增高");
        }
      }
    }
    if (selectorText.includes(".ui-layer-close") && /^(absolute|fixed)$/.test(style.position)) {
      errors.push(selectorText + " 关闭按钮必须参与标题布局");
    }
  }
  return errors;
}

it("弹窗和抽屉的标题区不允许滚动或裁切，关闭按钮始终参与布局", () => {
  const root = resolve(import.meta.dirname, "..");
  const errors: string[] = [];
  for (const file of readdirSync(root, { recursive: true, encoding: "utf8" })) {
    if (!file.endsWith(".css")) continue;
    const css = readFileSync(resolve(root, file), "utf8");
    if (!/ui-(layer-header|layer-close|layer-panel|dialog|drawer)/.test(css)) continue;
    errors.push(...headerViolations(css).map(issue => file + " " + issue));
  }
  expect(errors).toEqual([]);
});

it("校验窄屏和嵌套样式，允许正文滚动", () => {
  expect(headerViolations(`
    .ui-dialog-body { overflow: auto; }
    .ui-layer-header { overflow: visible; }
    @media (max-width: 380px) {
      .ui-drawer > header { overflow-y: auto; }
      .ui-layer-header { block-size: 28px; & h2 { overflow: clip; } }
      button.ui-layer-close { position: absolute; }
    }
  `)).toHaveLength(4);
});

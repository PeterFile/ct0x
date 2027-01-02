import { readdirSync, readFileSync } from "node:fs";
import { resolve } from "node:path";
import { parseSync, Visitor, type ESTree } from "vite";
import { expect, it } from "vitest";
import { styleRules } from "../test/styleRules";

function toastStyles(css: string, shared = false) {
  const errors: string[] = [];
  const rules = styleRules(css);
  if (shared) {
    const stack = rules.find(rule => rule.selectorText === ".toast-stack")?.style;
    if (stack?.position !== "fixed" || !stack.top || !stack.right || !stack.zIndex) errors.push("通知必须固定在视口上层");
    const slot = rules.find(rule => rule.selectorText === ".toast-slot")?.style;
    if (slot?.display !== "contents") errors.push("通知挂载点不得占据布局空间");
  }
  for (const { selectorText, style } of rules) {
    if (!/\.toast-/.test(selectorText)) continue;
    if (!shared) errors.push(selectorText + " 通知样式只允许在 ui/toast.css 中定义");
    else if (/\.toast-(stack|slot)\b/.test(selectorText) &&
      (style.getPropertyValue("all") || style.position && style.position !== "fixed" ||
        selectorText.includes(".toast-slot") && style.display && style.display !== "contents")) {
      errors.push(selectorText + " 不得重置通知定位或挂载点布局");
    }
  }
  return errors;
}

function isToast(node: ESTree.Node): boolean {
  if (node.type === "JSXExpressionContainer") return isToast(node.expression);
  if (node.type === "LogicalExpression") return isToast(node.right);
  if (node.type === "ConditionalExpression") return isToast(node.consequent) || isToast(node.alternate);
  if (node.type === "MemberExpression") return isToast(node.property);
  if (node.type === "Identifier") return node.name === "feedback";
  return node.type === "JSXElement" && node.openingElement.name.type === "JSXIdentifier" && node.openingElement.name.name === "Toast";
}

function toastCalls(source: string) {
  const errors: string[] = [];
  const { program } = parseSync("view.tsx", source);
  new Visitor({
    JSXElement(node) {
      const { name, attributes } = node.openingElement;
      if (name.type !== "JSXIdentifier") return;
      const report = (message: string) => errors.push(source.slice(0, node.start).split("\n").length + " " + message);
      let slot = false;
      for (const attr of attributes) {
        if (attr.type !== "JSXAttribute" || attr.name.type !== "JSXIdentifier") continue;
        const key = attr.name.name;
        if (name.name === "Toast" && (key === "className" || key === "style")) report("禁止局部定位通知");
        if (key === "className" && attr.value?.type === "Literal") {
          if (String(attr.value.value).includes("toast-stack")) report("请使用共享 Toast");
          slot = attr.value.value === "toast-slot";
        }
        if (key === "footer" && attr.value && isToast(attr.value)) report("通知不能单独撑起页脚");
      }
      const children = node.children.filter(child => child.type !== "JSXText" || child.value.trim());
      if (!slot && /^[a-z]/.test(name.name) && children.length === 1 && isToast(children[0])) report("通知不能单独包裹在占位元素中");
    },
  }).visit(program);
  return errors;
}

it("所有通知使用共享浮层，业务调用不能覆盖定位或创建占位容器", () => {
  const root = resolve(import.meta.dirname, "..");
  const errors: string[] = [];
  for (const file of readdirSync(root, { recursive: true, encoding: "utf8" })) {
    if (!/\.(tsx|css)$/.test(file) || file.endsWith(".test.tsx")) continue;
    const source = readFileSync(resolve(root, file), "utf8");
    const path = file.replaceAll("\\", "/");
    if (file.endsWith(".css") && (source.includes("toast-") || path === "ui/toast.css")) {
      errors.push(...toastStyles(source, path === "ui/toast.css").map(issue => file + " " + issue));
    }
    if (path !== "ui/Toast.tsx" && /Toast|toast-stack|feedback/.test(source) && file.endsWith(".tsx")) {
      errors.push(...toastCalls(source).map(issue => file + ":" + issue));
    }
  }
  expect(errors).toEqual([]);
});

it("禁止定位退回文档流、窄屏重置、业务覆盖和通知独占的行或页脚", () => {
  const css = ".toast-stack { position: fixed; top: 16px; right: 16px; z-index: 30 } .toast-slot { display: contents }";
  expect(toastStyles(css, true)).toEqual([]);
  expect(toastStyles(css.replace("fixed", "relative"), true)).not.toEqual([]);
  expect(toastStyles(css + "@media (width < 390px) { .toast-stack { position: static } }", true)).not.toEqual([]);
  expect(toastStyles(".panel .toast-slot { display: block }")).not.toEqual([]);
  expect(toastStyles(css + ".toast-stack { &.narrow { position: unset } }", true)).not.toEqual([]);
  expect(toastCalls('<><Toast /><div className="toast-slot">{write.feedback}</div></>')).toEqual([]);
  expect(toastCalls('<Dialog footer={write.feedback}><div>{ready && <Toast style={local} />}</div></Dialog>')).toHaveLength(3);
});

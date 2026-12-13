import type { ElementContent, Root } from "hast";

function hasText(node: ElementContent): boolean {
  return node.type === "text" ? /\S/.test(node.value) : node.type === "element" && node.children.some(hasText);
}

export function planCard() {
  return (tree: Root) => {
    const section: ElementContent[] = [];
    for (const child of tree.children) {
      if (child.type === "doctype") return;
      if (section.length && child.type === "element" && (child.tagName === "h1" || child.tagName === "h2")) break;
      section.push(child);
    }
    if (!section.some((node, index) => index > 0 && hasText(node))) return;
    tree.children.splice(0, section.length, {
      type: "element", tagName: "section", properties: { className: ["message-plan"], ariaLabel: "方案" }, children: section,
    });
  };
}

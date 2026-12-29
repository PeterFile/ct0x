import { t } from "../../i18n/chat";
import type { ElementContent, Root } from "hast";

function hasText(node: ElementContent): boolean {
  return node.type === "text" ? /\S/.test(node.value) : node.type === "element" && node.children.some(hasText);
}

function markPlanLinks(node: ElementContent) {
  if (node.type !== "element") return;
  if (node.tagName === "a") node.properties.dataPlanLink = true;
  else node.children.forEach(markPlanLinks);
}

export function planSection() {
  return (tree: Root) => {
    const section: ElementContent[] = [];
    for (const child of tree.children) {
      if (child.type === "doctype") return;
      if (section.length && child.type === "element" && (child.tagName === "h1" || child.tagName === "h2")) break;
      section.push(child);
    }
    if (!section.some((node, index) => index > 0 && hasText(node))) return;
    section.forEach(markPlanLinks);
    tree.children.splice(0, section.length, {
      type: "element", tagName: "section", properties: { ariaLabel: t("方案") }, children: section,
    });
  };
}

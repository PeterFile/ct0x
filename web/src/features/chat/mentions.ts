import { t } from "../../i18n/chat";
import type { Element, ElementContent, Root } from "hast";
import type { Member, MessageReference } from "../../api/types";

export type RecipientNames = ReadonlyMap<string, { shared: boolean; label: string; recipient: string; active: boolean; name: string }>;

export function recipientNames(members: Member[]): RecipientNames {
  const counts = new Map<string, number>();
  for (const { name, role } of members) {
    if (!name) continue;
    counts.set(name, (counts.get(name) ?? 0) + 1);
    if (role) {
      const label = name + " " + role;
      counts.set(label, (counts.get(label) ?? 0) + 1);
    }
  }
  return new Map(members.map(member => {
    const name = member.name || t("成员");
    const shared = !member.name || counts.get(name) !== 1;
    const role = member.role ? name + " " + member.role : name;
    const label = shared && (!member.role || counts.get(role) !== 1) ? role + " " + member.id : role;
    return [member.id, { shared, label, recipient: shared ? label : name, active: member.status === "active", name }];
  }));
}

export function highlightMentions(ids: readonly string[], names: RecipientNames) {
  return () => (tree: Root) => {
    const remaining = new Set(ids);
    function split(text: string): ElementContent[] {
      const children: ElementContent[] = [];
      let cursor = 0;
      for (const match of text.matchAll(/(?:^|[\s\p{P}])@/gu)) {
        const start = match.index + match[0].length - 1;
        if (start < cursor) continue;
        const tail = text.slice(start + 1);
        const id = [...remaining].find(id => {
          const entry = names.get(id);
          return entry?.active && !entry.shared && tail.startsWith(entry.name) &&
            !/^[a-zA-Z0-9_]/.test(tail.slice(entry.name.length)) &&
            ![...names.values()].some(other => other.name.length > entry.name.length && tail.startsWith(other.name));
        });
        if (!id) continue;
        remaining.delete(id);
        if (start > cursor) children.push({ type: "text", value: text.slice(cursor, start) });
        cursor = start + 1 + names.get(id)!.name.length;
        children.push({
          type: "element",
          tagName: "mark",
          properties: { className: ["message-mention"], dataMemberId: id },
          children: [{ type: "text", value: text.slice(start, cursor) }],
        });
        if (!remaining.size) break;
      }
      if (cursor < text.length) children.push({ type: "text", value: text.slice(cursor) });
      return children;
    }
    function visit(node: Element | Root) {
      node.children = node.children.flatMap(child => {
        if (child.type === "text" && remaining.size && child.value.includes("@")) return split(child.value);
        if (child.type === "element" && !["pre", "code", "a"].includes(child.tagName)) visit(child);
        return [child];
      });
    }
    visit(tree);
    if (!remaining.size) return;
    tree.children.unshift({ type: "element", tagName: "div", properties: { className: ["message-mentions"], ariaLabel: t("收件人") },
      children: [...remaining].map(id => {
        const name = names.get(id);
        const label = name ? name.recipient + (name.active ? "" : t("（已退出）")) : t("成员 {0}", id);
        return { type: "element", tagName: "span", properties: {}, children: [{ type: "text", value: "@" + label }] };
      }) });
  };
}

const taskUrlPrefixPattern = /[a-z][a-z0-9+.-]*:\/\/\S*$/i;
const asciiWordChar = /[A-Za-z0-9_]/;

function hasMentionBarClass(node: Element) {
  const classes = node.properties?.className;
  return Array.isArray(classes) && classes.includes("message-mentions");
}

export function highlightTaskReferences(references: readonly MessageReference[]) {
  const byTaskId = new Map<string, string>();
  const titleCounts = new Map<string, number>();
  for (const item of references) {
    if (item.kind !== "task") continue;
    const title = item.title.trim();
    if (!title || byTaskId.has(item.task_id)) continue;
    byTaskId.set(item.task_id, item.title);
    titleCounts.set(item.title, (titleCounts.get(item.title) ?? 0) + 1);
  }
  const candidates = [...byTaskId.entries()]
    .filter(([, title]) => titleCounts.get(title) === 1)
    .map(([taskId, title]) => ({ taskId, title, endsWithAsciiWord: asciiWordChar.test(title[title.length - 1] ?? "") }))
    .sort((a, b) => b.title.length - a.title.length);

  return () => (tree: Root) => {
    if (!candidates.length) return;
    function split(text: string): ElementContent[] {
      const children: ElementContent[] = [];
      let cursor = 0;
      let searchFrom = 0;
      while (searchFrom < text.length) {
        const start = text.indexOf("#", searchFrom);
        if (start < 0) break;
        searchFrom = start + 1;
        if (start < cursor) continue;
        const prev = start > 0 ? text[start - 1] : "";
        if (prev && (/[A-Za-z0-9_&/#]/.test(prev) || taskUrlPrefixPattern.test(text.slice(0, start)))) continue;
        const tail = text.slice(start + 1);
        const matched = candidates.find(entry => {
          if (!tail.startsWith(entry.title)) return false;
          if (!entry.endsWithAsciiWord) return true;
          const next = tail[entry.title.length] ?? "";
          return !next || !asciiWordChar.test(next);
        });
        if (!matched) continue;
        if (start > cursor) children.push({ type: "text", value: text.slice(cursor, start) });
        cursor = start + 1 + matched.title.length;
        searchFrom = cursor;
        children.push({
          type: "element",
          tagName: "span",
          properties: { className: ["message-task-ref"], dataTaskId: matched.taskId },
          children: [{ type: "text", value: text.slice(start, cursor) }],
        });
      }
      if (cursor === 0) return [{ type: "text", value: text }];
      if (cursor < text.length) children.push({ type: "text", value: text.slice(cursor) });
      return children;
    }
    function visit(node: Element | Root) {
      node.children = node.children.flatMap(child => {
        if (child.type === "text" && child.value.includes("#")) return split(child.value);
        if (child.type === "element" && !["pre", "code", "a", "mark"].includes(child.tagName) && !hasMentionBarClass(child)) {
          visit(child);
        }
        return [child];
      });
    }
    visit(tree);
  };
}

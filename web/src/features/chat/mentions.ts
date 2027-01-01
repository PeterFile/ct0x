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

export function protectedWords(text: string) {
  const ranges: { start: number; end: number }[] = [];
  let end = 0;
  for (const match of text.matchAll(/[^\s，。！？；：、（）「」『』【】《》“”‘’,;!?()[\]{}"']+/gu)) {
    if (match.index < end) continue;
    const path = /[\\/]/.test(match[0]);
    if (!path && !/[\w.-]@|[\p{L}\d]\.[\p{L}\d]/u.test(match[0])) continue;
    end = match.index + match[0].length;
    while (path && end < text.length && !/[\s，。！？；：、（）「」『』【】《》“”‘’"']/u.test(text[end])) end++;
    ranges.push({ start: match.index, end });
  }
  let range = 0;
  return (start: number, stop: number) => {
    while (range < ranges.length && ranges[range].end <= start) range++;
    return range < ranges.length && ranges[range].start < stop;
  };
}

function groupAddresses(text: string, ids: readonly string[], names: RecipientNames) {
  const delimiter = /[\s,，:：、。!！?？；;]/;
  const seen = new Set<string>();
  const addresses = new Map<number, { length: number; id?: string }>();
  let start = 0;
  while (text[start] === "@") {
    const tail = text.slice(start + 1);
    let name = tail.split(delimiter, 1)[0];
    const broadcast = !start && ids.length > 1 && name.toLowerCase() === "everyone";
    if (!broadcast) {
      for (const entry of names.values()) {
        const end = entry.name.length;
        if (end > name.length && tail.startsWith(entry.name) && (tail.length === end || delimiter.test(tail[end]))) name = entry.name;
      }
    }
    if (!name) break;
    const id = ids[seen.size];
    const entry = names.get(id);
    const bound = !broadcast && !seen.has(name) && entry?.active && !entry.shared && entry.name === name;
    addresses.set(start, { length: name.length, id: bound ? id : undefined });
    if (broadcast) break;
    seen.add(name);
    start += name.length + 1;
    while (start < text.length && delimiter.test(text[start])) start++;
  }
  return addresses;
}

export function highlightMentions(ids: readonly string[], names: RecipientNames, groupAddress = false) {
  return () => (tree: Root) => {
    const remaining = new Set(ids);
    const first = tree.children[0];
    const head = groupAddress && first?.type === "element" && first.tagName === "p" ? first.children[0] : undefined;
    function split(text: string, leading: boolean): ElementContent[] {
      const children: ElementContent[] = [];
      const protectedText = protectedWords(text);
      let cursor = 0;
      const addresses = leading ? groupAddresses(text, ids, names) : undefined;
      for (const match of text.matchAll(/(?:^|[\s\p{P}])@/gu)) {
        const start = match.index + match[0].length - 1;
        if (start < cursor) continue;
        const tail = text.slice(start + 1);
        const address = addresses?.get(start);
        const id = address ? address.id : [...remaining].find(id => {
          const entry = names.get(id);
          return entry?.active && !entry.shared && tail.startsWith(entry.name) &&
            !/^[a-zA-Z0-9_]/.test(tail.slice(entry.name.length)) &&
            ![...names.values()].some(other => other.name.length > entry.name.length && tail.startsWith(other.name));
        });
        const length = id ? names.get(id)!.name.length : address?.length;
        if (!length) continue;
        const stop = start + 1 + length;
        if (protectedText(start, stop)) continue;
        if (id) remaining.delete(id);
        if (start > cursor) children.push({ type: "text", value: text.slice(cursor, start) });
        cursor = stop;
        children.push({
          type: "element",
          tagName: id ? "mark" : "span",
          properties: id ? { className: ["message-mention"], dataMemberId: id } : { dataGroupAddress: true },
          children: [{ type: "text", value: text.slice(start, cursor) }],
        });
        if (!remaining.size && !addresses) break;
      }
      if (cursor < text.length) children.push({ type: "text", value: text.slice(cursor) });
      return children;
    }
    function visit(node: Element | Root) {
      node.children = node.children.flatMap(child => {
        if (child.type === "text" && remaining.size && child.value.includes("@")) return split(child.value, child === head);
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
        return { type: "element", tagName: "span", properties: { dataRecipientId: id }, children: [{ type: "text", value: "@" + label }] };
      }) });
  };
}

const taskUrlPrefixPattern = /[a-z][a-z0-9+.-]*:\/\/\S*$/i;
const asciiWordChar = /[A-Za-z0-9_]/;

function isMention(node: Element) {
  if (node.tagName === "mark" || node.properties.dataGroupAddress) return true;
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
        if (child.type === "element" && !["pre", "code", "a"].includes(child.tagName) && !isMention(child)) {
          visit(child);
        }
        return [child];
      });
    }
    visit(tree);
  };
}

type NameMatch = (text: string, offset: number) => string | undefined;

export function botNameMatcher(names: Iterable<string>): NameMatch | undefined {
  const values = new Set(names);
  if (!values.size) return;
  const lengths = new Map<string, number[]>();
  for (const name of values) {
    const group = lengths.get(name[0]) ?? [];
    if (!group.includes(name.length)) group.push(name.length);
    lengths.set(name[0], group);
  }
  for (const group of lengths.values()) group.sort((a, b) => b - a);
  return (text, offset) => {
    const group = lengths.get(text[offset]);
    if (!group) return;
    for (const length of group) {
      if (offset + length > text.length) continue;
      const name = text.slice(offset, offset + length);
      if (values.has(name)) return name;
    }
  };
}

export function botTextParts(text: string, matchName: NameMatch) {
  const parts: { text: string; name?: string }[] = [];
  const protectedText = protectedWords(text);
  let cursor = 0;
  for (let offset = 0; offset < text.length; offset++) {
    const name = matchName(text, offset);
    if (!name) continue;
    const start = offset > cursor && text[offset - 1] === "@" ? offset - 1 : offset;
    const stop = offset + name.length;
    offset = stop - 1;
    if (protectedText(start, stop)) continue;
    if ((asciiWordChar.test(name[0]) && start && asciiWordChar.test(text[start - 1])) ||
      (asciiWordChar.test(name.at(-1)!) && stop < text.length && asciiWordChar.test(text[stop]))) continue;
    if (start > cursor) parts.push({ text: text.slice(cursor, start) });
    parts.push({ text: text.slice(start, stop), name });
    cursor = stop;
  }
  if (cursor < text.length) parts.push({ text: text.slice(cursor) });
  return parts;
}

export function highlightBots(matchName: NameMatch) {
  return () => (tree: Root) => {
    function visit(node: Element) {
      if (["pre", "code", "a"].includes(node.tagName) || isMention(node) || node.properties.dataTaskId) return;
      node.children = node.children.flatMap(child => {
        if (child.type === "text") return botTextParts(child.value, matchName).map<ElementContent>(({ text, name }) =>
          name ? { type: "element", tagName: "span", properties: { dataBotName: name }, children: [{ type: "text", value: text }] }
            : { type: "text", value: text });
        if (child.type === "element") visit(child);
        return [child];
      });
    }
    for (const child of tree.children) if (child.type === "element") visit(child);
  };
}

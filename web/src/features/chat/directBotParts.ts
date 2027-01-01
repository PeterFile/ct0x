import type { Element, ElementContent, Root } from "hast";
import { inDirectChat, validId } from "../../api/directChats";
import type { DirectChat, Message } from "../../api/types";
import { protectedWords } from "./mentions";

export type DirectBotText = { direct: DirectChat; message: Message; fresh: boolean };

function directRanges({ message, direct, fresh }: DirectBotText, path: string, content: string) {
  const parts = message.direct_bot_parts;
  const platform = message.source_kind === "platform" && message.sender_id === "platform";
  const created = message.source_kind === "member" && message.sender_id === direct.bot_id && message.has_team_plan === true;
  if (!fresh || direct.read_only || direct.handoff || direct.branch || direct.team_host_id || message.inherited_author ||
      message.handoff_request || message.has_bot_lookup || !platform && !created ||
      !validId(message.id) || !validId(direct.id) || !validId(direct.bot_id) || message.direct_chat_id !== direct.id ||
      !inDirectChat(message, path) || message.project_id !== (direct.project_id ?? "") || message.content !== content ||
      /[\uD800-\uDFFF]/u.test(content) || !Array.isArray(parts) || !parts.length) return [];

  const points = Array.from(content);
  const protectedText = protectedWords(content);
  const ranges: { start: number; end: number; id: string }[] = [];
  let cursor = 0;
  let offset = 0;
  for (const part of parts) {
    if (!part || (part.bot_id !== "" && !validId(part.bot_id)) || !Number.isSafeInteger(part.start) || !Number.isSafeInteger(part.length) ||
        part.start < cursor || part.length < 1 || part.start + part.length > points.length) return [];
    while (cursor < part.start) offset += points[cursor++].length;
    const start = offset;
    while (cursor < part.start + part.length) offset += points[cursor++].length;
    if (part.bot_id && !protectedText(start, offset)) ranges.push({ start, end: offset, id: part.bot_id });
  }
  return ranges;
}

export function highlightDirectBotParts(source: DirectBotText, path: string, content: string) {
  const ranges = directRanges(source, path, content);
  return () => (tree: Root) => {
    if (!ranges.length) return;
    function visit(node: Element) {
      if (["pre", "code", "a", "blockquote", "script", "style"].includes(node.tagName) ||
          node.children.some(child => child.type !== "element" && child.type !== "text")) return;
      node.children = node.children.flatMap<ElementContent>(child => {
        if (child.type === "element") visit(child);
        if (child.type !== "text") return [child];
        const from = child.position?.start.offset;
        const to = child.position?.end.offset;
        if (from === undefined || to === undefined || content.slice(from, to) !== child.value) return [child];
        const children: ElementContent[] = [];
        let cursor = from;
        for (const part of ranges) {
          if (part.start < from || part.end > to) continue;
          if (cursor < part.start) children.push({ type: "text", value: content.slice(cursor, part.start) });
          children.push({
            type: "element", tagName: "span",
            properties: { dataDirectBotId: part.id, dataDirectChatId: source.direct.id },
            children: [{ type: "text", value: content.slice(part.start, part.end) }],
          });
          cursor = part.end;
        }
        if (cursor === from) return [child];
        if (cursor < to) children.push({ type: "text", value: content.slice(cursor, to) });
        return children;
      });
    }
    for (const child of tree.children) if (child.type === "element") visit(child);
  };
}

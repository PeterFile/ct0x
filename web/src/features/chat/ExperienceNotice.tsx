import { useLayoutEffect, useRef, useState } from "react";
import { Disclosure } from "../../ui/Accordion";
import { Button } from "../../ui/Button";
import type { Message } from "../../api/types";

export type ExperiencePage = { id: string; keyword: string; before?: string };
export type ExperienceShare = ExperiencePage & { message: Message; problem: string; recipient: string };
const empty = new Map<string, ExperienceShare>();

export function useExperienceShares(path: string) {
  const [items, setItems] = useState<ReadonlyMap<string, ExperienceShare>>(empty);
  const active = useRef(path);
  useLayoutEffect(() => {
    active.current = path;
    setItems(empty);
  }, [path]);
  function record(item: ExperienceShare) {
    if (path && path === active.current) setItems(previous => new Map(previous).set(item.message.id, item));
  }
  return { items, record };
}

export function verifiedShare(message: Message, item?: ExperienceShare) {
  if (!item || message.sender_id !== "user" || message.source_kind !== "local_user_policy" || message.subarea_id ||
      message.task_id || message.reply_to_message_id || !message.content || !message.channel_id || !message.project_id) return;
  const original = item.message;
  if (!original.subarea_id && !original.task_id && !original.reply_to_message_id && original.id === message.id &&
      original.content === message.content && original.sequence === message.sequence && original.created_at === message.created_at &&
      original.sender_id === message.sender_id && original.source_kind === message.source_kind &&
      original.channel_id === message.channel_id && original.project_id === message.project_id) return item;
}

export function ExperienceNotice({ item, open }: { item: ExperienceShare; open: (page: ExperiencePage) => void }) {
  return <div className="experience-notice">
    <p>项目经验「{item.problem}」已排队发给{item.recipient}</p>
    <Button type="button" variant="link" onClick={() => open(item)}>查看经验</Button>
    <Disclosure variant="plain" className="notice-details" label="查看原请求">
      <p>{item.message.content}</p>
    </Disclosure>
  </div>;
}

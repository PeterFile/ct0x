import { t } from "../../i18n/schedules";
import { byLocale } from "../../i18n";
import { Fragment } from "react";
import { channelPath, query, request } from "../../api/client";
import type { Decision, InboxMessage, Scope } from "../../api/types";
import { Avatar, MemberName } from "../../Avatar";
import { Icon } from "../../Icon";
import { FilePreview, MessageContent, plainMessageExcerpt, type PreviewReference } from "../chat/MessageContent";
import { Button } from "../../ui/Button";
import { useDialogEntry } from "../../ui/Dialog";
import { Data } from "../../ui/ReadState";
import { usePage } from "../operations/shared";
import { questionPreview } from "./inboxData";

const date = byLocale(locale => new Intl.DateTimeFormat(locale, { dateStyle: "long" }));
const time = byLocale(locale => new Intl.DateTimeFormat(locale, { timeStyle: "short", hour12: false }));

export function InboxMessages({ scope, mentions, revision, onJump, decisions, onDecision }: {
  decisions?: Decision[]; onDecision: (decision: Decision) => void;
  scope: Scope & { subarea_id?: string }; mentions: boolean; revision: number; onJump: (scope: Scope, message: string) => void;
}) {
  const path = channelPath(scope);
  const [preview, setPreview, previewKey] = useDialogEntry<PreviewReference>();
  const page = usePage<InboxMessage>({ members: [], request, revision }, query(path + "/inbox", { limit: 10, mentions, subarea_id: scope.subarea_id }));
  return <Data {...page} label={t("消息预览")}>
    {page.data?.items.map((message, index, items) => {
      const created = new Date(message.created_at);
      const day = date().format(created);
      const quote = message.reply_to_message_id;
      const platform = message.source_kind === "platform";
      const decision = decisions?.find(item => item.relay !== "direct_chat" && item.status === "open" && item.source_message_id === message.id && channelPath(item) === path &&
        item.subarea_id === scope.subarea_id);
      return <Fragment key={message.id}>
        {items.length > 1 && (!index || day !== date().format(new Date(items[index - 1].created_at))) && <div className="inbox-day"><span>{day}</span></div>}
        <article className="inbox-message">
          <Avatar id={message.sender_id} kind={platform ? "system" : "member"} size={32} />
          <div>
            <header>
              <MemberName id={platform ? undefined : message.sender_id} distinguish>{platform ? t("平台") : message.sender_name || t("频道成员")}</MemberName>
              <time dateTime={message.created_at} tabIndex={0}>
                {items.length === 1 && day + " "}{time().format(created)}
              </time>
            </header>
            {quote && <Button type="button" variant="link" className="inbox-quote" aria-description={t("跳转到被引用的消息")}
              onClick={() => onJump(scope, quote)}>
              <Icon name="reply" size={14} />{plainMessageExcerpt(message.quote_excerpt ?? "") || t("查看引用")}
            </Button>}
            <MessageContent content={questionPreview(message, decision) ?? message.content} path={path} onPreview={setPreview} />
            {decision && <Button type="button" variant="link" className="inbox-jump" onClick={() => onDecision(decision)}>{t("在收件箱查看问题")}</Button>}
            <Button type="button" variant="link" className="inbox-jump" onClick={() => onJump(scope, message.id)}>
              {scope.subarea_id ? t("到子区看原消息") : t("到频道看原消息")}
            </Button>
          </div>
        </article>
      </Fragment>;
    })}
    {page.data && !page.data.items.length && <p className="muted">{t("本页消息已读")}</p>}
    {page.controls}
    {preview && <FilePreview key={previewKey} reference={preview} onClose={() => setPreview(undefined)} />}
  </Data>;
}

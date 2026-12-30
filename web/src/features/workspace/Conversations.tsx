import { t } from "../../i18n/workspace";
import { useId, useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { createPortal } from "react-dom";
import { channelPath } from "../../api/client";
import { directPath } from "../../api/directChats";
import type { BotConversation, Channel, ConversationIndex, DirectChat, Project } from "../../api/types";
import { Icon, type IconName } from "../../Icon";
import { Disclosure } from "../../ui/Accordion";
import { EmptyState } from "../../ui/EmptyState";
import { Button } from "../../ui/Button";
import { DialogSurface } from "../../ui/Dialog";
import { Input } from "../../ui/Input";
import { BotPortrait } from "../members/Bots";

export type ConversationRow = {
  path: string;
  pinned: boolean;
} & (
  | { channel: Channel; project: Project; chat?: never }
  | { chat: DirectChat; project?: Project; channel?: never }
);

export function conversationRows(index?: ConversationIndex, projects?: Project[], chats?: DirectChat[], removed?: ReadonlySet<string>) {
  const byProject = new Map(projects?.map(p => [p.id, p]));
  const byChat = new Map(chats?.map(c => [c.id, c]));
  const active: ConversationRow[] = [];
  const grouped = new Map<string, ConversationRow[]>();
  for (const item of index?.items ?? []) {
    const { channel, pinned } = item;
    let row: ConversationRow;
    if (channel) {
      const project = byProject.get(channel.project_id);
      const path = channelPath({ project_id: channel.project_id, channel_id: channel.id });
      if (!project || removed?.has(path)) continue;
      row = { channel, project, pinned, path };
    } else {
      const chat = byChat.get(item.direct_chat_id);
      if (!chat) continue;
      const project = chat.project_id ? byProject.get(chat.project_id) : undefined;
      if (chat.project_id && !project) continue;
      row = { chat, project, pinned, path: directPath(chat.id) };
    }
    if (!row.channel?.archived_at && !row.project?.archived_at) active.push(row);
    if (!row.project) continue;
    const key = row.project.unassigned ? "" : row.project.id;
    const rows = grouped.get(key) ?? [];
    rows.push(row);
    grouped.set(key, rows);
  }
  return { active, grouped };
}

export function ConversationGroup({ label, icon, current, expanded, onToggle, count, showCount, actions, children }: {
  label: string; icon: IconName; current?: boolean; expanded: boolean; onToggle: () => void;
  count?: number; showCount?: boolean; actions?: ReactNode; children: ReactNode;
}) {
  return <section className={current == null ? "tree-group" : "tree-group tree-project"} aria-label={label}>
    <Disclosure variant="plain" className="tree-disclosure" chevron={false}
      open={expanded} onOpenChange={onToggle} summaryProps={{
        role: "button", tabIndex: 0, className: "tree-group-header tree-project-button",
        "aria-label": label, "aria-expanded": expanded, "aria-current": current ? "page" : undefined,
        ...count && { "data-unread": true },
        "aria-description": count ? t("{0} 条未读", count) : undefined,
      }} label={<>
        <Icon name={icon} size={16} className="tree-project-icon" />
        <span>{label}</span>
        {!!count && showCount && <small className="inbox-unread">{t("未读 {0}", count)}</small>}
        <Icon name="down" size={14} className="tree-chevron" />
      </>}>
      <div className="tree-group-body" aria-hidden={!expanded}>{children}</div>
    </Disclosure>
    {actions && <div className="tree-project-actions">{actions}</div>}
  </section>;
}

type Match = {
  key: string;
  label: string;
  detail: string;
  icon: ReactNode;
  open: () => void;
};

export function ConversationSearch({ projects, rows, bots, onProject, onOpen, onBot, error, loading }: {
  projects?: Project[]; rows: ConversationRow[]; bots: BotConversation[];
  onProject: (id: string) => void; onOpen: (item: ConversationRow) => void; onBot: (bot: BotConversation) => void;
  error?: string; loading: boolean;
}) {
  const [trigger, setTrigger] = useState<HTMLButtonElement>();
  const [query, setQuery] = useState("");
  const [selection, setSelection] = useState<string>();
  const input = useRef<HTMLInputElement>(null);
  const composing = useRef(false);
  const listId = useId();
  const term = query.trim().toLowerCase();
  const matches: Match[] = [];
  const match = (text?: string) => text?.toLowerCase().includes(term);
  if (trigger) {
    for (const { id, name, archived_at, unassigned } of projects ?? []) {
      if (archived_at || unassigned || !match(name)) continue;
      matches.push({ key: "project-" + id, label: name, detail: t("项目"), icon: <Icon name="folder" size={16} />, open: () => onProject(id) });
    }
    for (const bot of bots) {
      if (!match(bot.name)) continue;
      matches.push({ key: "bot-" + bot.id, label: bot.name, detail: "Bot", icon: <BotPortrait bot={bot} size={20} />, open: () => onBot(bot) });
    }
    for (const row of rows) {
      const { channel, chat, project } = row;
      const label = channel ? channel.name : chat.title;
      if (!match(label) && !match(project?.name) && !match(chat?.bot_name)) continue;
      matches.push({ key: row.path, label, detail: chat ? [chat.branch ? t("分支") : t("私聊"), chat.bot_name, project?.name].filter(Boolean).join(" · ") : channel.bot_group ? t("Bot 群聊") : project.name,
        icon: channel?.bot_group ? <Icon name="members" size={18} /> : chat && <BotPortrait bot={{ id: chat.bot_id, avatar: chat.bot_avatar }} size={20} />,
        open: () => onOpen(row) });
    }
  }
  const active = Math.max(0, matches.findIndex(item => item.key === selection));
  const current = matches[active];
  const activeId = current ? listId + "-" + active : undefined;
  useLayoutEffect(() => {
    if (activeId) document.getElementById(activeId)?.scrollIntoView?.({ block: "nearest" });
  }, [activeId, query]);

  function choose(item: Match) {
    setTrigger(undefined);
    item.open();
  }

  return <>
    <Button variant="link" className="notification-button" aria-haspopup="dialog" onClick={event => {
      setTrigger(event.currentTarget);
      setSelection(undefined);
      setQuery("");
      composing.current = false;
    }}><Icon name="search" size={15} />{t("搜索")}</Button>
    {createPortal(<DialogSurface className="ui-dialog tree-search" aria-label={t("搜索会话")} open={!!trigger}
      trigger={trigger} initialFocus={input} onDismiss={() => setTrigger(undefined)}>
      <header>
        <Input ref={input} role="combobox" aria-expanded={true} aria-controls={listId} aria-autocomplete="list"
          aria-label={t("搜索项目、频道或 Bot")} placeholder={t("搜索项目、频道或 Bot")} autoComplete="off"
          aria-activedescendant={activeId} leadingIcon={<Icon name="search" size={16} />} value={query}
          onValueChange={value => { setQuery(value); setSelection(undefined); }}
          onCompositionStart={() => { composing.current = true; }} onCompositionEnd={() => { composing.current = false; }}
          onKeyDown={event => {
            if (composing.current || event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229) return;
            if (event.key === "Escape") {
              event.preventDefault();
              setTrigger(undefined);
            } else if (current && event.key === "Enter") {
              event.preventDefault();
              choose(current);
            } else if (current && (event.key === "ArrowDown" || event.key === "ArrowUp")) {
              event.preventDefault();
              const next = active + (event.key === "ArrowDown" ? 1 : -1);
              setSelection(matches[(next + matches.length) % matches.length].key);
            }
          }} />
        <Button type="button" variant="icon" aria-label={t("关闭搜索")} onClick={() => setTrigger(undefined)}><Icon name="close" size={16} /></Button>
      </header>
      <div id={listId} role="listbox" aria-label={t("搜索结果")}>
        {matches.map((item, index) => <button type="button" role="option" tabIndex={-1} key={item.key} id={listId + "-" + index}
          aria-label={item.label + " " + item.detail} aria-selected={active === index} onClick={() => choose(item)}>
          {item.icon}<span>{item.label}</span><small>{item.detail}</small>
        </button>)}
      </div>
      {error ? <p role="alert">{error}</p> : loading ? <p role="status">{t("正在读取会话…")}</p> :
        !current && <EmptyState compact variant="no-results" className="tree-empty" title={term ? t("没有匹配的结果") : t("暂无项目、会话或 Bot")} />}
    </DialogSurface>, document.body)}
  </>;
}

import { t } from "../../i18n/remote";
import { useLocale } from "../../i18n";
import { useEffect, useMemo, useReducer, useRef, useState, type ReactNode } from "react";
import { api, channelPath, errorText, pendingWrites, request, subscribeJournal } from "../../api/client";
import { directChatsPath, directPath } from "../../api/directChats";
import { eventRevision, useEvents } from "../../api/events";
import { useCatalog, useQuery } from "../../api/queries";
import type { BotConversation, ConversationIndex, DirectChat, InboxChannel, Project } from "../../api/types";
import { Portrait, storedAppearance } from "../../Avatar";
import { Icon } from "../../Icon";
import { Button } from "../../ui/Button";
import { Dialog, useDialogExit } from "../../ui/Dialog";
import { EmptyState } from "../../ui/EmptyState";
import { useIconTips } from "../../ui/useIconTips";
import { extractChannelScope } from "../chat/composerTokens";
import { useChatUploads } from "../chat/uploads";
import { summarizeInbox } from "../inbox/inboxData";
import { RemoteActions } from "./RemoteActions";
import { RemoteConversation } from "./RemoteConversation";
import { TeamGroupDialog, type TeamHost } from "./TeamGroupDialog";
import { RemoteWrites } from "./RemoteWrites";

type ProjectSummary = Pick<Project, "id" | "name" | "archived_at">;

function conversations(index: ConversationIndex, projects: ProjectSummary[], chats: DirectChat[], team?: TeamHost) {
  const byProject = new Map(projects.map(p => [p.id, p]));
  const direct = new Map(chats.map(chat => [chat.id, chat]));
  const rows: RemoteRow[] = [];
  for (const { pinned = false, channel, direct_chat_id } of index.items ?? []) {
    if (channel) {
      const scope = { project_id: channel.project_id, channel_id: channel.id };
      const project = byProject.get(channel.project_id);
      const readOnly = !project || !!(project.archived_at || channel.archived_at);
      const group = channel.bot_group ? team : undefined;
      const detail = [group ? t("团队群聊") : project?.name, !project ? t("项目不可用") : readOnly ? t("已归档") : group ? "" : t("频道")].filter(Boolean).join(" · ");
      rows.push({ path: channelPath(scope), scope, title: channel.name, detail, pinned, readOnly, group });
    } else {
      const chat = direct.get(direct_chat_id);
      if (!chat) continue;
      const detail = [chat.project_name, chat.branch ? t("分支") : t("私聊"), chat.bot_name, chat.read_only && t("历史")].filter(Boolean).join(" · ");
      rows.push({ path: directPath(chat.id), chat, title: chat.title, detail, pinned, readOnly: !!chat.read_only });
    }
  }
  rows.sort((a, b) => Number(b.pinned) - Number(a.pinned));
  return { rows, bots: index.bots ?? [] };
}

export type RemoteRow = { path: string; title: string; detail: string; pinned: boolean; readOnly: boolean; group?: TeamHost } & (
  { chat: DirectChat; scope?: never } | { chat?: never; scope: { project_id: string; channel_id: string } }
);

function BotPicker({ title, bots, online, open, close }: {
  title: string;
  bots: BotConversation[]; online: boolean; open: (path: string) => void; close: () => void;
}) {
  const dialog = useDialogExit(close);
  const [busy, setBusy] = useState("");
  const active = useRef(false);
  useEffect(() => {
    active.current = true;
    return () => { active.current = false; };
  }, []);
  const [failure, setFailure] = useState("");
  async function choose(bot: BotConversation) {
    if (busy || !online || bot.primary_unavailable) return;
    const path = api + "/bots/" + encodeURIComponent(bot.id) + "/primary-chat";
    if ((bot.team_host_id || !bot.primary_chat_id) && pendingWrites().some(write => write.path === path)) {
      setFailure(t("主会话写入待确认，请先核对结果。"));
      return;
    }
    setBusy(bot.id);
    setFailure("");
    try {
      const existing = !bot.team_host_id && bot.primary_chat_id;
      const body = bot.team_host_id ? { team_host_id: bot.team_host_id } : {};
      const id = existing || (await request<DirectChat>(path, { method: "POST", body })).id;
      if (!active.current) return;
      dialog.onDismiss();
      open(directPath(id));
    } catch (error) {
      setFailure(errorText(error));
    } finally {
      setBusy("");
    }
  }
  return <Dialog {...dialog} title={title} icon={<Icon name="bots" size={18} />} busy={!!busy}>
    {!bots.length && <EmptyState compact title={t("暂无 Bot")} description={t("请先在主机上添加 Bot。")} />}
    {bots.map(bot => <Button key={bot.id} variant="link" className="client-row" disabled={!online || !!busy || bot.primary_unavailable}
      onClick={() => void choose(bot)}>
      {bot.team_host_id ? <Portrait appearance={storedAppearance(bot.id, bot.avatar)} seed={bot.id} size={28} />
        : <Icon name="thread" size={16} />}
      <span>{bot.name}{bot.primary_unavailable && <small>{t("主会话暂不可用")}</small>}</span>
      <Icon name="chevronRight" size={16} />
    </Button>)}
    {failure && <p role="alert">{failure}</p>}
  </Dialog>;
}

export function RemoteWorkspace({ renderHost, onHosts, verify, teamHostID, team, suspended }: {
  teamHostID?: string; team?: TeamHost; suspended?: boolean;
  renderHost: (offline: boolean) => ReactNode; onHosts: () => void; verify: () => void;
}) {
  useIconTips();
  const locale = useLocale();
  const [selection, select] = useState("");
  const events = useEvents(extractChannelScope(selection));
  const { status, changes } = events;
  const pickerTitle = teamHostID ? t("选择团队 Bot") : t("打开 Bot 私聊");
  const [revision, refresh] = useReducer(n => n + 1, 0);
  const subscribed = changes.reset > 0;
  const projectRevision = eventRevision(changes, "project");
  const channelRevision = Math.max(projectRevision, eventRevision(changes, "channel"), eventRevision(changes, "message"));
  const directRevision = Math.max(projectRevision, eventRevision(changes, "direct_chat"), eventRevision(changes, "bot"));
  const index = useQuery<ConversationIndex>(subscribed ? api + "/conversations" : "", Math.max(channelRevision, directRevision) + revision);
  const projects = useCatalog<ProjectSummary>(subscribed ? api + "/projects" : "", projectRevision + revision);
  const chats = useCatalog<DirectChat>(subscribed ? directChatsPath : "", directRevision + revision);
  const mismatch = index.data && (index.data.team_host_id !== teamHostID ||
    index.data.bots?.some(bot => bot.team_host_id !== teamHostID));
  const error = mismatch ? t("Bot 目录与当前主机不符，请重新连接。") : index.error || projects.error || chats.error;
  const blocked = !!mismatch || !!teamHostID && (status !== "live" || !!suspended || !!error);
  const online = status === "live" && !blocked;
  const data = useMemo(() => !blocked && index.data && projects.data && chats.data ? conversations(index.data, projects.data, chats.data, team) : undefined,
    [blocked, index.data, projects.data, chats.data, locale, team]);
  useEffect(() => {
    if (status === "offline" && !document.hidden) verify();
  }, [status, verify]);
  const inbox = useQuery<InboxChannel[]>(subscribed ? api + "/me/inbox" : "", Math.max(channelRevision, eventRevision(changes, "inbox")) + revision);
  const summary = useMemo(() => summarizeInbox(inbox.data), [inbox.data]);
  const [writes, setWrites] = useState(pendingWrites);
  const [picker, setPicker] = useState(false);
  const [creating, setCreating] = useState(false);
  useEffect(() => {
    if (blocked) {
      setPicker(false);
      setCreating(false);
      select("");
    }
  }, [blocked]);
  const uploads = useChatUploads();
  const current = data?.rows.find(row => row.path === selection);
  const trigger = useRef<HTMLButtonElement>(null);
  useEffect(() => subscribeJournal(() => setWrites(pendingWrites())), []);
  useEffect(() => {
    window.addEventListener("aw:remote-confirmed", refresh);
    return () => window.removeEventListener("aw:remote-confirmed", refresh);
  }, [refresh]);

  const notice = status === "offline" ? t("连接中断，正在重连。当前内容可能已过期。") : error || inbox.error;
  return <main className="client-workspace client-active" data-selected={!!current}>
    <RemoteWrites online={online} teamHostID={teamHostID} />
    <aside>
      <header>
        <h1>{t("会话")}</h1>
        {!teamHostID && <Button variant="icon" aria-label={pickerTitle} data-tip={t("开私聊")} disabled={!data || !online} onClick={() => setPicker(true)}>
          <Icon name="plus" size={16} />
        </Button>}
        {!current && <RemoteActions changes={changes} online={online} onSelect={select} />}
        <Button variant="link" onClick={onHosts}>{t("切换主机")}</Button>
      </header>
      {renderHost(status === "offline")}
      <nav aria-label={t("会话")}>
        {teamHostID && <Button variant="link" className="client-row client-directory" disabled={!data || !online} onClick={() => setPicker(true)}>
          <Icon name="bots" size={16} /><span>{pickerTitle}</span><Icon name="chevronRight" size={16} />
        </Button>}
        {team && <Button variant="link" className="client-row client-directory" disabled={!data || !online} onClick={() => setCreating(true)}>
          <Icon name="members" size={16} /><span>{t("新建团队群聊")}</span><Icon name="plus" size={16} />
        </Button>}
        {notice && data && <p role="status">{notice}</p>}
        {!data && error ? <EmptyState compact variant="error" title={error} primaryAction={{ label: t("重试"), onClick: refresh }} />
          : !data ? <p role="status">{notice || t("正在读取会话…")}</p> : !data.rows.length ? <EmptyState compact title={t("暂无会话")} />
          : data.rows.map(row => {
            const unread = row.chat ? row.chat.unread : summary.channelUnread.get(row.path);
            return <Button key={row.path} variant="link" className="client-row" aria-current={row === current ? "page" : undefined}
              onClick={event => { trigger.current = event.currentTarget; select(row.path); }}>
              <Icon name={row.group ? "members" : row.scope ? "hash" : row.chat.branch ? "reply" : "thread"} size={16} />
              <span>{row.title}<small>{row.detail}</small></span>
              <span className="client-count">
                {!!unread && <small aria-label={t("{0} 条未读", unread)}>{unread}</small>}
                {row.pinned && <Icon name="pin" size={14} />}
              </span>
            </Button>;
          })}
      </nav>
    </aside>
    {current && data ? <RemoteConversation key={current.path} row={current} bots={data.bots} events={events} writes={writes}
      inbox={summary.byPath.get(current.path)} uploads={uploads} notice={notice} refresh={refresh} onSelect={select}
      back={() => {
        select("");
        requestAnimationFrame(() => trigger.current?.focus());
      }} /> : <div className="client-center"><EmptyState title={t("选择会话查看消息")} /></div>}
    {creating && team && data && online && <TeamGroupDialog team={team} bots={data.bots} writes={writes} close={() => setCreating(false)}
      saved={result => { select(channelPath(result)); refresh(); }} />}
    {picker && !blocked && <BotPicker title={pickerTitle} bots={data?.bots ?? []} online={online} close={() => setPicker(false)}
      open={path => { select(path); refresh(); }} />}
  </main>;
}

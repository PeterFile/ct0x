import { t } from "../../i18n/remote";
import { useLocale } from "../../i18n";
import { Fragment, useEffect, useLayoutEffect, useMemo, useReducer, useRef, useState } from "react";
import { api, errorText, pendingWrites, query, request, type Write } from "../../api/client";
import { branchesPath, directPath, validId } from "../../api/directChats";
import { eventRevision, type useEvents } from "../../api/events";
import { useCatalog, useQuery } from "../../api/queries";
import type { AgentRun, BotConversation, BranchInput, BranchSource, DirectActivity, DirectChat, InboxChannel, Member, Message, Page, Scope } from "../../api/types";
import { Avatar, MemberName, Portrait, storedAppearance } from "../../Avatar";
import { Icon } from "../../Icon";
import { Button } from "../../ui/Button";
import { Dialog, useDialogExit } from "../../ui/Dialog";
import { EmptyState } from "../../ui/EmptyState";
import { formatDateTime, formatShortDateTime } from "../../ui/format";
import { Input } from "../../ui/Input";
import { Select } from "../../ui/Select";
import { DeliveryOutcomes } from "../chat/DeliveryOutcomes";
import { DirectRead } from "../chat/DirectActivity";
import { useFeed, useTimeline } from "../chat/history";
import { liveStatusLabel } from "../chat/liveStatus";
import { BotLink } from "../chat/BotLink";
import { chatNames } from "../chat/authorNames";
import { recipientNames, type RecipientNames } from "../chat/mentions";
import { FilePreview, MessageContent, type PreviewReference } from "../chat/MessageContent";
import { routeDelivery, routeText } from "../chat/routeLabels";
import type { useChatUploads } from "../chat/uploads";
import { inboxReadBody } from "../inbox/inboxData";
import { runStates } from "../operations/tasks";
import { RemoteActions } from "./RemoteActions";
import { quoteTeamMessage, RemoteComposer } from "./RemoteComposer";
import { TeamBotLinks, TeamQuoteAuthor } from "./TeamBotLinks";
import { TeamGroupDialog } from "./TeamGroupDialog";
import type { RemoteRow } from "./RemoteWorkspace";

type Events = ReturnType<typeof useEvents>;
type FromHost<T> = T & { team_host_id?: string };
type Props = {
  row: RemoteRow; bots: BotConversation[]; events: Events; writes: Write[]; uploads: ReturnType<typeof useChatUploads>;
  notice?: string; inbox?: InboxChannel; refresh: () => void; onSelect: (path: string) => void; back: () => void;
};

function inConversation(row: RemoteRow, target?: Partial<Scope> & { direct_chat_id?: string; subarea_id?: string }) {
  if (!target || target.subarea_id) return false;
  return row.chat ? target.direct_chat_id === row.chat.id :
    target.project_id === row.scope.project_id && target.channel_id === row.scope.channel_id;
}

function pendingBranch(writes: Write[], row: RemoteRow, id: string) {
  return writes.some(write => {
    if (write.path !== branchesPath || write.method !== "POST") return false;
    const source = (write.body as BranchInput | undefined)?.source;
    return source?.message_id === id && inConversation(row, source);
  });
}

function Branch({ row, bots, message, online, writes, close, open }: Pick<Props, "row" | "bots" | "writes"> & {
  message: Message; online: boolean; close: () => void; open: (path: string) => void;
}) {
  const dialog = useDialogExit(close);
  const active = useRef(false);
  useLayoutEffect(() => {
    active.current = true;
    return () => { active.current = false; };
  }, []);
  const [bot, setBot] = useState(row.chat?.bot_id || bots[0]?.id || "");
  const [title, setTitle] = useState("");
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState("");
  const disabled = !online || busy || row.readOnly || !bots.some(item => item.id === bot) || pendingBranch(writes, row, message.id);

  async function create() {
    if (disabled) return;
    const team_host_id = bots.find(candidate => candidate.id === bot)?.team_host_id;
    const source: BranchSource = row.scope ? { ...row.scope, message_id: message.id } : { direct_chat_id: row.chat.id, message_id: message.id };
    if (pendingBranch(pendingWrites(), row, message.id)) {
      setFailure(t("已有分支写入待确认，请先核对结果。"));
      return;
    }
    setBusy(true);
    try {
      const chat = await request<DirectChat>(branchesPath, {
        method: "POST", body: { source, bot_id: bot, team_host_id, title: title.trim() || undefined },
        branchProject: row.chat ? row.chat.project_id ?? "" : undefined,
      });
      if (!active.current) return;
      dialog.onDismiss();
      open(directPath(chat.id));
    } catch (error) {
      setFailure(errorText(error));
    } finally {
      setBusy(false);
    }
  }
  return <Dialog {...dialog} title={t("从此消息创建分支")} busy={busy} bodyClassName="ws-stack"
    description={t("复制「{0}」中截至这条消息的历史。不会重发消息，附件只保留名称。", row.title)}
    footer={<Button disabled={disabled} loading={busy} onClick={() => void create()}>{t("创建分支")}</Button>}>
    <label>{t("接手的 Bot")}<Select disabled={busy} value={bot} options={bots.map(item => ({ label: item.name, value: item.id }))}
      onChange={event => setBot(event.currentTarget.value)} /></label>
    <Input label={t("分支名称（可选）")} value={title} onValueChange={setTitle} disabled={busy} maxLength={120} />
    {failure && <p role="alert">{failure}</p>}
  </Dialog>;
}

function Activity({ row, events, names, revision, settled }: Pick<Props, "row" | "events"> & {
  names: RecipientNames; revision: number; settled: () => void;
}) {
  const { scope, path, chat } = row;
  const { changes, status, activity, activityFresh } = events;
  const online = status === "live";
  const [tick, poll] = useReducer(n => n + 1, 0);
  const snapshot = useQuery<DirectActivity>(chat && online ? path + "/activity" : "", revision + tick);
  const runs = useQuery<Page<FromHost<AgentRun>>>(scope && online ? query(api + "/me/agent-runs", { ...scope, limit: 5 }) : "",
    Math.max(eventRevision(changes, "turn", scope), eventRevision(changes, "task", scope)));
  const running = useRef<string | undefined>(undefined);
  const direct = snapshot.data;
  useEffect(() => {
    if (!direct || snapshot.error) return;
    const active = direct.state === "running" || direct.state === "queued" || direct.state === "starting";
    if (running.current && (!active || direct.turn_id !== running.current)) settled();
    running.current = active ? direct.turn_id : undefined;
    if (active) {
      const timer = window.setTimeout(poll, 500);
      return () => window.clearTimeout(timer);
    }
  }, [direct, snapshot.error, settled]);

  if (!online) return null;
  if (snapshot.error || runs.error) return <p role="alert">{t("无法读取运行状态，{0}", snapshot.error || runs.error)}</p>;
  const live = [...activity.values()].filter(run => !run.closed && !run.subarea_id);
  if (live.length) return <div className="client-progress" aria-label={t("当前运行")}>
    {live.map(run => <div key={run.turn_id} data-turn={run.turn_id}>
      <span><BotLink memberId={run.member_id}>{names.get(run.member_id)?.recipient}</BotLink> {liveStatusLabel(run, activityFresh)}</span>
      {run.text && <p>{run.text}</p>}
    </div>)}
  </div>;
  if (direct?.state && direct.state !== "succeeded") return <div className="client-progress" data-turn={direct.turn_id}>
    <span>{chat?.bot_name} {direct.state === "queued" ? t("排队中") : runStates[direct.state]}</span>
    {direct.state === "running" && direct.text && <p>{direct.text}</p>}
  </div>;
  const active = runs.data?.items?.filter(run => ["starting", "running", "cancel_requested"].includes(run.state));
  const shown = active?.length ? active : runs.data?.items?.slice(0, 1);
  return shown?.length ? <p className="client-progress">{shown.map((run, index) => {
    const label = row.group && run.team_host_id === row.group.id && names.get(run.member_id)?.recipient;
    return <Fragment key={run.id ?? index}>
      {index > 0 && " · "}
      {label ? <BotLink memberId={run.member_id}>{label}</BotLink> : run.member_name}
      {(label || run.member_name) && " "}{runStates[run.state]}
    </Fragment>;
  })}</p> : null;
}

export function RemoteConversation({ row, bots, events, writes, uploads, notice, inbox, refresh, onSelect, back }: Props) {
  const { path, scope, chat, readOnly, pinned } = row;
  const { changes, status } = events;
  const online = status === "live";
  const [showGroup, setShowGroup] = useState(false);
  const [branch, setBranch] = useState<Message>();
  const [preview, setPreview] = useState<PreviewReference>();
  const [failure, setFailure] = useState("");
  const [revision, reload] = useReducer(n => n + 1, 0);
  const locale = useLocale();
  const team = row.group?.authors && !readOnly ? row.group : undefined;
  const directory = team ? "/bot-group/members" : "/members";
  const memberRevision = eventRevision(changes, "member", scope) + (row.group ? revision : 0);
  const members = useCatalog<FromHost<Member>>(scope && online ? path + directory : "", memberRevision);
  const mismatch = useMemo(() => {
    if (!team || !members.data) return false;
    const seen = new Set<string>();
    for (const member of members.data) {
      if (member.team_host_id !== team.id || member.project_id !== scope?.project_id || member.channel_id !== scope?.channel_id ||
          !validId(member.id) || !validId(member.bot_id) || seen.has(member.id)) return true;
      seen.add(member.id);
    }
    return false;
  }, [team, members.data, scope]);
  const available = !members.error && !!members.data && !mismatch && (!team || members.revision === memberRevision);
  const roster = mismatch ? undefined : members.data;
  const { names, mentions, authors, byMember } = useMemo(() => {
    if (!team) {
      const names = recipientNames(roster ?? []);
      return { names, mentions: names };
    }
    const { recipients, authors } = chatNames(roster ?? []);
    const names = new Map([...recipients].map(([id, entry]) => [id, { ...entry, recipient: authors.get(id)?.name ?? entry.recipient }]));
    const mentions = new Map([...names].map(([id, entry]) => [id, entry.active ? entry : { ...entry, recipient: entry.name }]));
    return { names, mentions, authors, byMember: new Map(roster?.map(member => [member.id, member])) };
  }, [team, roster, locale]);
  const participants = useMemo(() => {
    if (!row.group) return;
    const directory = new Map(bots.filter(bot => bot.team_host_id === row.group?.id).map(bot => [bot.id, bot]));
    return new Map((roster ?? []).map(member => [member.id, directory.get(member.bot_id ?? "")]));
  }, [row.group, roster, bots]);
  const directBotNames = useMemo(() => new Map(bots.map(bot => [bot.id, bot.name])), [bots]);
  const version = chat ? eventRevision(changes, "direct_chat", { entity_id: chat.id })
    : Math.max(eventRevision(changes, "message", scope), eventRevision(changes, "delivery", scope), eventRevision(changes, "turn", scope));
  const feed = useFeed(path, version + revision, online, undefined, scope?.project_id ?? chat?.project_id ?? "", changes.reset);
  const messages = useMemo(() => row.group && new Map(feed.items.map(item => [item.id, item])), [feed.items, row.group]);
  const timeline = useTimeline(path, online, feed, undefined, undefined, undefined, undefined, chat?.first_unread_message_id);
  const lastRead = useRef("");
  const through = inbox?.through_message_id;
  const pin = api + "/conversations/pin";
  const matchesPin = (write: Write) => write.path === pin && write.method === "PUT" &&
    inConversation(row, write.body as Partial<Scope> | undefined);
  const pinLabel = pinned ? t("取消置顶") : t("置顶会话");

  useLayoutEffect(() => { timeline.list.current?.focus({ preventScroll: true }); }, [timeline.list]);
  useEffect(() => {
    if (!online || readOnly || !timeline.reading || !inbox || !through || lastRead.current === through ||
        !feed.items.some(message => message.id === through)) return;
    const read = api + "/me/inbox/read";
    if (pendingWrites().some(write => write.path === read && write.method === "POST" &&
        (write.body as ReturnType<typeof inboxReadBody> | undefined)?.channels?.some(target =>
          target.through_message_id === through && inConversation(row, target)))) return;
    lastRead.current = through;
    void request(read, { method: "POST", body: inboxReadBody([inbox]) })
      .catch(error => setFailure(t("已读位置更新失败，{0}", errorText(error))));
  }, [online, readOnly, inbox, row, through, feed.items, timeline.reading, writes]);

  async function togglePin() {
    const target = chat ? { direct_chat_id: chat.id } : scope;
    if (!online || readOnly || pendingWrites().some(matchesPin)) return;
    setFailure("");
    try {
      await request(pin, { method: "PUT", body: { ...target, pinned: !pinned } });
      refresh();
    } catch (error) {
      setFailure(errorText(error));
    }
  }

  return <section className="client-reader" data-bubbles={!!scope || undefined} aria-label={row.title}>
    <header>
      <Button variant="icon" aria-label={t("返回会话列表")} data-tip={t("返回")} onClick={back}><Icon name="back" size={18} /></Button>
      <h2>{row.title}</h2><small>{row.detail}</small>
      {row.group && <Button variant="link" aria-label={t("群成员")} disabled={!online || readOnly || !available}
        onClick={() => setShowGroup(true)}><Icon name="members" size={16} /> {roster?.filter(m => m.status === "active").length}</Button>}
      <Button variant="icon" aria-label={pinLabel} data-tip={pinned ? t("取消") : t("置顶")} disabled={!online || readOnly || writes.some(matchesPin)}
        onClick={() => void togglePin()}><Icon name={pinned ? "pinOff" : "pin"} size={16} /></Button>
      <RemoteActions scope={scope} chatId={chat?.id} changes={changes} online={online} readOnly={readOnly} onSelect={onSelect} />
    </header>
    <TeamBotLinks team={team} bots={bots} members={available && online ? roster : undefined}>
    <div role="region" aria-label={t("消息时间线")} tabIndex={0} ref={timeline.list} onScroll={timeline.rememberScroll}>
      <div ref={timeline.stream}>
        {chat?.branch && <p className="client-origin">{t("分支来源 · {0}", chat.branch.source_title)}</p>}
        {feed.failure && <EmptyState compact variant="error" title={feed.failure} primaryAction={{ label: t("重试"), onClick: feed.retry }} />}
        {!feed.failure && !feed.ready && <p role="status">{t("正在读取消息…")}</p>}
        {!feed.failure && feed.ready && !feed.items.length && <EmptyState title={t("暂无消息")} />}
        {feed.items.map((message, index) => {
          const gap = feed.gaps.get(message.sequence);
          const prev = feed.items[index - 1];
          const at = new Date(message.created_at);
          const before = prev && new Date(prev.created_at);
          const delta = before && at.getTime() - before.getTime();
          const divider = scope && (gap || !before || at.toDateString() !== before.toDateString() || delta < 0 || delta >= 7 * 60_000);
          const grouped = prev && !gap && !divider && prev.sender_id === message.sender_id && prev.inherited_author === message.inherited_author &&
            prev.source_kind === message.source_kind && prev.created_at?.slice(0, 10) === message.created_at?.slice(0, 10);
          const kind = message.sender_id === "user" ? "user" : message.source_kind === "platform" ? "system" : "member";
          const author = message.inherited_author || (kind === "user" ? t("我") : kind === "system" ? t("系统") :
            chat ? chat.bot_id === message.sender_id ? chat.bot_name : directBotNames.get(message.sender_id) || message.sender_id :
              names.get(message.sender_id)?.recipient || message.sender_id);
          const bot = kind === "member" ? participants?.get(message.sender_id) : undefined;
          const joined = row.group && kind === "system" && message.content.match(/^(.+) (加入了群聊|退出了群聊)$/su);
          const quote = message.reply_to_message_id && messages?.get(message.reply_to_message_id);
          const outgoing = !!scope && kind === "user" && !message.inherited_author;
          const route = message.route;
          const status = route && (route.status === "pending" ? t("正在安排") : routeText(route, undefined, false, false).text);
          const outcomes = route && routeDelivery(route).outcomes;
          return <Fragment key={message.id}>
            {gap && <Button variant="link" disabled={!online || !!feed.paging} onClick={() => void feed.loadPage(gap)}>
              {feed.gapFailures.get(gap) || (gap.after_sequence ? t("加载中间消息") : t("查看更早消息"))}
            </Button>}
            {divider && <div className="client-group-date" role="separator" aria-label={formatDateTime(message.created_at)}>
              <time dateTime={message.created_at}>{formatShortDateTime(message.created_at)}</time>
            </div>}
            {joined ? <p className="client-group-date" data-message={message.id}>
              <BotLink memberId={message.sender_id}>{joined[1]}</BotLink> {t(joined[2] === "加入了群聊" ? "加入了群聊" : "退出了群聊")}
            </p> : <article data-message={message.id} data-grouped={!!grouped} data-team-group={row.group && !readOnly || undefined}
              data-outgoing={scope && kind !== "system" ? outgoing : undefined}
              aria-description={scope ? formatDateTime(message.created_at) : undefined}>
              {outgoing ? <span className="sr-only">{author}</span> : !grouped && <div className="client-author">
                <BotLink memberId={bot && !message.inherited_author ? message.sender_id : ""} author={authors?.get(message.sender_id)} plain>
                  {bot ? <Portrait appearance={storedAppearance(bot.id, bot.avatar)} seed={bot.id} size={32} />
                    : <Avatar kind={kind} id={message.sender_id} size={32} />}
                  <MemberName id={message.sender_id} tinted={kind === "member"}>{author}</MemberName>
                </BotLink>
                {!scope && <time dateTime={message.created_at}>{formatShortDateTime(message.created_at)}</time>}
              </div>}
              {quote && <div className="client-group-quote"><span>
                <TeamQuoteAuthor sender={quote.sender_id} names={names} /> · {quote.content}
              </span></div>}
              <MessageContent staticLinks path={path} content={message.content} members={available ? byMember : undefined}
                names={mentions} recipients={message.recipient_member_ids}
                groupAddress={!!team && !message.task_id && !message.subarea_id && kind === "user"}
                onPreview={!readOnly && online ? setPreview : undefined} />
              {status && <small>{status}</small>}
              {!!outcomes?.length && <DeliveryOutcomes outcomes={outcomes} names={names} />}
              {row.group && !readOnly && kind !== "system" && <Button variant="icon" className="client-group-reply"
                aria-label={t("回复 {0}", author)} data-tip={t("回复")} disabled={!online}
                onClick={() => quoteTeamMessage(path, row.group!.id, message)}><Icon name="reply" size={15} /></Button>}
              {!readOnly && <Button variant="icon" className="client-branch" aria-label={t("从此消息创建分支")} data-tip={t("建分支")}
                disabled={!online || !bots.length || pendingBranch(writes, row, message.id)} onClick={() => setBranch(message)}>
                <Icon name={row.group ? "thread" : "reply"} size={15} />
              </Button>}
            </article>}
          </Fragment>;
        })}
      </div>
    </div>
    <div className="discussion-composer">
      {notice && <p role="status">{notice}</p>}
      {failure && <p role="alert">{failure}</p>}
      {mismatch && <p role="alert">{t("成员目录与当前团队或群聊不符，请重新连接。")}</p>}
      {members.error && <p role="alert">{t("无法读取频道成员，{0}", members.error)}</p>}
      {chat && online && !readOnly && <DirectRead chat={chat} timeline={timeline} messages={feed.items} refresh={refresh} />}
      {!timeline.following && <Button variant="link" onClick={timeline.latest}>{t("返回最新消息")}</Button>}
      {readOnly ? <p className="channel-read-only" role="status">{chat?.handoff ? t("此交接会话仅供核对，请在原私聊继续。") :
        chat ? t("关联项目已永久删除。此私聊仅保留只读历史。") : t("项目或频道当前只读，仅可查看历史。")}</p> : <>
        <Activity row={row} events={events} names={names} revision={version} settled={reload} />
        <RemoteComposer path={path} teamHostID={row.group?.id} online={online && (!row.group || available)} writes={writes} names={scope ? names : undefined} preview={setPreview} uploads={uploads}
          sent={message => {
            if (chat) feed.add([message]);
            else reload();
            timeline.latest();
          }} />
      </>}
    </div>
    </TeamBotLinks>
    {showGroup && row.group && online && !readOnly && available && members.data &&
      <TeamGroupDialog team={row.group} group={{ path, name: row.title, members: members.data }} bots={bots} writes={writes}
        close={() => setShowGroup(false)} saved={() => { setShowGroup(false); reload(); }} />}
    {branch && !readOnly && <Branch row={row} message={branch} writes={writes} bots={bots} online={online} close={() => setBranch(undefined)}
      open={path => { onSelect(path); refresh(); }} />}
    {preview && !readOnly && <FilePreview reference={preview} onClose={() => setPreview(undefined)} />}
  </section>;
}

import { t } from "../../i18n/remote";
import { useCallback, useEffect, useReducer, useState, useSyncExternalStore } from "react";
import { createPortal } from "react-dom";
import { inQuestionChat } from "../../api/answers";
import { api, channelPath, getAnswerPath, pendingWrites, query, request, streamKey, subscribeJournal, type ApiRequest } from "../../api/client";
import { directChatsPath, directPath } from "../../api/directChats";
import { eventRevision, type Changes } from "../../api/events";
import { useCatalog, useQuery } from "../../api/queries";
import type { Decision, DirectChat, InboxChannel, InboxMessage, LiveChangeAction, Scope } from "../../api/types";
import { Icon } from "../../Icon";
import { Disclosure } from "../../ui/Accordion";
import { AlertBanner } from "../../ui/Alert";
import { Button } from "../../ui/Button";
import { Drawer } from "../../ui/Drawer";
import { useDialogExit } from "../../ui/Dialog";
import { Data } from "../../ui/ReadState";
import { Tabs } from "../../ui/Tabs";
import { SignedCounts } from "../changes/DiffStat";
import { useWorkspaceChanges } from "../changes/useWorkspaceChanges";
import { DecisionCard } from "../inbox/Inbox";
import { inboxReadBody } from "../inbox/inboxData";
import { usePage, useWrite, type Write } from "../operations/shared";
import OperationsPanel from "../operations";
import { RemoteTasks } from "./RemoteTasks";
import "./remote-actions.css";

type Props = {
  scope?: Scope;
  chatId?: string;
  changes: Changes;
  online: boolean;
  readOnly?: boolean;
  onSelect?: (path: string) => void;
};

type Panel = Props & { revision: number; refresh: () => void };

export function RemoteActions(props: Props) {
  const [trigger, setTrigger] = useState<HTMLButtonElement>();
  return <>
    <Button variant="icon" aria-label={t("打开待办与操作")} data-tip={t("待办")} disabled={!props.online}
      aria-haspopup="dialog" aria-expanded={!!trigger}
      onClick={event => setTrigger(event.currentTarget)}><Icon name="inbox" size={17} /></Button>
    {trigger && createPortal(<ActionDrawer key={props.chatId ?? (props.scope && channelPath(props.scope))}
      {...props} trigger={trigger} onClose={() => setTrigger(undefined)} />, document.body)}
  </>;
}

function ActionDrawer({ trigger, onClose, ...props }: Props & { trigger: HTMLElement; onClose: () => void }) {
  const dialog = useDialogExit(onClose);
  const [revision, refresh] = useReducer(n => n + 1, 0);
  useEffect(() => {
    window.addEventListener("aw:remote-confirmed", refresh);
    return () => window.removeEventListener("aw:remote-confirmed", refresh);
  }, []);
  const panel = { ...props, revision, refresh };
  const { scope, online, onSelect } = props;
  const items = [
    { value: "decisions", label: t("待办"), content: <Decisions {...panel} /> },
    { value: "inbox", label: t("收件箱"), content: <Unread {...panel} onSelect={onSelect && (path => {
      dialog.onDismiss();
      onSelect(path);
    })} /> },
  ];
  if (scope?.channel_id) {
    const terminalRevision = Math.max(eventRevision(props.changes, "terminal"), eventRevision(props.changes, "terminal", scope));
    items.push({ value: "tasks", label: t("任务"), content: <RemoteTasks {...panel} scope={scope} /> },
      { value: "terminal", label: t("终端"), content: <OperationsPanel section="terminal" request={request} scope={scope}
        members={[]} revision={revision + terminalRevision} readOnly={props.readOnly} terminalOffline={!online} /> },
      { value: "changes", label: t("工作区变更"), content: <Files projectId={scope.project_id} changes={props.changes} online={online} /> });
  }
  return <Drawer {...dialog} className="remote-actions" trigger={trigger} title={t("待办与操作")}>
    {!online && <AlertBanner variant="warning" size="sm" title={t("主机连接已中断，当前内容可能已过期。恢复连接后可继续操作。")} />}
    <Tabs label={t("会话操作")} size="sm" items={items} panelClassName="remote-actions-body" />
  </Drawer>;
}

const pendingPath = api + "/me/pending-decisions";

function Decisions({ scope, chatId, changes, online, readOnly, revision, refresh }: Panel) {
  const [issue, setIssue] = useState("");
  const current = revision + Math.max(eventRevision(changes, "decision", scope), eventRevision(changes, "project", scope && { project_id: scope.project_id }),
    chatId ? 0 : eventRevision(changes, "channel", scope), chatId ? 0 : eventRevision(changes, "turn", scope),
    chatId ? 0 : eventRevision(changes, "delivery", scope), scope ? 0 : eventRevision(changes, "bot"),
    scope ? 0 : eventRevision(changes, "direct_chat", chatId ? { entity_id: chatId } : undefined));
  const path = chatId ? directPath(chatId) + "/decisions" : query(pendingPath, { project_id: scope?.project_id, channel_id: scope?.channel_id });
  const pending = useCatalog<Decision>(path, current);
  const answered = usePage<Decision>({ members: [], request, revision: current },
    chatId ? "" : query(path, { status: "answered", limit: 20 }), undefined, false, t("更早回执"));
  const chatRevision = revision + Math.max(eventRevision(changes, "direct_chat"), eventRevision(changes, "bot"), eventRevision(changes, "project"));
  const chats = useCatalog<DirectChat>(scope ? "" : directChatsPath, chatRevision);
  const byId = new Map(chats.data?.map(chat => [chat.id, chat]));
  function matches(item: Decision) {
    if (item.relay === "direct_chat") {
      return !scope && (!chatId || chatId === item.direct_chat_id) && inQuestionChat(item, byId.get(item.direct_chat_id));
    }
    return !chatId && (!scope || item.project_id === scope.project_id && item.channel_id === scope.channel_id);
  }
  const receipts = (chatId ? pending.data : answered.data?.items)?.filter(item => item.status === "answered" && matches(item));
  const answeredVersions = new Map(receipts?.map(item => [item.id, item.version]));
  const open = pending.data?.filter(item => item.status === "open" && matches(item) && answeredVersions.get(item.id) !== item.version);
  const disabled = !online || !!readOnly || !!pending.error || pending.revision !== current;
  return <>
    {issue && <AlertBanner variant="warning" size="sm" title={issue} />}
    <Data data={scope || chats.data ? open : undefined} error={pending.error ?? chats.error} label={t("待办")} retry={refresh} empty={t("暂无待办")}>
      {open?.map(item => <Question key={item.id + ":" + item.version} item={item}
        direct={item.relay === "direct_chat" ? byId.get(item.direct_chat_id) : undefined}
        disabled={disabled || item.relay === "direct_chat" && (!!chats.error || chats.revision !== chatRevision)}
        onAnswer={(_, message) => {
          setIssue(message ?? "");
          if (!chatId) answered.first();
          refresh();
        }} />)}
    </Data>
    <h3>{t("已答回执")}</h3>
    <Data data={scope || chats.data ? receipts : undefined} error={chatId ? pending.error : answered.error} label={t("已答回执")} retry={refresh} empty={t("暂无已答回执")}>
      {receipts?.map(item => <DecisionCard key={item.id} decision={item} onAnswer={refresh} />)}
    </Data>
    {!chatId && answered.controls}
  </>;
}

function Question({ item, direct, disabled, onAnswer }: {
  item: Decision; direct?: DirectChat; disabled: boolean; onAnswer: (receipt?: Decision, message?: string) => void;
}) {
  const path = getAnswerPath(item.id);
  const submit = useCallback<ApiRequest>((url, options) => {
    if (url !== path || item.relay === "direct_chat") return request(url, options);
    const channelOrigin = { project_id: item.project_id, channel_id: item.channel_id, subarea_id: item.subarea_id, message_id: item.source_message_id };
    return request(url, { ...options, channelOrigin });
  }, [item, path]);
  const pending = useSyncExternalStore(subscribeJournal, () => pendingWrites().some(write => write.path === path));
  if (pending) return <p role="status">{t("{0} · 写入待确认，请核对主机回执。", item.question.text)}</p>;
  return <fieldset className="remote-question" disabled={disabled}>
    {item.kind === "handover" && <p>{[item.project_name, item.channel_name].filter(Boolean).join(" / ")}</p>}
    <DecisionCard decision={item} direct={direct} place={item.kind === "handover" ? "inbox" : "list"}
      unavailable={disabled} request={submit} onAnswer={onAnswer} />
  </fieldset>;
}

function Unread({ changes, revision, refresh, online, onSelect }: Panel) {
  const current = revision + Math.max(eventRevision(changes, "inbox"), eventRevision(changes, "message"),
    eventRevision(changes, "channel"), eventRevision(changes, "project"), eventRevision(changes, "direct_chat"));
  const channels = useQuery<InboxChannel[]>(api + "/me/inbox", current);
  const chats = useCatalog<DirectChat>(directChatsPath, current);
  const write = useWrite(request, refresh);
  const unread = chats.data?.filter(chat => chat.unread > 0);
  const disabled = !online || write.busy;
  const error = channels.error ?? chats.error;
  const [selected, select] = useState("");
  return <>
    {write.feedback}
    <Data data={channels.data && unread && [...channels.data, ...unread]} error={error} retry={refresh} label={t("收件箱")} empty={t("暂无未读消息")}>
      {channels.data?.map(row => {
        const target = channelPath(row);
        const key = streamKey(target, row.subarea_id);
        return <div key={key} className="remote-unread">
          <Disclosure label={[row.project_name, row.channel_name, row.subarea_name].filter(Boolean).join(" / ")}
            open={selected === key} onOpenChange={open => select(open ? key : "")}>
            {selected === key && <Preview row={row} revision={current} />}
          </Disclosure>
          <div className="remote-action-row">
            <span>{row.mentions ? t("{0} 条未读，{1} 条提及", row.unread, row.mentions) : t("{0} 条未读", row.unread)}</span>
            {onSelect && <Button variant="link" onClick={() => onSelect(target)}>{t("打开频道")}</Button>}
            <MarkRead item={row} write={write} disabled={disabled || !!channels.error || channels.revision !== current} />
          </div>
        </div>;
      })}
      {unread?.map(chat => <div key={chat.id} className="remote-unread">
        <strong>{t("私聊 · {0}", chat.title)}</strong>
        <div className="remote-action-row">
          <span>{t("{0} 条未读", chat.unread)}</span>
          {onSelect && <Button variant="link" onClick={() => onSelect(directPath(chat.id))}>{t("打开私聊")}</Button>}
          {!chat.read_only && <MarkRead item={chat} write={write} disabled={disabled || !!chats.error || chats.revision !== current} />}
        </div>
      </div>)}
    </Data>
  </>;
}

function MarkRead({ item, write, disabled }: { item: InboxChannel | DirectChat; write: Write; disabled: boolean }) {
  const channel = "channel_id" in item;
  const path = channel ? api + "/me/inbox/read" : directPath(item.id) + "/read";
  const through = channel ? item.through_message_id : item.last_message_id;
  const pending = useSyncExternalStore(subscribeJournal, () => pendingWrites().some(entry => {
    if (entry.method !== "POST" || entry.path !== path) return false;
    if (!channel) return (entry.body as { through_message_id?: string } | undefined)?.through_message_id === through;
    const bounds = (entry.body as ReturnType<typeof inboxReadBody> | undefined)?.channels;
    return Array.isArray(bounds) && bounds.some(bound => bound?.project_id === item.project_id &&
      bound.channel_id === item.channel_id && bound.subarea_id === item.subarea_id && bound.through_message_id === through);
  }));
  return <>
    {pending && !write.busy && <span role="status">{t("已读位置写入待确认。")}</span>}
    <Button variant="secondary" size="sm" disabled={disabled || pending || !through}
      onClick={() => void write.send(path, "POST", channel ? inboxReadBody([item]) : { through_message_id: through },
        { target: channel ? item.channel_name : item.title, action: t("标为已读"), receipt: t("已标为已读") })}>{t("标为已读")}</Button>
  </>;
}

function Preview({ row, revision }: { row: InboxChannel; revision: number }) {
  const page = usePage<InboxMessage>({ members: [], request, revision },
    query(channelPath(row) + "/inbox", { subarea_id: row.subarea_id, limit: 10 }));
  return <Data {...page} label={t("未读消息")} empty={t("本页消息已读")}>
    {page.data?.items.map(message => <p key={message.id}><strong>{message.sender_name || message.sender_id}</strong>　{message.content}</p>)}
    {page.controls}
  </Data>;
}

const fileActions = {
  editing: "编辑中", edited: "已编辑", creating: "新建中", created: "已新建", deleting: "删除中", deleted: "已删除", reverted: "已还原",
} as const satisfies Record<LiveChangeAction, string>;

function Files({ projectId, changes, online }: { projectId: string; changes: Changes; online: boolean }) {
  const state = useWorkspaceChanges({ projectId, revision: eventRevision(changes, "project", { project_id: projectId }),
    readOnly: !online, request });
  const data = state.data;
  if (data && data.project_id !== projectId) return <p role="alert">{t("工作区变更与所选项目不符。")}</p>;
  return <Data {...state} data={data?.files} label={t("工作区变更")} empty={data?.partial ? t("部分变更无法显示。") : t("暂无工作区变更")}>
    {data?.partial && <p role="status">{t("仅显示部分工作区变更。")}</p>}
    {data?.files.map(file => <div key={file.key} className="remote-change">
      <code>{file.repository_name && file.repository_name + " / "}{file.old_path && file.old_path + " → "}{file.path}</code>
      <span>{t(fileActions[file.action])}{file.partial && t(" · 部分")}</span>
      {file.binary ? t("二进制文件") : <SignedCounts additions={file.additions} deletions={file.deletions} struck={file.action === "reverted"} />}
    </div>)}
  </Data>;
}

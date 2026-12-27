import { useLayoutEffect, useReducer, useRef, useState, type FormEvent } from "react";
import { createPortal } from "react-dom";
import { api, ApiError, errorText, request } from "../../api/client";
import { branchesPath, directChatsPath, directPath, validBranchSource } from "../../api/directChats";
import { sameModel } from "../../api/executorSwitch";
import { useCatalog, useQuery } from "../../api/queries";
import type { Bot, BotModel, BranchInput, BranchSource, DirectChat, DirectChatInput, Message, Project, ProviderStatus } from "../../api/types";
import { Icon } from "../../Icon";
import { Select } from "../../ui/Select";
import { BotChoices, BotPortrait } from "../members/Bots";
import { AgentDirectory, levels, ModelFields } from "../members/ModelFields";
import { readSourceMessage } from "../chat/history";
import "./direct-chats.css";

export type DirectList = {
  chats?: DirectChat[];
  current?: string;
  error?: string;
  botRevision: number;
  refresh: () => void;
  open: (id: string) => void;
  manageBots: () => void;
};

export function directTitles(items: DirectChat[]) {
  const taken = new Set(items.map(chat => chat.title));
  const names = new Map<string, string>();
  const counts = new Map<string, number>();
  for (const { id, title } of [...items].sort((a, b) => a.created_at.localeCompare(b.created_at) || a.id.localeCompare(b.id))) {
    let n = (counts.get(title) ?? 0) + 1;
    let label = title;
    if (n > 1) {
      while (taken.has(`${title} ${n}`)) n++;
      label = `${title} ${n}`;
    }
    counts.set(title, n);
    names.set(id, label);
    taken.add(label);
  }
  return items.map(chat => ({ ...chat, title: names.get(chat.id)! }));
}

function defaultTitle(bot: Bot, chats: DirectChat[]) {
  const taken = new Set(chats.map(chat => chat.title));
  const name = Array.from(bot.name).slice(0, 120);
  let title = name.join("");
  for (let i = 2; taken.has(title); i++) {
    const suffix = " " + i;
    title = name.slice(0, 120 - suffix.length).join("") + suffix;
  }
  return title;
}

export function NewDirectChat({ list, projects, branch, close }: {
  list: DirectList; projects?: Project[]; branch?: { source: BranchSource; title: string; chat?: DirectChat }; close: () => void;
}) {
  const dialog = useRef<HTMLDialogElement>(null);
  const [retry, refresh] = useReducer(value => value + 1, 0);
  const revision = list.botRevision + retry;
  const bots = useCatalog<Bot>(api + "/bots", revision);
  const providers = useQuery<ProviderStatus[]>(api + "/providers", retry);
  const [botId, setBotId] = useState(branch?.chat?.bot_id ?? "");
  const [model, setModel] = useState<BotModel>();
  const bot = bots.data?.find(item => item.id === botId);
  const [title, setTitle] = useState("");
  const [projectId, setProjectId] = useState("");
  const [failure, setFailure] = useState("");
  const [busy, setBusy] = useState(false);
  const choices = projects?.filter(project => !project.archived_at);
  const suggestion = branch ? Array.from(branch.title).slice(0, 117).join("") + "的分支" : bot ? defaultTitle(bot, list.chats ?? []) : "";
  const loading = bots.revision !== revision;
  const name = branch ? "分支" : "私聊";
  const description = branch && <p className="branch-description">
    复制「{branch.title}」中截至此处的历史，包含这条消息。创建时不会重发，附件只保留名称。
  </p>;

  useLayoutEffect(() => {
    const node = dialog.current!;
    node.showModal();
    node.querySelector<HTMLInputElement>("input")?.focus();
    return () => node.close();
  }, []);

  async function create(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!bot || busy || loading || bots.error) return;
    if (projectId && !choices?.some(project => project.id === projectId)) return setFailure("关联的项目已不可用，请重新选择。");
    if (Array.from(title.trim()).length > 120) return setFailure(name + "名称最多 120 个字。");
    const common = { bot_id: bot.id, title: title.trim() || suggestion };
    const body: DirectChatInput | BranchInput = branch
      ? { ...common, source: branch.source, model: model && !sameModel(model, bot) ? model : undefined }
      : { ...common, project_id: projectId || undefined };
    setFailure("");
    setBusy(true);
    try {
      const created = await request<DirectChat>(branch ? branchesPath : directChatsPath, {
        method: "POST", body, branchProject: branch?.chat ? branch.chat.project_id ?? "" : undefined,
      });
      list.refresh();
      if (!dialog.current?.open) return;
      close();
      list.open(created.id);
    } catch (error) {
      if (branch && error instanceof ApiError && [403, 404, 409, 412].includes(error.status)) list.refresh();
      setTitle(common.title);
      setFailure(errorText(error));
      setBusy(false);
    }
  }

  return createPortal(<dialog ref={dialog} className="ui-dialog tree-modal direct-modal" aria-label={"新建" + name}
    onCancel={event => { event.preventDefault(); if (!busy) close(); }}
    onClick={event => { if (event.target === event.currentTarget && !busy) close(); }}>
    <header className="ui-dialog-header">
      <h2>新建{name}</h2>
      <button type="button" className="icon-button" disabled={busy} aria-label={"关闭新建" + name} onClick={close}><Icon name="close" size={16} /></button>
    </header>
    {!bot ? <div className="ui-dialog-body">
      {description}
      <BotChoices items={bots.data} providers={providers.data ?? []} loading={loading} error={bots.error}
        retry={refresh} onChoose={item => { setBotId(item.id); setModel(undefined); setFailure(""); }} />
      {!loading && !bots.error && !bots.data?.length && <button type="button" className="button-secondary"
        onClick={() => { close(); list.manageBots(); }}>打开 Bot 管理</button>}
    </div> : <form className="tree-modal-form" onSubmit={create}>
      <div className="ui-dialog-body ws-form">
        {description}
        <div className="direct-choice">
          <BotPortrait bot={bot} />
          <strong>{bot.name}</strong>
          <button type="button" className="button-link" onClick={() => setBotId("")} disabled={busy}>更换 Bot</button>
        </div>
        <label><span className="ws-field-label">{name}名称</span>
          <input autoFocus value={title} disabled={busy} placeholder={suggestion} onChange={event => setTitle(event.target.value)} />
        </label>
        {branch ? <fieldset className="ws-field branch-model" disabled={busy}>
          <legend>Agent、模型和推理级别</legend>
          <AgentDirectory value={{ loading: !("revision" in providers) || providers.revision !== retry, error: providers.error, retry: refresh }}>
            <ModelFields key={bot.updated_at} providers={providers.data ?? []} initial={model ?? bot} withAccount={false}
              onApply={({ agent, model, level }) => setModel({ provider_id: agent, model: model || undefined, thinking_level: level || undefined })} />
          </AgentDirectory>
          <small>更改只对本分支生效，不会修改 Bot 的默认设置。</small>
        </fieldset> : <label><span className="ws-field-label">关联项目</span>
          <Select value={projectId} disabled={busy} onChange={event => setProjectId(event.target.value)}>
            <option value="">不关联项目</option>
            {projectId && !choices?.some(project => project.id === projectId) && <option value={projectId} disabled>项目已不可用</option>}
            {choices?.map(project => <option key={project.id} value={project.id}>{project.name}</option>)}
          </Select>
        </label>}
        {projectId && <small>可使用该项目的记忆，关联不会授予项目写入权限。永久删除项目后，私聊仅保留只读历史，不能再发送消息、使用项目记忆或打开文件。</small>}
        {bots.error && <p role="alert">Bot 读取失败，{bots.error} <button type="button" className="button-link" onClick={refresh}>重新读取</button></p>}
        {failure && <p role="alert">{failure}</p>}
      </div>
      <footer className="ui-dialog-footer">
        <button type="submit" className="primary" disabled={busy || loading || !!bots.error}>{busy ? "正在创建…" : branch ? "创建分支" : "开始私聊"}</button>
      </footer>
    </form>}
  </dialog>, document.body);
}

export function DirectChats({ list, projects, drafts }: { list: DirectList; projects?: Project[]; drafts: Set<string> }) {
  const [creating, setCreating] = useState(false);
  return <section className="direct-list" aria-label="私聊">
    <div className="tree-section-label">
      <span>私聊</span>
      <button type="button" className="icon-button" aria-label="新建私聊" onClick={() => setCreating(true)}><Icon name="plus" size={15} /></button>
    </div>
    {list.error && <p role="alert">私聊读取失败，{list.error} <button type="button" className="button-link" onClick={list.refresh}>重新读取私聊</button></p>}
    {!list.chats && !list.error && <p role="status">正在读取私聊…</p>}
    {list.chats?.map(chat => {
      const draft = drafts.has(directPath(chat.id));
      const selected = chat.id === list.current;
      const description = [chat.bot_name, chat.project_name, chat.read_only && "只读", chat.unread && `${chat.unread} 条未读`, draft && "聊天草稿"].filter(Boolean).join("，");
      return <div key={chat.id} className="tree-scope-row" data-selected={selected} data-unread={chat.unread > 0 || undefined}>
        <button className="tree-channel" type="button" aria-label={`${chat.branch ? "分支" : "私聊"} ${chat.title}`} aria-description={description}
          data-branch={!!chat.branch || undefined} aria-current={selected ? "page" : undefined} onClick={() => list.open(chat.id)}>
          <BotPortrait bot={{ id: chat.bot_id, avatar: chat.bot_avatar }} size={20} />
          <span>{chat.title}</span>
          {chat.branch && <small>分支</small>}
          {chat.read_only && <small>只读</small>}
          {draft && <small className="channel-draft">草稿</small>}
          {chat.unread > 0 && <small className="inbox-unread">未读 {chat.unread}</small>}
        </button>
      </div>;
    })}
    {creating && <NewDirectChat list={list} projects={projects} close={() => setCreating(false)} />}
  </section>;
}

export function DirectHeader({ chat }: { chat?: DirectChat }) {
  if (!chat) return <h2>私聊</h2>;
  return <div className="direct-heading">
    <BotPortrait bot={{ id: chat.bot_id, avatar: chat.bot_avatar }} size={28} />
    <div>
      <h2>{chat.title}</h2>
      <small><span>{chat.bot_name} · {chat.project_name || "未关联项目"}</span>{chat.read_only && " · 只读"}</small>
    </div>
  </div>;
}

export function BranchOrigin({ chat, chats, blocked, onReturn }: {
  chat: DirectChat; chats?: DirectChat[]; blocked: boolean; onReturn: (source: BranchSource, message: Message) => void;
}) {
  const request = useRef<AbortController | null>(null);
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState("");
  const branch = chat.branch;
  const source = branch?.source;
  const model = branch?.model;
  const readOnly = blocked || chat.read_only;
  useLayoutEffect(() => {
    setBusy(false);
    setFailure("");
    return () => { request.current?.abort(); request.current = null; };
  }, [chat.id, chat.project_id, readOnly, source?.message_id, source?.direct_chat_id, source?.channel_id, source?.subarea_id]);

  async function locate() {
    if (request.current || readOnly) return;
    const parent = chats?.find(item => item.id === source?.direct_chat_id);
    if (!validBranchSource(source) || (source.direct_chat_id
      ? !parent || parent.id === chat.id || parent.read_only || parent.project_id !== chat.project_id
      : source.project_id !== chat.project_id)) {
      setFailure("原消息已不可用。");
      return;
    }
    const controller = new AbortController();
    request.current = controller;
    setBusy(true);
    try {
      const message = await readSourceMessage(source, chat.project_id, controller.signal);
      if (!controller.signal.aborted) onReturn(source, message);
    } catch (error) {
      if (!controller.signal.aborted) setFailure("无法返回原消息，" + errorText(error));
    } finally {
      if (!controller.signal.aborted) {
        request.current = null;
        setBusy(false);
      }
    }
  }

  if (!branch) return null;
  return <section className="branch-origin" aria-label="分支来源">
    <span>来自「{branch.source_title}」 · 继承 {branch.message_count} 条
      {model && " · " + [model.provider_id, model.model, model.thinking_level && (levels.get(model.thinking_level) ?? model.thinking_level)].filter(Boolean).join(" · ")}
    </span>
    {!readOnly && <button type="button" className="button-link" disabled={busy} onClick={locate}>
      {busy ? "正在定位…" : failure ? "重新定位" : "返回原消息"}
    </button>}
    {failure && !readOnly && <span role="alert">{failure}</span>}
  </section>;
}

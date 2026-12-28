import { useId, useLayoutEffect, useReducer, useRef, useState, type FormEvent } from "react";
import { createPortal } from "react-dom";
import { api, ApiError, errorText, pendingWrites, request } from "../../api/client";
import { branchesPath, branchPin, directChatsPath, directPath, validBranchSource, validBranchWorktree, validId } from "../../api/directChats";
import { sameModel } from "../../api/executorSwitch";
import { useCatalog, useQuery } from "../../api/queries";
import type { Bot, BotModel, BranchInput, BranchSource, DirectChat, DirectChatInput, Message, Project, ProviderStatus } from "../../api/types";
import { Icon } from "../../Icon";
import { DialogSurface, useDialogEntry } from "../../ui/Dialog";
import { Select } from "../../ui/Select";
import { Input } from "../../ui/Input";
import { AlertBanner } from "../../ui/Alert";
import { BotChoices, BotPortrait } from "../members/Bots";
import { AgentDirectory, levels, ModelFields } from "../members/ModelFields";
import { Button } from "../../ui/Button";
import { readSourceMessage } from "../chat/history";
import { BranchBase, BranchWorktreeField, useBranchWorktree, worktreeUnavailable } from "./BranchWorktree";
import "./direct-chats.css";

export type DirectList = {
  chats?: DirectChat[];
  current?: string;
  error?: string;
  botRevision: number;
  projects?: Project[];
  projectRevision: number;
  providerRevision: number;
  refreshProjects: () => void;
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

export function NewDirectChat({ list, projects, branch, close, returnFocus }: {
  list: DirectList; projects?: Project[]; branch?: { source: BranchSource; title: string; chat?: DirectChat };
  close: () => void; returnFocus?: () => void;
}) {
  const dialog = useRef<HTMLDialogElement>(null);
  const heading = useRef<HTMLHeadingElement>(null);
  const botError = useId();
  const [leaving, setLeaving] = useState<"cancel" | "navigate">();
  const [retry, refresh] = useReducer(value => value + 1, 0);
  const revision = list.botRevision + retry;
  const bots = useCatalog<Bot>(api + "/bots", revision);
  const providerRevision = list.providerRevision + retry;
  const providers = useQuery<ProviderStatus[]>(api + "/providers", providerRevision);
  const providerLoading = !("revision" in providers) || providers.revision !== providerRevision;
  const [botId, setBotId] = useState(branch?.chat?.bot_id ?? "");
  const [model, setModel] = useState<BotModel>();
  const bot = bots.data?.find(item => item.id === botId);
  const [title, setTitle] = useState("");
  const [projectId, setProjectId] = useState("");
  const [failure, setFailure] = useState("");
  const [busy, setBusy] = useState(false);
  const [pendingKey, setPendingKey] = useState<string>();
  const pending = pendingKey !== undefined;
  const locked = busy || pending;
  const choices = projects?.filter(project => !project.archived_at);
  const suggestion = branch ? Array.from(branch.title).slice(0, 117).join("") + "的分支" : bot ? defaultTitle(bot, list.chats ?? []) : "";
  const loading = bots.revision !== revision;
  const sourceProject = branch?.source.project_id ?? branch?.chat?.project_id;
  const project = list.projects?.find(item => item.id === sourceProject);
  const agent = providers.data?.find(item => item.id === (model ?? bot)?.provider_id);
  const unavailable = !sourceProject ? "原会话未关联项目，无法创建代码工作树。" :
    !list.projects ? "暂时无法核对原项目。" :
    !project || !validId(project.id) || !project.node_id || project.archived_at || branch?.chat?.read_only ?
      "原项目已不可用，无法创建代码工作树。" :
    loading || providerLoading ? "正在核对 Agent 能力…" :
    providers.error ? "Agent 能力读取失败。" : worktreeUnavailable(agent);
  const worktree = useBranchWorktree(project, unavailable, list.projectRevision + providerRevision + revision);
  const blocked = busy || loading || !!bots.error || !!branch?.chat?.read_only || worktree.enabled && !worktree.base;
  const recovery = pending && !busy && (!bot || blocked)
    ? <p role="alert">分支创建结果待确认。请关闭窗口，到「写入待确认」核对原请求。</p> : null;
  const name = branch ? "分支" : "私聊";
  const description = branch && <p className="branch-description">
    复制「{branch.title}」中截至此处的历史，包含这条消息。创建时不会重发，附件只保留名称。
  </p>;

  useLayoutEffect(() => {
    dialog.current?.querySelector<HTMLInputElement>("input")?.focus();
  }, []);

  function dismiss() {
    setLeaving("cancel");
  }

  async function create(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!dialog.current?.open || !bot || blocked) return;
    if (projectId && !choices?.some(project => project.id === projectId)) return setFailure("关联的项目已不可用，请重新选择。");
    if (Array.from(title.trim()).length > 120) return setFailure(name + "名称最多 120 个字。");
    const common = { bot_id: bot.id, title: title.trim() || suggestion };
    const body: DirectChatInput | BranchInput = branch
      ? { ...common, source: branch.source, model: model && !sameModel(model, bot) ? model : undefined,
        worktree: worktree.base && branchPin(worktree.base) }
      : { ...common, project_id: projectId || undefined };
    const branchProject = branch?.chat ? branch.chat.project_id ?? "" : undefined;
    const original = worktree.enabled ? pendingWrites().find(write => write.path === branchesPath && write.method === "POST" &&
      JSON.stringify(write.body) === JSON.stringify(body)) : undefined;
    if ((pending && original?.key !== pendingKey) || (original && original.branchProject !== branchProject)) {
      return setFailure("原请求已变化或已处理，请到「写入待确认」核对。");
    }
    const key = worktree.enabled ? original?.key ?? crypto.randomUUID() : undefined;
    setFailure("");
    setBusy(true);
    try {
      const created = await request<DirectChat>(branch ? branchesPath : directChatsPath, {
        method: "POST", body, branchProject, key,
      });
      list.refresh();
      if (!dialog.current?.open) return;
      setLeaving("navigate");
      list.open(created.id);
    } catch (error) {
      if (branch && error instanceof ApiError && [403, 404, 409, 412].includes(error.status)) list.refresh();
      if (key && !pending) {
        if (original || error instanceof ApiError && (!error.status || error.status >= 500)) setPendingKey(key);
        else worktree.expire();
      }
      setTitle(common.title);
      setFailure(errorText(error));
      setBusy(false);
    }
  }

  return createPortal(<DialogSurface ref={dialog} className="ui-dialog tree-modal direct-modal" aria-label={"新建" + name}
    open={!leaving} busy={busy} onDismiss={dismiss} onClose={leaving === "navigate" ? undefined : returnFocus} onExitComplete={close}>
    <header className="ui-dialog-header">
      <h2 ref={heading} tabIndex={-1}>新建{name}</h2>
      <Button type="button" variant="icon" disabled={busy} aria-label={"关闭新建" + name} onClick={dismiss}><Icon name="close" size={16} /></Button>
    </header>
    {!bot ? <div className="ui-dialog-body">
      {description}
      {recovery ?? <BotChoices items={bots.data} providers={providers.data ?? []} loading={loading} error={bots.error}
        retry={refresh} onChoose={item => { worktree.expire(); setBotId(item.id); setModel(undefined); setFailure(""); }} />}
      {!recovery && !loading && !bots.error && !bots.data?.length && <Button type="button" variant="secondary"
        onClick={() => { setLeaving("navigate"); list.manageBots(); }}>打开 Bot 管理</Button>}
    </div> : <form className="tree-modal-form" onSubmit={create}>
      <div className="ui-dialog-body ws-form">
        {description}
        <div className="direct-choice">
          <BotPortrait bot={bot} />
          <strong>{bot.name}</strong>
          <Button type="button" variant="link" onClick={() => setBotId("")} disabled={locked}>更换 Bot</Button>
        </div>
        <Input label={<span className="ws-field-label">{name}名称</span>}
          autoFocus value={title} disabled={locked} placeholder={suggestion} onValueChange={setTitle} />
        {branch && <BranchWorktreeField state={worktree} disabled={locked} onChange={() => setFailure("")}
          reload={sourceProject && !list.projects ? list.refreshProjects : providers.error ? refresh : undefined} />}
        {branch ? <fieldset className="ws-field branch-model" disabled={locked}>
          <legend>Agent、模型和推理级别</legend>
          <AgentDirectory value={{ loading: providerLoading, error: providers.error, retry: refresh }}>
            <ModelFields key={bot.updated_at} providers={providers.data ?? []} initial={model ?? bot} withAccount={false}
              onApply={({ agent, model, level }) => {
                worktree.expire();
                setFailure("");
                setModel({ provider_id: agent, model: model || undefined, thinking_level: level || undefined });
              }} />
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
        {bots.error && <AlertBanner size="sm" variant="danger" title={<span id={botError}>Bot 读取失败，{bots.error}</span>}
          action={{ label: "重新读取", describedBy: botError, onClick: () => {
            heading.current?.focus({ preventScroll: true });
            refresh();
          } }} />}
        {recovery ?? (failure && <p role="alert">{failure}</p>)}
      </div>
      <footer className="ui-dialog-footer">
        <Button type="submit" variant="primary" disabled={blocked}>
          {busy ? "正在创建…" : pending ? "重试原请求" : branch ? "创建分支" : "开始私聊"}
        </Button>
      </footer>
    </form>}
  </DialogSurface>, document.body);
}

export function DirectChats({ list, projects, drafts }: { list: DirectList; projects?: Project[]; drafts: Set<string> }) {
  const region = useRef<HTMLElement>(null);
  const listError = useId();
  const [trigger, setTrigger, key] = useDialogEntry<HTMLButtonElement>();
  return <section ref={region} tabIndex={-1} className="direct-list" aria-label="私聊">
    <div className="tree-section-label">
      <span>私聊</span>
      <Button type="button" variant="icon" aria-label="新建私聊" onClick={event => setTrigger(event.currentTarget)}><Icon name="plus" size={15} /></Button>
    </div>
    {list.error && <AlertBanner size="sm" variant="danger" title={<span id={listError}>私聊读取失败，{list.error}</span>}
      action={{ label: "重新读取私聊", describedBy: listError, onClick: () => {
        region.current?.focus({ preventScroll: true });
        list.refresh();
      } }} />}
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
    {trigger && <NewDirectChat key={key} list={list} projects={projects}
      returnFocus={() => trigger.focus({ preventScroll: true })} close={() => setTrigger(undefined)} />}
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
  const [expanded, setExpanded] = useState(false);
  const branch = chat.branch;
  const base = validBranchWorktree(branch?.worktree) ? branch.worktree : undefined;
  const source = branch?.source;
  const model = branch?.model;
  const readOnly = blocked || chat.read_only;
  useLayoutEffect(() => {
    setBusy(false);
    setFailure("");
    setExpanded(false);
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
    {!readOnly && <div className="branch-actions">
      {base && <Button type="button" variant="link" aria-expanded={expanded}
        onClick={() => setExpanded(!expanded)}>代码基准</Button>}
      <Button type="button" variant="link" disabled={busy} onClick={locate}>
        {busy ? "正在定位…" : failure ? "重新定位" : "返回原消息"}
      </Button>
    </div>}
    {base && (expanded || chat.read_only) && <BranchBase base={base} />}
    {failure && !readOnly && <span role="alert">{failure}</span>}
  </section>;
}

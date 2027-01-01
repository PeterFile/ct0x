import { t } from "../../i18n/workspace";
import { useId, useLayoutEffect, useReducer, useRef, useState, type FormEvent } from "react";
import { createPortal } from "react-dom";
import { api, ApiError, errorText, pendingWrites, request } from "../../api/client";
import { branchesPath, branchPin, directChatsPath, validBranchSource, validBranchWorktree, validId } from "../../api/directChats";
import { sameModel } from "../../api/executorSwitch";
import { useCatalog, useQuery } from "../../api/queries";
import type { Bot, BotModel, BranchInput, BranchSource, DirectChat, DirectChatInput, Message, Project, ProviderStatus } from "../../api/types";
import { Icon } from "../../Icon";
import { DialogSurface } from "../../ui/Dialog";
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
  groupRevision?: number;
  openGroup?: (project: string, channel: string) => void;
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
  const choices = projects?.filter(project => !project.archived_at && !project.unassigned);
  const suggestion = branch ? Array.from(branch.title).slice(0, 117).join("") + "的分支" : bot ? defaultTitle(bot, list.chats ?? []) : "";
  const loading = bots.revision !== revision;
  const sourceProject = branch?.source.project_id ?? branch?.chat?.project_id;
  const project = list.projects?.find(item => item.id === sourceProject);
  const agent = providers.data?.find(item => item.id === (model ?? bot)?.provider_id);
  const unavailable = !sourceProject ? t("原会话未关联项目，无法创建代码工作树。") :
    !list.projects ? t("暂时无法核对原项目。") :
    !project || !validId(project.id) || !project.node_id || project.archived_at || branch?.chat?.read_only ?
      t("原项目已不可用，无法创建代码工作树。") :
    loading || providerLoading ? t("正在核对 Agent 能力…") :
    providers.error ? t("Agent 能力读取失败。") : worktreeUnavailable(agent);
  const worktree = useBranchWorktree(project, unavailable, list.projectRevision + providerRevision + revision);
  const blocked = busy || loading || !!bots.error || !!branch?.chat?.read_only || worktree.enabled && !worktree.base;
  const recovery = pending && !busy && (!bot || blocked)
    ? <p role="alert">{t("分支创建结果待确认。请关闭窗口，到「写入待确认」核对原请求。")}</p> : null;
  const headingText = branch ? t("新建分支") : t("新建私聊");
  const description = branch && <p className="branch-description">
    {t("复制「{0}」中截至此处的历史，包含这条消息。创建时不会重发，附件只保留名称。", branch.title)}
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
    if (projectId && !choices?.some(project => project.id === projectId)) return setFailure(t("关联的项目已不可用，请重新选择。"));
    if (Array.from(title.trim()).length > 120) return setFailure(branch ? t("分支名称最多 120 个字。") : t("私聊名称最多 120 个字。"));
    const common = { bot_id: bot.id, title: title.trim() || suggestion };
    const body: DirectChatInput | BranchInput = branch
      ? { ...common, source: branch.source, model: model && !sameModel(model, bot) ? model : undefined,
        worktree: worktree.base && branchPin(worktree.base) }
      : { ...common, project_id: projectId || undefined };
    const branchProject = branch?.chat ? branch.chat.project_id ?? "" : undefined;
    const original = worktree.enabled ? pendingWrites().find(write => write.path === branchesPath && write.method === "POST" &&
      JSON.stringify(write.body) === JSON.stringify(body)) : undefined;
    if ((pending && original?.key !== pendingKey) || (original && original.branchProject !== branchProject)) {
      return setFailure(t("原请求已变化或已处理，请到「写入待确认」核对。"));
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

  return createPortal(<DialogSurface ref={dialog} className="ui-dialog tree-modal direct-modal" aria-label={headingText}
    open={!leaving} busy={busy} onDismiss={dismiss} onClose={leaving === "navigate" ? undefined : returnFocus} onExitComplete={close}>
    <header className="ui-dialog-header">
      <h2 ref={heading} tabIndex={-1}>{headingText}</h2>
      <Button type="button" variant="icon" disabled={busy} aria-label={branch ? t("关闭新建分支") : t("关闭新建私聊")} onClick={dismiss}><Icon name="close" size={16} /></Button>
    </header>
    {!bot ? <div className="ui-dialog-body">
      {description}
      {recovery ?? <BotChoices items={bots.data} providers={providers.data ?? []} loading={loading} error={bots.error}
        retry={refresh} onChoose={item => { worktree.expire(); setBotId(item.id); setModel(undefined); setFailure(""); }} />}
      {!recovery && !loading && !bots.error && !bots.data?.length && <Button type="button" variant="secondary"
        onClick={() => { setLeaving("navigate"); list.manageBots(); }}>{t("新建 Bot")}</Button>}
    </div> : <form className="tree-modal-form" onSubmit={create}>
      <div className="ui-dialog-body ws-form">
        {description}
        <div className="direct-choice">
          <BotPortrait bot={bot} />
          <strong>{bot.name}</strong>
          <Button type="button" variant="link" onClick={() => setBotId("")} disabled={locked}>{t("更换 Bot")}</Button>
        </div>
        <Input label={<span className="ws-field-label">{branch ? t("分支名称") : t("私聊名称")}</span>}
          autoFocus value={title} disabled={locked} placeholder={suggestion} onValueChange={setTitle} />
        {branch && <BranchWorktreeField state={worktree} disabled={locked} onChange={() => setFailure("")}
          reload={sourceProject && !list.projects ? list.refreshProjects : providers.error ? refresh : undefined} />}
        {branch ? <fieldset className="ws-field branch-model" disabled={locked}>
          <legend>{t("Agent、模型和推理级别")}</legend>
          <AgentDirectory value={{ loading: providerLoading, error: providers.error, retry: refresh }}>
            <ModelFields key={bot.updated_at} providers={providers.data ?? []} initial={model ?? bot} withAccount={false}
              onApply={({ agent, model, level }) => {
                worktree.expire();
                setFailure("");
                setModel({ provider_id: agent, model: model || undefined, thinking_level: level || undefined });
              }} />
          </AgentDirectory>
          <small>{t("更改只对本分支生效，不会修改 Bot 的默认设置。")}</small>
        </fieldset> : <label><span className="ws-field-label">{t("关联项目")}</span>
          <Select value={projectId} disabled={busy} onChange={event => setProjectId(event.target.value)}>
            <option value="">{t("不关联项目")}</option>
            {projectId && !choices?.some(project => project.id === projectId) && <option value={projectId} disabled>{t("项目已不可用")}</option>}
            {choices?.map(project => <option key={project.id} value={project.id}>{project.name}</option>)}
          </Select>
        </label>}
        {projectId && <small>{t("可使用该项目的记忆，关联不会授予项目写入权限。永久删除项目后，私聊仅保留只读历史，不能再发送消息、使用项目记忆或打开文件。")}</small>}
        {bots.error && <AlertBanner size="sm" variant="danger" title={<span id={botError}>{t("Bot 读取失败，{0}", bots.error)}</span>}
          action={{ label: t("重新读取"), describedBy: botError, onClick: () => {
            heading.current?.focus({ preventScroll: true });
            refresh();
          } }} />}
        {recovery ?? (failure && <p role="alert">{failure}</p>)}
      </div>
      <footer className="ui-dialog-footer">
        <Button type="submit" variant="primary" disabled={blocked}>
          {busy ? t("正在创建…") : pending ? t("重试原请求") : branch ? t("创建分支") : t("开始私聊")}
        </Button>
      </footer>
    </form>}
  </DialogSurface>, document.body);
}

export function DirectHeader({ chat }: { chat?: DirectChat }) {
  if (!chat) return <div className="direct-heading"><h2>{t("私聊")}</h2></div>;
  const details = `${chat.bot_name} · ${chat.project_name || t("未关联项目")}${chat.read_only || chat.handoff ? t(" · 只读") : ""}`;
  return <div className="direct-heading" title={chat.title === chat.bot_name ? details : `${chat.title} · ${details}`}>
    <BotPortrait bot={{ id: chat.bot_id, avatar: chat.bot_avatar }} size={38} />
    <h2 aria-label={chat.title} aria-description={details}>{chat.bot_name}</h2>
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
      setFailure(t("原消息已不可用。"));
      return;
    }
    const controller = new AbortController();
    request.current = controller;
    setBusy(true);
    try {
      const message = await readSourceMessage(source, chat.project_id, controller.signal);
      if (!controller.signal.aborted) onReturn(source, message);
    } catch (error) {
      if (!controller.signal.aborted) setFailure(t("无法返回原消息，{0}", errorText(error)));
    } finally {
      if (!controller.signal.aborted) {
        request.current = null;
        setBusy(false);
      }
    }
  }

  if (!branch) return null;
  return <section className="branch-origin" aria-label={t("分支来源")}>
    <span>{t("来自「{0}」 · 继承 {1} 条", branch.source_title, branch.message_count)}
      {model && " · " + [model.provider_id, model.model, model.thinking_level && (levels.get(model.thinking_level) ?? model.thinking_level)].filter(Boolean).join(" · ")}
    </span>
    {!readOnly && <div className="branch-actions">
      {base && <Button type="button" variant="link" aria-expanded={expanded}
        onClick={() => setExpanded(!expanded)}>{t("代码基准")}</Button>}
      <Button type="button" variant="link" disabled={busy} onClick={locate}>
        {busy ? t("正在定位…") : failure ? t("重新定位") : t("返回原消息")}
      </Button>
    </div>}
    {base && (expanded || chat.read_only) && <BranchBase base={base} />}
    {failure && !readOnly && <span role="alert">{failure}</span>}
  </section>;
}

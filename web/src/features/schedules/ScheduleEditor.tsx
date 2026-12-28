import { useEffect, useId, useMemo, useRef, useState } from "react";
import { ApiError, errorText, request } from "../../api/client";
import { confirmedSchedule, schedulesPath, type Schedule, type ScheduleInput, type ScheduleTarget } from "../../api/schedules";
import type { InspectionGrant } from "../../api/suggestions";
import type { Bot, DirectChat, Project } from "../../api/types";
import { useSettingsExit } from "../../shell/settingsExit";
import { AlertBanner } from "../../ui/Alert";
import { Button } from "../../ui/Button";
import { Input } from "../../ui/Input";
import { PageHeader } from "../../ui/PageHeader";
import { Select } from "../../ui/Select";
import { Textarea } from "../../ui/Textarea";
import { channelTargets, useChannelTarget } from "./ChannelTargets";
import { useInspectionTarget } from "./InspectionTarget";
import { buildRule, initialRule, RuleFields } from "./RuleFields";

export type ScheduleChoices = {
  bots?: Bot[];
  chats?: DirectChat[];
  projects?: Project[];
  botError?: string;
  chatError?: string;
  projectError?: string;
  refresh: () => void;
};

const targets = [
  { value: "new_direct_chat", label: "每次新开私聊" },
  { value: "direct_chat", label: "发送到已有私聊" },
  ...channelTargets,
  { value: "memory", label: "整理记忆" },
  { value: "inspection", label: "只读巡检" },
] as const;

export function ScheduleEditor({ choices, initialInspection, close, created }: {
  initialInspection?: InspectionGrant;
  choices: ScheduleChoices; close: () => void; created: (plan: Schedule) => void;
}) {
  const [title, setTitle] = useState("");
  const [kind, setKind] = useState<ScheduleTarget["kind"]>(initialInspection ? "inspection" : "new_direct_chat");
  const inspection = useInspectionTarget(kind === "inspection", choices, initialInspection);
  const [botId, setBotId] = useState("");
  const [chatId, setChatId] = useState("");
  const [projectId, setProjectId] = useState("");
  const [messages, setMessages] = useState<Record<string, string>>({});
  const content = messages[kind] ?? "";
  const channel = useChannelTarget(channelTargets.find(item => item.value === kind)?.value, choices);
  const [authorized, authorize] = useState(false);
  const [draft, setDraft] = useState(initialRule);
  const rule = useMemo(() => buildRule(draft), [draft]);
  const [error, setError] = useState("");
  const [pending, setPending] = useState<{ key: string; body: ScheduleInput }>();
  const [busy, setBusy] = useState(false);
  const [discard, setDiscard] = useState<() => void>();
  const editor = useRef<HTMLElement>(null);
  const readError = useId();
  const titleInput = useRef<HTMLInputElement>(null);
  const continueButton = useRef<HTMLButtonElement>(null);
  const sending = useRef(false);
  const locked = busy || !!pending || !!discard;
  const dirty = !!(title || botId || chatId || projectId || Object.values(messages).some(Boolean) ||
    channel.dirty || inspection.dirty || draft !== initialRule || authorized || pending);
  const { bots, chats, projects } = choices;
  const bot = bots?.find(item => item.id === botId);
  const chatChoices = chats?.filter(item => item.bot_id === botId && !item.read_only);
  const chat = chatChoices?.find(item => item.id === chatId);
  const projectChoices = projects?.filter(item => !item.archived_at && !item.unassigned);
  const unavailable = choices.botError || (kind === "direct_chat" ? choices.chatError : kind === "new_direct_chat" && choices.projectError);
  const loading = !bots || (kind === "direct_chat" ? !chats : kind === "new_direct_chat" && !projects);
  let target: ScheduleTarget | undefined = channel.target ?? inspection.target;
  if (bot && !loading && !unavailable) {
    if (kind === "memory" && authorized) target = { kind, bot_id: bot.id, allow_duplicate_removal: true };
    if (kind === "direct_chat" && chat && content.trim()) target = { kind, bot_id: bot.id, direct_chat_id: chat.id, content: content.trim() };
    if (kind === "new_direct_chat" && content.trim() && (!projectId || projectChoices?.some(item => item.id === projectId))) {
      target = { kind, bot_id: bot.id, project_id: projectId || undefined, content: content.trim() };
    }
  }
  const valid = target && !!title.trim() && Array.from(title.trim()).length <= 120 && typeof rule !== "string";

  useEffect(() => {
    (discard ? continueButton : titleInput).current?.focus();
  }, [discard]);

  useEffect(() => {
    if (!dirty) return;
    const warn = (event: BeforeUnloadEvent) => event.preventDefault();
    window.addEventListener("beforeunload", warn);
    return () => window.removeEventListener("beforeunload", warn);
  }, [dirty]);

  function leave(action: () => void) {
    if (sending.current) return;
    if (discard) setDiscard(undefined);
    else if (dirty) setDiscard(() => action);
    else action();
  }
  useSettingsExit(leave);

  async function submit() {
    if (sending.current || discard) return;
    let write = pending;
    if (!write) {
      if (!valid || !target) return;
      const current = buildRule(draft);
      if (typeof current === "string") return setError(current);
      write = { key: crypto.randomUUID(), body: { title: title.trim(), target, rule: current } };
    }
    sending.current = true;
    setBusy(true);
    setError("");
    try {
      const saved = await request<Schedule>(schedulesPath, { method: "POST", ...write });
      if (!confirmedSchedule(write.body, saved)) {
        throw new ApiError(0, { code: "unavailable", message: "回执与计划不符。" });
      }
      created(saved);
    } catch (reason) {
      const unknown = !(reason instanceof ApiError && reason.status >= 400 && reason.status < 500);
      setPending(unknown ? write : undefined);
      setError(errorText(reason) + (unknown ? " 原请求仅在本次编辑期间保留，请用原请求核对。" : ""));
    } finally {
      setBusy(false);
      sending.current = false;
    }
  }

  return <section ref={editor} tabIndex={-1} aria-label="新建计划" className="schedule-editor ws-stack" onKeyDown={event => {
    if (event.key !== "Escape" || event.defaultPrevented || event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229) return;
    event.preventDefault();
    leave(close);
  }}>
    <PageHeader rowClassName="page-heading" title={<h2>新建计划</h2>}
      actions={<Button variant="ghost" size="sm" disabled={busy || !!discard} onClick={() => leave(close)}>返回计划列表</Button>} />
    {discard && <div className="template-exit">
      <p role="alert">{pending ? "创建结果尚未确认。离开后原请求将丢失，请先核对计划列表，避免重复创建。" : "离开会放弃未保存的计划。"}</p>
      <div className="button-row">
        <Button ref={continueButton} variant="secondary" onClick={() => setDiscard(undefined)}>继续编辑</Button>
        <Button variant="destructive" onClick={discard}>放弃草稿</Button>
      </div>
    </div>}
    <fieldset className="ws-stack" disabled={locked} onChange={() => setError("")}>
      <Input label="计划名称" ref={titleInput} value={title} onValueChange={setTitle}
        error={Array.from(title.trim()).length > 120 && "计划名称请控制在 120 字以内。"} />
      <div className="schedule-fields">
        <label>执行内容<Select value={kind} options={targets} onChange={event => {
          const next = targets.find(item => item.value === event.target.value);
          if (next) setKind(next.value);
          authorize(false);
        }} /></label>
        {channel.projectField ?? inspection.projectField ?? <label>执行 Bot<Select value={botId} onChange={event => {
          setBotId(event.target.value);
          setChatId("");
          authorize(false);
        }}>
          <option value="">选择 Bot</option>
          {botId && !bot && <option value={botId} disabled>原 Bot 暂不可用</option>}
          {bots?.map(item => <option key={item.id} value={item.id}>{item.name} · {item.role}</option>)}
        </Select></label>}
      </div>
      {channel.fields ?? inspection.fields ?? <>
        {unavailable ? <AlertBanner size="sm" variant="danger" title={<span id={readError}>执行目标读取失败，{unavailable}</span>}
          action={{ label: "重新读取", describedBy: readError, onClick: () => {
            editor.current?.focus({ preventScroll: true });
            choices.refresh();
          } }} /> :
          loading ? <p role="status">正在读取执行目标…</p> :
          !bots?.length ? <p role="status">暂无 Bot，请先到「Bot 管理」新建。</p> : null}
        {kind === "direct_chat" && <>
          <label>已有私聊<Select value={chatId} disabled={!bot} onChange={event => setChatId(event.target.value)}>
            <option value="">选择私聊</option>
            {chatId && !chat && <option value={chatId} disabled>原私聊暂不可用</option>}
            {chatChoices?.map(item => <option key={item.id} value={item.id}>
              {item.title}{item.project_name && " · " + item.project_name}
            </option>)}
          </Select></label>
          {bot && !loading && !unavailable && !chatChoices?.length && <p role="status">该 Bot 暂无可写入的私聊，可选择每次新开私聊。</p>}
        </>}
        {kind === "new_direct_chat" && <label>关联项目<Select value={projectId} onChange={event => setProjectId(event.target.value)}>
          <option value="">不关联项目</option>
          {projectId && !projectChoices?.some(item => item.id === projectId) && <option value={projectId} disabled>原项目暂不可用</option>}
          {projectChoices?.map(item => <option key={item.id} value={item.id}>{item.name}</option>)}
        </Select></label>}
        {kind === "memory" ? <div className="schedule-consent">
          <label><input type="checkbox" checked={authorized} disabled={!bot} onChange={event => authorize(event.target.checked)} />
            授权此计划仅自动移出{bot ? "「" + bot.name + "」" : "所选 Bot "}完全重复的记忆</label>
          <p>过期或冲突的记忆仍由你处理。可在「管理记忆」撤销上次操作。</p>
        </div> :
          <Textarea label="私聊消息" value={content} onValueChange={text => setMessages({ ...messages, [kind]: text })} minRows={3}
            hint="执行时会把消息发送给所选 Bot，可能产生模型费用。请勿填写密钥。" />}
      </>}
      <RuleFields draft={draft} change={setDraft} rule={rule} />
    </fieldset>
    {error && <p role="alert">{error}</p>}
    <div className="button-row schedule-save">
      <Button variant="primary" disabled={busy || !!discard || (!valid && !pending)} onClick={() => void submit()}>
        {busy ? "正在创建…" : pending ? "重试原请求" : "创建计划"}
      </Button>
    </div>
  </section>;
}

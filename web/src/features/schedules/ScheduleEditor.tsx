import { t } from "../../i18n/schedules";
import { useLocale } from "../../i18n";
import { useEffect, useId, useMemo, useRef, useState } from "react";
import { ApiError, errorText, request } from "../../api/client";
import { confirmedSchedule, schedulesPath, type Schedule, type ScheduleInput, type ScheduleTarget } from "../../api/schedules";
import type { InspectionGrant } from "../../api/suggestions";
import type { Bot, DirectChat, Project } from "../../api/types";
import { Icon } from "../../Icon";
import { useSettingsExit } from "../../shell/settingsExit";
import { AlertBanner } from "../../ui/Alert";
import { Button } from "../../ui/Button";
import { Input } from "../../ui/Input";
import { Select, type SelectOption } from "../../ui/Select";
import { Switch } from "../../ui/Switch";
import { Textarea } from "../../ui/Textarea";
import { channelTargets, useChannelTarget } from "./ChannelTargets";
import { useInspectionTarget } from "./InspectionTarget";
import { buildRule, initialRule, LabelTip, RuleFields } from "./RuleFields";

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
  const directMessageTip = t("执行时会把消息发送给所选 Bot，可能产生模型费用。请勿填写密钥。");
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
  const locale = useLocale();
  const rule = useMemo(() => buildRule(draft), [draft, locale]);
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
  const chatChoices = chats?.filter(item => item.bot_id === botId && !item.read_only && !item.handoff);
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
        throw new ApiError(0, { code: "unavailable", message: t("回执与计划不符。") });
      }
      created(saved);
    } catch (reason) {
      const unknown = !(reason instanceof ApiError && reason.status >= 400 && reason.status < 500);
      setPending(unknown ? write : undefined);
      setError(errorText(reason) + (unknown ? t(" 尚未收到服务器确认，可重新核对本次提交结果。") : ""));
    } finally {
      setBusy(false);
      sending.current = false;
    }
  }

  const botOptions: SelectOption[] = [
    { value: "", label: t("选择 Bot") },
    ...(botId && !bot ? [{ value: botId, label: t("原 Bot 暂不可用"), disabled: true }] : []),
    ...(bots?.map(item => ({ value: item.id, label: item.name, description: item.role })) ?? []),
  ];

  const chatOptions: SelectOption[] = [
    { value: "", label: t("选择私聊") },
    ...(chatId && !chat ? [{ value: chatId, label: t("原私聊暂不可用"), disabled: true }] : []),
    ...(chatChoices?.map(item => ({ value: item.id, label: item.title, description: item.project_name })) ?? []),
  ];

  const projectOptions: SelectOption[] = [
    { value: "", label: t("不关联项目") },
    ...(projectId && !projectChoices?.some(item => item.id === projectId) ? [{ value: projectId, label: t("原项目暂不可用"), disabled: true }] : []),
    ...(projectChoices?.map(item => ({ value: item.id, label: item.name })) ?? []),
  ];

  return <section ref={editor} tabIndex={-1} aria-label={t("新建计划")} className="schedule-editor ws-stack" onKeyDown={event => {
    if (event.key !== "Escape" || event.defaultPrevented || event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229) return;
    event.preventDefault();
    leave(close);
  }}>
    <div className="schedule-editor-bar">
      <Button type="button" variant="ghost" size="sm" className="ops-return" disabled={busy || !!discard} onClick={() => leave(close)}>
        <Icon name="back" size={14} />{t("返回计划")}
      </Button>
      <h2>{t("新建计划")}</h2>
    </div>
    {discard && <AlertBanner size="sm" variant="warning" className="schedule-exit"
      title={pending ? t("创建结果尚未确认") : t("离开会放弃未保存的计划")}>
      <p>{pending ? t("离开后将无法继续核对本次提交，请先核对计划列表避免重复创建。") : t("当前填写的内容不会保留。")}</p>
      <div className="button-row">
        <Button ref={continueButton} size="sm" variant="secondary" onClick={() => setDiscard(undefined)}>{t("继续编辑")}</Button>
        <Button size="sm" variant="destructive" onClick={discard}>{t("放弃草稿")}</Button>
      </div>
    </AlertBanner>}
    <fieldset className="ws-stack" disabled={locked} onChange={() => setError("")}>
      <div className="schedule-fields">
        <Input size="sm" label={t("计划名称")} ref={titleInput} value={title} onValueChange={setTitle}
          error={Array.from(title.trim()).length > 120 && t("计划名称请控制在 120 字以内。")} />
        <label>{t("执行内容")}<Select value={kind} options={targets.map(({ value, label }) => ({ value, label: t(label) }))} onChange={event => {
          const next = targets.find(item => item.value === event.target.value);
          if (next) setKind(next.value);
          authorize(false);
        }} /></label>
      </div>
      {channel.fields ?? inspection.fields ?? <>
        <div className="schedule-fields">
          <label className={kind === "memory" ? "schedule-full" : ""}>{t("执行 Bot")}<Select value={botId} options={botOptions} onChange={event => {
            setBotId(event.target.value);
            setChatId("");
            authorize(false);
          }} /></label>
          {kind === "direct_chat" && <label>{t("已有私聊")}<Select value={chatId} disabled={!bot} options={chatOptions}
            onChange={event => setChatId(event.target.value)} /></label>}
          {kind === "new_direct_chat" && <label>{t("关联项目")}<Select value={projectId} options={projectOptions}
            onChange={event => setProjectId(event.target.value)} /></label>}
        </div>
        {unavailable ? <AlertBanner size="sm" variant="danger" title={<span id={readError}>{t("执行目标读取失败，{0}", unavailable)}</span>}
          action={{ label: t("重新读取"), describedBy: readError, onClick: () => {
            editor.current?.focus({ preventScroll: true });
            choices.refresh();
          } }} /> :
          loading ? <p role="status">{t("正在读取执行目标…")}</p> :
          !bots?.length ? <p role="status">{t("请先在侧栏的 Bot 页签新建。")}</p> :
          kind === "direct_chat" && bot && !chatChoices?.length ? <p role="status">{t("该 Bot 暂无可写入的私聊，可选择每次新开私聊。")}</p> : null}
        {kind === "memory" ? <div className="schedule-consent">
          <Switch size="sm" checked={authorized} disabled={!bot} onCheckedChange={authorize}
            label={t("授权此计划仅自动移出{0}完全重复的记忆", bot ? t("「{0}」", bot.name) : t("所选 Bot "))}
            description={t("过期或冲突的记忆仍由你处理。可在「管理记忆」撤销上次操作。")} />
        </div> :
          <Textarea label={<LabelTip label={t("私聊消息")} tip={directMessageTip} />} aria-description={directMessageTip}
            value={content} onValueChange={text => setMessages({ ...messages, [kind]: text })} minRows={2} />}
      </>}
      <RuleFields draft={draft} change={setDraft} rule={rule} />
    </fieldset>
    {error && <AlertBanner size="sm" variant="danger" title={error} />}
    <div className="button-row schedule-save">
      <Button variant="primary" size="sm" disabled={busy || !!discard || (!valid && !pending)} onClick={() => void submit()}>
        {busy ? t("正在创建…") : pending ? t("重新核对提交") : t("创建计划")}
      </Button>
    </div>
  </section>;
}

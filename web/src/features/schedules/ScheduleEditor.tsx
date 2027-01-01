import { t } from "../../i18n/schedules";
import { useLocale } from "../../i18n";
import { useEffect, useId, useMemo, useRef, useState } from "react";
import { ApiError, errorText, request } from "../../api/client";
import {
  confirmedSchedule, confirmedScheduleEdit, schedulePath, schedulesPath,
  type Schedule, type ScheduleEdit, type ScheduleInput, type ScheduleTarget,
} from "../../api/schedules";
import type { InspectionGrant } from "../../api/suggestions";
import type { Bot, DirectChat, Project } from "../../api/types";
import { Icon } from "../../Icon";
import { useSettingsExit } from "../../shell/settingsExit";
import { Disclosure } from "../../ui/Accordion";
import { AlertBanner } from "../../ui/Alert";
import { Button } from "../../ui/Button";
import { Input } from "../../ui/Input";
import { Select, type SelectOption } from "../../ui/Select";
import { Switch } from "../../ui/Switch";
import { Textarea } from "../../ui/Textarea";
import { channelTargets, useChannelTarget } from "./ChannelTargets";
import { useInspectionTarget } from "./InspectionTarget";
import { buildRule, initialRule, LabelTip, RuleFields, scheduleDraft } from "./RuleFields";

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

function TriggerPreview() {
  const [open, setOpen] = useState(false);
  return <Disclosure variant="plain" label={t("事件触发器")} open={open} onOpenChange={setOpen}>
    {open && <section aria-label={t("事件触发器")} className="schedule-triggers">
      <p>{t("事件源尚未接入。接入后，每个计划最多添加 8 个触发器。")}</p>
      <dl>
        <dt>{t("应用事件")}</dt><dd>{t("Gmail 新邮件、Slack 频道中匹配的消息、GitHub 新拉取请求或 Linear 工单变更。")}</dd>
        <dt>{t("专属邮箱")}</dt><dd>{t("按发件人、域名（如 *@example.com）或主题筛选，默认校验发件人认证。")}</dd>
        <dt>Webhook</dt><dd>{t("自动生成专属地址和密钥，可用 HTTP POST 发送带 Authorization: Bearer 鉴权的 JSON 请求。")}</dd>
        <dt>{t("网页变更")}</dt><dd>{t("最短每 15 分钟检查一次，每个账号最多监控 5 个网页。")}</dd>
      </dl>
      <p>{t("接入后，主 Bot 可将只读轮询改为事件触发并通知你。你改回定时后，它不会再切换。授权失效时会提醒你重新连接。")}</p>
      <p>{t("X Chat 暂不支持跟进未完话题。团队 Bot 缺少权限时，暂不能在 Slack 线程中 @ 成员求助。")}</p>
    </section>}
  </Disclosure>;
}

export function ScheduleEditor({ choices, initialInspection, plan, close, created, direct, blocked }: {
  direct?: DirectChat;
  blocked?: boolean;
  initialInspection?: InspectionGrant;
  plan?: Schedule;
  choices: ScheduleChoices; close: () => void; created: (plan: Schedule) => void;
}) {
  const directMessageTip = t("执行时会把消息发送给所选 Bot，可能产生模型费用。请勿填写密钥。");
  const original = plan?.target;
  const initialBot = original?.bot_id ?? direct?.bot_id ?? "";
  const initialChat = original?.kind === "direct_chat" ? original.direct_chat_id : direct?.id ?? "";
  const fixed = !!(plan || direct);
  const heading = plan ? t("编辑计划") : t("新建计划");
  const [title, setTitle] = useState(plan?.title ?? "");
  const [kind, setKind] = useState<ScheduleTarget["kind"]>(original?.kind ?? (direct ? "direct_chat" : initialInspection ? "inspection" : "new_direct_chat"));
  const inspection = useInspectionTarget(kind === "inspection" && !original, choices, initialInspection);
  const [botId, setBotId] = useState(initialBot);
  const [chatId, setChatId] = useState(initialChat);
  const [projectId, setProjectId] = useState(original && "project_id" in original ? original.project_id ?? "" : "");
  const [messages, setMessages] = useState<Record<string, string>>({});
  const initialContent = original && "content" in original ? original.content : "";
  const content = messages[kind] ?? initialContent;
  const channel = useChannelTarget(channelTargets.find(item => item.value === kind)?.value, choices,
    original && ("member_id" in original || original.kind === "new_channel") ? original : undefined);
  const [authorized, authorize] = useState(false);
  const [initial] = useState(() => plan ? scheduleDraft(plan) : initialRule);
  const [fields, setDraft] = useState(initial);
  const forMember = kind === "channel" || kind === "subarea" || kind === "new_subarea";
  const minimum = forMember && !channel.botId && !plan?.executor_bot_id ? 1 : 5;
  const draft = useMemo(() => fields.interval < minimum ? { ...fields, interval: minimum } : fields, [fields, minimum]);
  const locale = useLocale();
  const rule = useMemo(() => buildRule(draft, minimum, plan), [draft, minimum, plan, locale]);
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
  const dirty = !!(pending || authorized || draft !== initial || channel.dirty || (plan
    ? title !== plan.title || content !== initialContent
    : title || botId !== initialBot || chatId !== initialChat || projectId || Object.values(messages).some(Boolean) || inspection.dirty));
  const { bots, chats, projects } = choices;
  const bot = bots?.find(item => item.id === botId);
  const chatChoices = chats?.filter(item => item.bot_id === botId && !item.read_only && !item.handoff);
  const chat = chatChoices?.find(item => item.id === chatId);
  const projectChoices = projects?.filter(item => !item.archived_at && !item.unassigned);
  const needsProject = kind === "new_direct_chat" || kind === "inspection";
  const unavailable = choices.botError || (kind === "direct_chat" ? choices.chatError : needsProject && choices.projectError);
  const loading = !bots || (kind === "direct_chat" ? !chats : needsProject && !projects);
  let target: ScheduleTarget | undefined = channel.target ?? inspection.target;
  if (bot && !loading && !unavailable) {
    if (kind === "memory" && authorized) target = { kind, bot_id: bot.id, allow_duplicate_removal: true };
    if (kind === "direct_chat" && chat && content.trim()) target = { kind, bot_id: bot.id, direct_chat_id: chat.id, content: content.trim() };
    if (kind === "new_direct_chat" && content.trim() && (!projectId || projectChoices?.some(item => item.id === projectId))) {
      target = { kind, bot_id: bot.id, project_id: projectId || undefined, content: content.trim() };
    }
    if (original?.kind === "inspection") target = original;
  }
  const valid = target && (!plan || dirty) && !!title.trim() && Array.from(title.trim()).length <= 120 && typeof rule !== "string";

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
    if (sending.current || discard || blocked) return;
    let write = pending;
    if (!write) {
      if (!valid || !target) return;
      const current = buildRule(draft, minimum, plan);
      if (typeof current === "string") return setError(current);
      write = { key: crypto.randomUUID(), body: { title: title.trim(), target, rule: current } };
    }
    sending.current = true;
    setBusy(true);
    setError("");
    try {
      const input = write.body;
      const edit: ScheduleEdit | undefined = plan && {
        version: plan.version, title: input.title, rule: input.rule,
        content: "content" in input.target ? input.target.content : undefined,
        allow_duplicate_removal: input.target.kind === "memory" ? true : undefined,
      };
      const saved = await request<Schedule>(plan ? schedulePath(plan.id) : schedulesPath, {
        method: plan ? "PUT" : "POST", key: write.key, body: edit ?? input,
      });
      if (!(plan ? confirmedScheduleEdit(plan, input, saved) : confirmedSchedule(input, saved))) {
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

  const pendingTitle = plan ? t("修改结果尚未确认") : t("创建结果尚未确认");
  const submitText = plan ? t("保存修改") : t("创建计划");
  const busyText = plan ? t("正在保存…") : t("正在创建…");
  return <section ref={editor} tabIndex={-1} aria-label={heading} className="schedule-editor ws-stack" onKeyDown={event => {
    if (event.key !== "Escape" || event.defaultPrevented || event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229) return;
    event.preventDefault();
    leave(close);
  }}>
    <div className="schedule-editor-bar">
      <Button type="button" variant="ghost" size="sm" className="ops-return" disabled={busy || !!discard} onClick={() => leave(close)}>
        <Icon name="back" size={14} />{t("返回计划")}
      </Button>
      <h2>{heading}</h2>
    </div>
    {discard && <AlertBanner size="sm" variant="warning" className="schedule-exit"
      title={pending ? pendingTitle : t("离开会放弃未保存的计划")}>
      <p>{pending ? t("离开后将无法继续核对本次提交，请先核对计划列表避免重复提交。") : t("当前填写的内容不会保留。")}</p>
      <div className="button-row">
        <Button ref={continueButton} size="sm" variant="secondary" onClick={() => setDiscard(undefined)}>{t("继续编辑")}</Button>
        <Button size="sm" variant="destructive" onClick={discard}>{t("放弃草稿")}</Button>
      </div>
    </AlertBanner>}
    <fieldset className="ws-stack" disabled={locked} onChange={() => setError("")}>
      <div className="schedule-fields">
        <Input size="sm" label={t("计划名称")} ref={titleInput} value={title} onValueChange={setTitle}
          error={Array.from(title.trim()).length > 120 && t("计划名称请控制在 120 字以内。")} />
        <label>{t("执行内容")}<Select value={kind} disabled={fixed} options={targets.map(({ value, label }) => ({ value, label: t(label) }))} onChange={event => {
          const next = targets.find(item => item.value === event.target.value);
          if (next) setKind(next.value);
          authorize(false);
        }} /></label>
      </div>
      {plan && <p className="schedule-hint">{t("编辑会保留原目标。更换目标时，请先暂停原计划，再新建计划。")}</p>}
      {channel.fields ?? inspection.fields ?? <>
        <div className="schedule-fields">
          <label className={kind === "memory" ? "schedule-full" : ""}>{t("执行 Bot")}<Select value={botId} disabled={fixed} options={botOptions} onChange={event => {
            setBotId(event.target.value);
            setChatId("");
            authorize(false);
          }} /></label>
          {kind === "direct_chat" && <label>{t("已有私聊")}<Select value={chatId} disabled={!bot || fixed} options={chatOptions}
            onChange={event => setChatId(event.target.value)} /></label>}
          {needsProject && <label>{t("关联项目")}<Select value={projectId} disabled={!!plan} options={projectOptions}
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
        {kind === "inspection" ? <p className="schedule-hint">{t("仍使用原只读巡检授权，执行时会重新检查权限和预算。")}</p> :
        kind === "memory" ? <div className="schedule-consent">
          <Switch size="sm" checked={authorized} disabled={!bot} onCheckedChange={authorize}
            label={t("授权此计划仅自动移出{0}完全重复的记忆", bot ? t("「{0}」", bot.name) : t("所选 Bot "))}
            description={t("过期或冲突的记忆仍由你处理。可在「管理记忆」撤销上次操作。")} />
        </div> :
          <Textarea label={<LabelTip label={t("私聊消息")} tip={directMessageTip} />} aria-description={directMessageTip}
            value={content} onValueChange={text => setMessages({ ...messages, [kind]: text })} minRows={2} />}
      </>}
      <RuleFields draft={draft} change={setDraft} rule={rule} minimum={minimum} plan={plan} />
      {minimum === 5 && <p className="schedule-hint">{t("每个 Bot 最多设置 50 个计划，含暂停的计划。固定间隔至少 5 分钟。")}</p>}
      {plan?.rule.kind === "interval" && plan.rule.interval_minutes < minimum &&
        <p className="schedule-hint">{t("原计划每 {0} 分钟执行一次，保存后将改用上方的新规则。", plan.rule.interval_minutes)}</p>}
    </fieldset>
    <TriggerPreview />
    {error && <AlertBanner size="sm" variant="danger" title={error} />}
    <div className="button-row schedule-save">
      <Button variant="primary" size="sm" disabled={blocked || busy || !!discard || (!valid && !pending)} onClick={() => void submit()}>
        {busy ? busyText : pending ? t("重新核对提交") : submitText}
      </Button>
    </div>
  </section>;
}

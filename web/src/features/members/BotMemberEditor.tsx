import { t } from "../../i18n/members";
import { useId, useLayoutEffect, useReducer, useRef, useState, type FormEvent } from "react";
import { api, errorText, pendingWrites, request, type Write } from "../../api/client";
import { useCatalog, useQuery } from "../../api/queries";
import type { Bot, BotMemberInput, BotOverrides, Member, ProviderStatus } from "../../api/types";
import { Icon } from "../../Icon";
import { BudgetAction } from "../usage/BudgetAction";
import { Button } from "../../ui/Button";
import { DialogSurface, useDialogExit } from "../../ui/Dialog";
import { Switch } from "../../ui/Switch";
import { Textarea } from "../../ui/Textarea";
import { MemberRoutingButton } from "../accounts/MemberRoutingButton";
import { AccountField } from "./AccountField";
import { BotChoices, BotPortrait, CatalogStatus } from "./Bots";
import { ModelFields } from "./ModelFields";
import { peopleInput } from "./peopleInput";
import { ProfileSummary } from "./ProfileSummary";

export function BotMemberEditor({ member, members, path, revision, providers, trigger, onClose, onMutation }: {
  member?: Member; members: Member[]; path: string; revision: number; providers: ProviderStatus[];
  trigger?: HTMLElement | null; onClose: () => void; onMutation: () => void;
}) {
  const { onDismiss: close, ...layer } = useDialogExit(onClose);
  const modal = useRef<HTMLDialogElement>(null);
  const form = useRef<HTMLFormElement>(null);
  const keep = useRef<HTMLButtonElement>(null);
  const submit = useRef<HTMLButtonElement>(null);
  const closeButton = useRef<HTMLButtonElement>(null);
  const roleError = useId();
  const [refresh, retry] = useReducer(n => n + 1, 0);
  const [selected, setSelected] = useState<string>();
  const [draft, setDraft] = useState<BotOverrides>(member?.bot_overrides ?? {});
  const [role, setRole] = useState(!!member?.bot_overrides?.role);
  const [model, setModel] = useState(!!member?.bot_overrides?.model);
  const [invalid, setInvalid] = useState(false);
  const [dirty, setDirty] = useState(false);
  const [busy, setBusy] = useState(false);
  const [pending, setPending] = useState<Write>();
  const [failure, setFailure] = useState("");
  const [leaving, setLeaving] = useState<"close" | "back">();
  const list = useCatalog<Bot>(member ? "" : api + "/bots", revision + refresh);
  const record = useQuery<Bot>(member?.bot_id ? api + "/bots/" + encodeURIComponent(member.bot_id) : "", revision + refresh);
  const catalog = member ? record : list;
  const loading = !("revision" in catalog) || catalog.revision !== revision + refresh;
  const browsing = !member && !selected;
  const bot = member ? record.data : list.data?.find(item => item.id === selected);
  const provider = (model && draft.model?.provider_id) || bot?.provider_id;
  const joined = new Set(members.flatMap(item => item.status === "active" && item.bot_id ? [item.bot_id] : []));
  const duplicate = !!selected && joined.has(selected);
  const unavailable = loading || !!catalog.error || !bot || duplicate || !!member && bot.id !== member.bot_id;
  const locked = busy || !!pending || !!leaving;
  const title = member ? t("编辑频道配置") : browsing ? t("选用已有 Bot") : t("将 Bot 加入频道");

  useLayoutEffect(() => {
    const dialog = modal.current!;
    if (!dialog.open) return;
    dialog.scrollTop = 0;
    dialog.querySelector<HTMLElement>('input[type="search"], [role="switch"]')?.focus();
  }, [browsing, bot?.id]);

  useLayoutEffect(() => {
    if (leaving) keep.current?.focus();
    else if (failure && !busy) submit.current?.focus();
  }, [leaving, failure, busy]);

  function leave(destination: "back" | "close" = "close") {
    if (busy) return;
    if (leaving) {
      setLeaving(undefined);
      closeButton.current?.focus();
    } else if (dirty || pending) setLeaving(destination);
    else if (destination === "back") back();
    else close();
  }

  function back() {
    setSelected(undefined);
    setLeaving(undefined);
    setDraft({});
    setDirty(false);
    setRole(false);
    setModel(false);
    setInvalid(false);
    setFailure("");
  }

  async function save(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (busy || leaving || !bot || (unavailable && !pending)) return;
    const endpoint = path + "/members" + (member ? "/" + encodeURIComponent(member.id) : "");
    const method = member ? "PATCH" : "POST";
    let body = pending?.body as BotMemberInput | undefined;
    if (!body) {
      const input = peopleInput(new FormData(event.currentTarget));
      if (role && !input.role) {
        setInvalid(true);
        form.current?.querySelector("textarea")?.focus();
        return;
      }
      const bot_overrides: BotOverrides = {};
      if (role) bot_overrides.role = input.role;
      if (model && input.provider_id) {
        bot_overrides.model = { provider_id: input.provider_id, model: input.model, thinking_level: input.thinking_level };
      }
      body = { bot_id: bot.id, bot_overrides, account_policy: input.account_policy };
    }
    setBusy(true);
    setFailure("");
    try {
      await request<Member>(endpoint, { method, body, key: pending?.key });
      close();
      onMutation();
    } catch (error) {
      setPending(pendingWrites().find(write => write.path === endpoint && write.method === method &&
        JSON.stringify(write.body) === JSON.stringify(body)));
      setFailure(errorText(error));
    } finally {
      setBusy(false);
    }
  }

  function change() {
    setDirty(true);
    setFailure("");
    setInvalid(false);
  }

  return <DialogSurface {...layer} className="ui-dialog bot-dialog" ref={modal} aria-label={title}
    trigger={trigger} busy={busy} dismissOnBackdrop={false} onDismiss={leave}>
    <header>
      <h3>{title}</h3>
      {!busy && (pending || dirty) && <span className="people-hint">{pending ? t("保存待确认") : t("未保存")}</span>}
      <Button variant="icon" ref={closeButton} type="button" aria-label={t("关闭")} disabled={busy} onClick={() => leave()}>
        <Icon name="close" />
      </Button>
    </header>
    {browsing ? <BotChoices items={list.data} joined={joined} providers={providers} loading={loading} error={list.error}
      retry={retry} onChoose={item => setSelected(item.id)} /> : <>
      {!pending && <CatalogStatus label={t(" Bot")} error={catalog.error} loading={loading} retry={retry} />}
      {!pending && !loading && !catalog.error && unavailable &&
        <p role="alert">{duplicate ? t("此 Bot 已加入频道。") : t("未找到此 Bot，请重新选择。")}</p>}
      {bot && <form ref={form} className="ws-form bot-form bot-channel" onSubmit={save} aria-busy={busy}
        onChange={event => { if (event.currentTarget.contains(event.target)) change(); }}>
        <div className="profile-identity">
          <BotPortrait bot={bot} />
          <strong>{bot.name}</strong>
        </div>
        <p className="people-hint">{t("修改仅影响此频道，从下一轮生效。取消覆盖即可跟随 Bot 默认配置。")}</p>
        <fieldset disabled={locked}>
          <Switch className="bot-override" label={t("覆盖角色")} checked={role} disabled={locked}
            onCheckedChange={next => { setRole(next); change(); }} />
          {role ? <>
            <Textarea label={<>{t("频道角色")}<span className="ws-required" aria-hidden="true"> *</span></>}
              name="role" rows={3} autoGrow={false} aria-label={t("频道角色")} aria-required="true" value={draft.role ?? bot.role}
              onValueChange={role => setDraft({ ...draft, role })}
              validation={invalid ? "error" : "none"} aria-describedby={invalid ? roleError : undefined} />
            {invalid && <span id={roleError} className="people-error" role="alert">{t("请输入频道角色，或取消覆盖。")}</span>}
          </> : <p className="bot-default-role">{bot.role}</p>}
          <Switch className="bot-override" label={t("覆盖模型")} checked={model} disabled={locked}
            onCheckedChange={next => { setModel(next); change(); }} />
          {model ? <ModelFields providers={providers} initial={draft.model ?? bot} withAccount={false}
            onApply={next => {
              setDraft({ ...draft, model: { provider_id: next.agent, model: next.model, thinking_level: next.level } });
              change();
            }} /> : <ProfileSummary profile={bot} providers={providers} />}
          <AccountField key={provider} provider={providers.find(item => item.id === provider)} owner={member?.id}
            changed={!!member && member.provider_id !== provider} />
          {member && <MemberRoutingButton owner={member.id} providers={providers} />}
        </fieldset>
        {failure && <p role="alert">{failure}{pending && t(" 原请求见「收件箱」。")}</p>}
        {leaving ? <div className="template-exit">
          <p role="alert">{pending ? t("退出后，原请求仍保留在「收件箱」。") : t("离开会放弃本次频道配置修改。")}</p>
          <div className="button-row">
            <Button type="button" variant="secondary" ref={keep} onClick={() => leave()}>{pending ? t("留在此处") : t("继续编辑")}</Button>
            <Button type="button" variant={pending ? "secondary" : "destructive"} onClick={leaving === "back" ? back : close}>
              {pending ? t("退出编辑") : t("放弃修改")}
            </Button>
          </div>
        </div> : <div className="button-row">
          {!member && !pending && <Button type="button" variant="secondary" disabled={busy} onClick={() => leave("back")}>{t("返回 Bot 列表")}</Button>}
          {member && <BudgetAction disabled={busy || !!pending} target={{ scope: "member", target_id: member.id, target_name: member.name || t("未命名成员") }} />}
          <Button type="submit" variant="primary" ref={submit} disabled={busy || unavailable && !pending}>
            {busy ? t("正在保存…") : pending ? t("原样重试") : member ? t("保存频道配置") : t("加入频道")}
          </Button>
        </div>}
      </form>}
    </>}
  </DialogSurface>;
}

import { useRef, useState } from "react";
import { useCatalog } from "../../api/queries";
import type { Bot, SkillAccessInput, SkillSnapshot } from "../../api/types";
import { t } from "../../i18n/ops";
import { Icon } from "../../Icon";
import { Button } from "../../ui/Button";
import { Dialog } from "../../ui/Dialog";
import { DropdownMenu } from "../../ui/DropdownMenu";
import { Data } from "../../ui/ReadState";
import { SegmentedControl } from "../../ui/SegmentedControl";
import { Switch } from "../../ui/Switch";
import { skillLabel, skillSource, skillWarnings } from "./SkillRecord";
import { id, type PanelContext, type Write } from "./shared";

type Props = { skill: SkillSnapshot; context: PanelContext; write: Write };
type Change = Exclude<SkillAccessInput["action"], "limit" | "all">;

async function saveAccess(write: Write, skill: SkillSnapshot, input: SkillAccessInput) {
  return write.send<SkillSnapshot>("/api/v1/skills/" + id(skill.id) + "/access", "PUT", input, {
    target: skill.name, action: t("更新技能使用范围"), receipt: t("技能设置已保存。"),
  });
}

export function SkillRow({ skill, context, write, open }: Props & { open: (trigger: HTMLElement | null) => void }) {
  const version = skill.access?.version ?? 0;
  const [pending, setPending] = useState<{ action: Change; version: number }>();
  const confirmation = pending?.version === version ? pending : undefined;
  const confirm = confirmation?.action;
  const details = useRef<HTMLButtonElement>(null);
  const more = useRef<HTMLButtonElement>(null);
  const toggle = useRef<HTMLButtonElement>(null);
  const locked = write.busy || context.readOnly;
  const removed = !!skill.access?.removed;
  const destructive = confirm === "remove";
  const warnings = skillWarnings(skill);
  const action = confirm === "enable" ? t("启用技能") : confirm === "disable" ? t("停用技能") :
    destructive ? t("移除技能") : t("恢复技能");
  const restricted = skill.access?.bot_ids?.length;
  const scope = restricted ? t("仅指定的 {0} 个 Agent", restricted) : t("所有 Agent");
  return <li className="skill-row">
    <Button ref={details} type="button" variant="ghost" className="skill-link" aria-label={skillLabel(skill)}
      aria-description={skill.description} leadingIcon={<Icon name="skills" size={18} />} onClick={() => open(details.current)}>
      <span><strong>{skill.name}</strong><small>{skill.description || skillSource(skill)}</small></span>
    </Button>
    {removed ? <Button type="button" ref={more} size="sm" disabled={locked} onClick={() => setPending({ action: "restore", version })}>{t("恢复技能")}</Button> :
      <>
        {!!warnings.length && <Button type="button" size="sm" variant="link" className="skill-notice"
          onClick={event => open(event.currentTarget)}>{warnings[0]}</Button>}
        <Switch ref={toggle} aria-label={t("启用「{0}」", skill.name)} checked={!skill.access?.disabled} disabled={locked}
          onCheckedChange={enabled => setPending({ action: enabled ? "enable" : "disable", version })} />
        <DropdownMenu align="end" trigger={<Button ref={more} type="button" variant="icon" aria-label={t("更多操作，{0}", skill.name)}>
          <Icon name="more" size={16} />
        </Button>} groups={[
          { items: [{ id: "settings", label: t("详情与使用范围"), opensDialog: true, onSelect: () => open(more.current) }] },
          ...(skill.source === "user" ? [{ items: [{ id: "remove", label: t("移除技能"), tone: "danger" as const,
            disabled: locked, opensDialog: true, onSelect: () => setPending({ action: "remove", version }) }] }] : []),
        ]} />
      </>}
    {confirmation && <Dialog open title={t("{0}「{1}」？", action, skill.name)} tone={destructive ? "danger" : "default"}
      onDismiss={() => setPending(undefined)} trigger={destructive || removed ? more.current : toggle.current} busy={write.busy}
      footer={<>
        <Button type="button" variant="secondary" onClick={() => setPending(undefined)} disabled={write.busy}>{t("取消")}</Button>
        <Button type="button" variant={destructive ? "destructive" : "primary"} disabled={locked || !!(destructive && skill.local_watch)}
          onClick={async () => {
            if (await saveAccess(write, skill, confirmation)) setPending(undefined);
          }}>{action}</Button>
      </>}>
      <div ref={context.feedbackSlot} />
      <p>{t("使用范围为{0}，已有绑定和其他权限保持不变。", scope)}</p>
      <p>{destructive ? skill.local_watch ? t("请先在技能详情关闭本地更新监听，再移除技能。") :
        t("所有版本将停止提供给 Agent。保留来源文件和绑定，可从已移除列表恢复。") :
        confirm === "disable" ? t("立即阻止加载该技能的所有版本。已发送给 Agent 的内容无法收回。") :
        confirm === "restore" && skill.access?.disabled ? t("恢复后仍为停用状态。") :
        t("允许原范围内的 Agent 再次加载。你可以随时停用。")}</p>
    </Dialog>}
  </li>;
}

export function SkillScope({ skill, context, write }: Props) {
  const [editing, setEditing] = useState(false);
  const [retry, setRetry] = useState(0);
  const allowed = skill.access?.bot_ids ?? [];
  const [selection, setSelection] = useState(allowed);
  const [mode, setMode] = useState<"all" | "limit">(allowed.length ? "limit" : "all");
  const bots = useCatalog<Bot>(editing || allowed.length ? "/api/v1/bots" : "", context.revision + retry, context.request);
  const list = bots.error ? undefined : bots.data;
  const names = allowed.map(id => list?.find(bot => bot.id === id)?.name ?? t("暂不可用"));
  const selected = selection.filter(id => list?.some(bot => bot.id === id));
  const busy = context.readOnly || write.busy;
  return <section className="skill-scope">
    <div className="skill-destination">
      <strong>{t("使用范围")}</strong>
      <Button type="button" variant="link" size="sm" disabled={busy} onClick={() => {
        setSelection(allowed);
        setMode(allowed.length ? "limit" : "all");
        setEditing(!editing);
      }}>{editing ? t("取消") : t("修改范围")}</Button>
    </div>
    {!editing && <p>{!allowed.length ? t("所有 Agent") : list ? names.join(t("，")) : t("仅指定的 {0} 个 Agent", allowed.length)}</p>}
    {editing && <Data data={list} error={bots.error} retry={() => setRetry(value => value + 1)} label={t("Agent 列表")}>
      <SegmentedControl label={t("使用范围")} value={mode} onChange={setMode}
        items={[{ value: "all", label: t("所有 Agent") }, { value: "limit", label: t("指定 Agent") }]} />
      {mode === "limit" && (list?.length ? list.map(bot => <Switch key={bot.id} label={bot.name} size="sm"
        disabled={busy} checked={selection.includes(bot.id)}
        onCheckedChange={checked => setSelection(checked ? [...selection, bot.id] : selection.filter(id => id !== bot.id))} />) :
        <p>{t("请先在工作区创建 Bot。")}</p>)}
      <p className="skill-description">{mode === "limit" ?
        t("仅允许选中的 Bot 加载该技能，包括它们在频道中的成员身份。其他成员将无法加载。") :
        t("取消使用范围限制。已有绑定和工具权限保持不变。")}</p>
      <Button type="button" variant="primary" size="sm" disabled={busy || mode === "limit" && !selected.length}
        onClick={async () => {
          const version = skill.access?.version ?? 0;
          if (await saveAccess(write, skill, mode === "limit" ? { version, action: "limit", bot_ids: selected } : { version, action: "all" })) {
            setEditing(false);
          }
        }}>{t("保存范围")}</Button>
    </Data>}
  </section>;
}

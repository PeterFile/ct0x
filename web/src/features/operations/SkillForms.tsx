import { t } from "../../i18n/ops";
import { useRef, useState } from "react";
import type { SkillInput, SkillSnapshot } from "../../api/types";
import type { useSkillDraft } from "./skill-draft";
import { Disclosure } from "../../ui/Accordion";
import { AlertBanner } from "../../ui/Alert";
import { Button } from "../../ui/Button";
import { Form } from "../../ui/FormControls";
import { Input } from "../../ui/Input";
import { Switch } from "../../ui/Switch";
import { Textarea } from "../../ui/Textarea";
import { failure, type PanelContext, type Write } from "./shared";

type Props = { context: PanelContext; write: Write; onSaved: (id: string) => void };

export function SkillEditor({ context, write, onSaved, editor }: Props & { editor: ReturnType<typeof useSkillDraft> }) {
  const { draft, save, clear } = editor;
  const channel = context.taskChannelName ? "#" + context.taskChannelName : t("频道 {0}", context.scope?.channel_id);
  const target = [context.projectName, channel].filter(Boolean).join(" ");
  const composing = useRef(false);
  const busy = write.busy || !!draft.pending;
  return <div className="skill-editor">
    <Form readOnly={!!context.readOnly || busy} onSubmit={async () => {
      if (!context.scope?.channel_id || !draft.name.trim() || !draft.content || composing.current) return;
      const body: SkillInput = {
        name: draft.name.trim(), content: draft.content, project_id: context.scope.project_id, channel_id: context.scope.channel_id,
      };
      save({ ...draft, pending: true, submitted: body, rejected: false });
      let rejected = false;
      const result = await write.send<SkillSnapshot>("/api/v1/skills", "POST", body, {
        target: body.name + " " + target, action: t("保存频道技能草稿"), receipt: t("技能草稿已保存。"),
      }, error => {
        const { status = 0 } = failure(error);
        rejected = status >= 400 && status < 500;
      });
      if (result) {
        clear(body);
        onSaved(result.id);
      } else save({ ...draft, pending: false, rejected, submitted: rejected ? undefined : body });
    }}>
      <Input size="sm" label={<span>{t("技能名称")} <span className="ws-required" aria-hidden="true">*</span></span>}
        hint={t("列表名称限小写字母、数字和连字符，最多 64 字符。")}
        name="name" placeholder={t("例如 source-check")} required value={draft.name}
        pattern=".*\S.*" title={t("请输入技能名称。")}
        autoCapitalize="none" autoComplete="off" spellCheck={false}
        onCompositionStart={() => { composing.current = true; }}
        onCompositionEnd={() => { composing.current = false; }}
        onChange={event => {
          const name = event.currentTarget.value;
          event.currentTarget.setCustomValidity(name && !name.trim() ? t("请输入技能名称。") : "");
          save({ name, content: draft.content });
        }} />
      <Textarea label={<span>{t("SKILL.md 正文")} <span className="ws-required" aria-hidden="true">*</span></span>} autoGrow={false}
        hint={t("YAML 头部需有同名的 name 和用途说明 description。")}
        name="content" rows={12} required value={draft.content}
        autoCapitalize="none" spellCheck={false} placeholder={t("---\nname: source-check\ndescription: 核对材料来源\n---\n\n逐项检查引用与原文。")}
        onCompositionStart={() => { composing.current = true; }}
        onCompositionEnd={() => { composing.current = false; }}
        onChange={event => save({ name: draft.name, content: event.currentTarget.value })} />
      <div className="skill-destination">
        <span>{target}</span>
        <Button type="submit" variant="primary" size="sm" disabled={busy}>{t("保存频道技能草稿")}</Button>
      </div>
    </Form>
  </div>;
}

export function PromoteSkill({ context, write, onSaved, skill, refreshing }: Props & { skill: SkillSnapshot; refreshing: boolean }) {
  const [confirmed, setConfirmed] = useState(false);
  const toggleRef = useRef<HTMLButtonElement>(null);
  const projectOnly = skill.project_id && skill.project_id === context.scope?.project_id && !skill.channel_id;
  const archived = !!context.readOnly && !(projectOnly && context.archivedScope === "channel");
  const disabled = archived || refreshing || write.busy || !skill.project_id;
  return <Disclosure variant="plain" className="skill-promotion" label={t("提升为全局技能")}>
    <Form readOnly={disabled} onSubmit={async () => {
      if (!confirmed) {
        toggleRef.current?.focus();
        return;
      }
      if (!skill.project_id || skill.content === undefined) return;
      const body: SkillInput = {
        name: skill.name, content: "", project_id: skill.project_id, channel_id: skill.channel_id, promote_from: skill.id,
      };
      const result = await write.send<SkillSnapshot>("/api/v1/skills", "POST", body, {
        target: t("{0} → 全局技能库", skill.name), action: t("提升技能"), receipt: t("已保存为全局复用技能。"),
        skillChecksum: skill.content_sha256,
      });
      if (result) onSaved(result.id);
    }}>
      <div className="skill-destination"><strong>{skill.name}</strong><span>{t("→ 全局技能库")}</span></div>
      {!skill.project_id && <AlertBanner size="sm" variant="danger" title={t("无法核实来源项目，请重新读取技能详情。")} />}
      {refreshing && <p role="status">{t("正在核对技能详情…")}</p>}
      {archived && <AlertBanner size="sm" variant="warning" title={t("恢复{0}后才能提升。", context.archivedScope === "project" ? t("项目") : t("频道"))} />}
      <Switch ref={toggleRef} size="sm" name="confirm" checked={confirmed} disabled={disabled} onCheckedChange={setConfirmed}
        label={skill.resources?.length ? t("确认允许在全局技能库复用此正文和资源") : t("确认允许在全局技能库复用此正文")} />
      <div className="skill-actions">
        <Button type="submit" variant="primary" size="sm" disabled={disabled}>{t("确认提升")}</Button>
      </div>
    </Form>
  </Disclosure>;
}

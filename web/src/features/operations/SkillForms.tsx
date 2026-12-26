import { useId, useRef } from "react";
import type { SkillInput, SkillSnapshot } from "../../api/types";
import type { useSkillDraft } from "./skill-draft";
import { Check, Form, Submit } from "../../ui/FormControls";
import { failure, type PanelContext, type Write } from "./shared";

type Props = { context: PanelContext; write: Write; onSaved: (id: string) => void };

export function SkillEditor({ context, write, onSaved, editor }: Props & { editor: ReturnType<typeof useSkillDraft> }) {
  const { draft, save, clear } = editor;
  const channel = context.taskChannelName ? "#" + context.taskChannelName : "频道 " + context.scope?.channel_id;
  const target = [context.projectName, channel].filter(Boolean).join(" ");
  const nameHint = useId();
  const textHint = useId();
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
        target: body.name + " " + target, action: "保存频道技能草稿", receipt: "技能草稿已保存。",
      }, error => {
        const { status = 0 } = failure(error);
        rejected = status >= 400 && status < 500;
      });
      if (result) {
        clear(body);
        onSaved(result.id);
      } else save({ ...draft, pending: false, rejected, submitted: rejected ? undefined : body });
    }}>
      <div>
        <label><span>技能名称 <span className="ws-required" aria-hidden="true">*</span></span>
          <input name="name" aria-describedby={nameHint} placeholder="例如 source-check" required value={draft.name}
            pattern=".*\S.*" title="请输入技能名称。"
            autoCapitalize="none" autoComplete="off" spellCheck={false}
            onCompositionStart={() => { composing.current = true; }}
            onCompositionEnd={() => { composing.current = false; }}
            onChange={event => {
              const name = event.currentTarget.value;
              event.currentTarget.setCustomValidity(name && !name.trim() ? "请输入技能名称。" : "");
              save({ name, content: draft.content });
            }} />
        </label>
        <p id={nameHint} className="skill-field-hint">列表名称限小写字母、数字和连字符，最多 64 字符。</p>
      </div>
      <div>
        <label><span>SKILL.md 正文 <span className="ws-required" aria-hidden="true">*</span></span>
          <textarea name="content" aria-describedby={textHint} rows={12} required value={draft.content}
            autoCapitalize="none" spellCheck={false} placeholder={"---\nname: source-check\ndescription: 核对材料来源\n---\n\n逐项检查引用与原文。"}
            onCompositionStart={() => { composing.current = true; }}
            onCompositionEnd={() => { composing.current = false; }}
            onChange={event => save({ name: draft.name, content: event.currentTarget.value })} />
        </label>
        <p id={textHint} className="skill-field-hint">YAML 头部需有同名的 name 和用途说明 description。</p>
      </div>
      <div className="skill-destination">
        <span>{target}</span>
        <Submit label="保存频道技能草稿" busy={busy} primary />
      </div>
    </Form>
  </div>;
}

export function PromoteSkill({ context, write, onSaved, skill, refreshing }: Props & { skill: SkillSnapshot; refreshing: boolean }) {
  const projectOnly = skill.project_id && skill.project_id === context.scope?.project_id && !skill.channel_id;
  const archived = !!context.readOnly && !(projectOnly && context.archivedScope === "channel");
  return <details className="skill-promotion">
    <summary>提升为全局技能</summary>
    <Form readOnly={archived || refreshing || write.busy || !skill.project_id} onSubmit={async data => {
      if (!data.has("confirm") || !skill.project_id || skill.content === undefined) return;
      const body: SkillInput = {
        name: skill.name, content: "", project_id: skill.project_id, channel_id: skill.channel_id, promote_from: skill.id,
      };
      const result = await write.send<SkillSnapshot>("/api/v1/skills", "POST", body, {
        target: skill.name + " → 全局技能库", action: "提升技能", receipt: "已保存为全局复用技能。",
        skillChecksum: skill.content_sha256,
      });
      if (result) onSaved(result.id);
    }}>
      <div className="skill-destination"><strong>{skill.name}</strong><span>→ 全局技能库</span></div>
      {!skill.project_id && <p role="alert">无法核实来源项目，请重新读取技能快照。</p>}
      {refreshing && <p role="status">正在核对原快照…</p>}
      {archived && <p>恢复{context.archivedScope === "project" ? "项目" : "频道"}后才能提升。</p>}
      <Check label={skill.resources?.length ? "确认允许在全局技能库复用此正文和资源" : "确认允许在全局技能库复用此正文"} name="confirm" required />
      <Submit label="确认提升" busy={write.busy} primary />
    </Form>
  </details>;
}

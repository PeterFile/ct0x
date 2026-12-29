import { t } from "../../i18n/ops";
import { type ChangeEvent, type ReactNode, useRef, useState } from "react";
import { pendingWrites } from "../../api/client";
import type { ExperienceInput, ProjectExperience, Scope } from "../../api/types";
import { Button } from "../../ui/Button";
import { Dialog } from "../../ui/Dialog";
import { ExperienceMessages } from "./ExperienceMessages";
import type { useExperienceDraft } from "./experience-draft";
import { Form, Submit } from "../../ui/FormControls";
import { Input } from "../../ui/Input";
import { Textarea } from "../../ui/Textarea";
import { failure, type PanelContext, type Write } from "./shared";
import "./experience-editor.css";

type Props = {
  context: PanelContext; scope: Scope; path: string; write: Write; children: ReactNode;
  editor: ReturnType<typeof useExperienceDraft>; onSaved: (item: ProjectExperience) => void; onLeave: () => void;
};

export function ExperienceEditor({ context, scope, path, write, editor, onSaved, onLeave, children }: Props) {
  const { draft, dirty, edit } = editor;
  const [adding, setAdding] = useState(!!draft.conditions);
  const discard = useRef<HTMLDialogElement>(null);
  const discardTrigger = useRef<HTMLButtonElement>(null);
  const keep = useRef<HTMLButtonElement>(null);
  const composing = useRef(false);
  const busy = write.busy || !!draft.pending;
  const channel = context.taskChannelName ? "#" + context.taskChannelName : t("频道 {0}", scope.channel_id);
  const target = [context.projectName, channel].filter(Boolean).join(" ");
  const body: ExperienceInput = {
    channel_id: scope.channel_id ?? "",
    problem: draft.problem.trim(), decision: draft.decision.trim(), component: draft.component.trim(),
    applicable_version: draft.applicable_version.trim(), conditions: draft.conditions?.trim() || undefined,
    original_message_id: draft.original?.message.id ?? "", confirmation_message_id: draft.confirmed?.message.id,
    task_id: draft.task?.id, report_id: draft.report?.id,
  };
  const pending = pendingWrites().filter(item => item.path === path && item.method === "POST" &&
    (item.body as ExperienceInput | undefined)?.channel_id === scope.channel_id);
  const same = pending.some(item => JSON.stringify(item.body) === JSON.stringify(body));
  function field(name: "problem" | "decision" | "component" | "applicable_version" | "conditions", label: string, rows?: number) {
    const required = name !== "conditions";
    const props = {
      label: <span>{label}{required && <span className="ws-required" aria-hidden="true"> *</span>}</span>,
      name, required, value: draft[name] ?? "", "aria-label": label,
      ref: (element: HTMLInputElement | HTMLTextAreaElement | null) => {
        if (element) element.setCustomValidity(required && element.value && !element.value.trim() ? t("请填写{0}。", label) : "");
      },
      onCompositionStart: () => { composing.current = true; },
      onCompositionEnd: () => { composing.current = false; },
      onChange: (event: ChangeEvent<HTMLInputElement | HTMLTextAreaElement>) => {
        if (draft.rejected || draft.submitted) write.dismiss();
        edit({ [name]: event.currentTarget.value });
      },
    };
    return rows ? <Textarea {...props} rows={rows} autoGrow={false} autoFocus={!required && !draft.conditions} /> : <Input {...props} />;
  }
  return <div className="experience-editor">
    <Form readOnly={!!context.readOnly || busy} onSubmit={async () => {
      if (composing.current || !body.channel_id || !body.problem || !body.decision || !body.component ||
        !body.applicable_version || !body.original_message_id) return;
      editor.submit(body);
      let rejected = false;
      const result = await write.send<ProjectExperience>(path, "POST", body, {
        target: body.problem, action: t("保存项目经验"), receipt: t("项目经验已保存。"),
      }, error => {
        const { status = 0 } = failure(error);
        rejected = status >= 400 && status < 500;
      });
      if (result) {
        editor.clear(scope.project_id, body);
        onSaved(result);
      } else editor.fail(body, rejected);
    }}>
      {field("problem", t("问题"))}
      {field("decision", t("确认的结论"), 3)}
      <ExperienceMessages scope={scope} context={context} selection={draft} onChange={edit} />
      <div className="experience-applicability">
        {field("component", t("适用组件"))}
        {field("applicable_version", t("适用版本"))}
      </div>
      {adding ? field("conditions", t("适用或失效条件"), 3) :
        <Button type="button" variant="link" onClick={() => setAdding(true)}>{t("添加适用或失效条件")}</Button>}
      {children}
      <footer>
        <div ref={context.feedbackSlot} />
        {!busy && !!pending.length && !(draft.submitted && write.feedback) && <p role="status">
          {same ? t("这份经验待确认，可原样重试。") : t("本频道还有待确认的经验。保存当前内容会另建一条。")}
        </p>}
        <div className="experience-destination">
          <span>{target}</span>
          {dirty && <Button ref={discardTrigger} type="button" variant="ghost" className="experience-discard-trigger" onClick={() => {
            discard.current?.showModal();
            keep.current?.focus();
          }}>{t("丢弃草稿")}</Button>}
          <Submit label={same && !busy ? t("重试保存项目经验") : t("保存项目经验")} busy={busy || !scope.channel_id} primary />
        </div>
      </footer>
    </Form>
    <Dialog ref={discard} tone="danger" title={t("丢弃经验草稿？")} aria-label={t("丢弃经验草稿")} closeLabel={t("关闭丢弃草稿")}
      description={<>{t("将清除「{0}」中尚未保存的内容和来源选择。丢弃后无法恢复。", target)}{pending.length > 0 && t("待确认的原请求仍可在「写入待确认」核对。")}</>} busy={busy}
      onCancel={event => { if (composing.current) event.preventDefault(); }}
      onKeyDown={event => { if (event.key === "Escape" && composing.current) event.preventDefault(); }}
      onClose={() => { discardTrigger.current?.focus({ preventScroll: true }); }}
      footer={<>
        <Button variant="secondary" ref={keep} disabled={busy} onClick={() => discard.current?.close()}>{t("继续编辑")}</Button>
        <Button variant="destructive" disabled={busy || context.readOnly} onClick={() => {
          discard.current?.close();
          write.dismiss();
          editor.discard();
          onLeave();
        }}>{t("确认丢弃")}</Button>
      </>} />
  </div>;
}

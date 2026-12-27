import { type ChangeEvent, type ReactNode, useId, useRef, useState } from "react";
import { pendingWrites } from "../../api/client";
import type { ExperienceInput, ProjectExperience, Scope } from "../../api/types";
import { Icon } from "../../Icon";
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
  const discardSummaryId = useId();
  const composing = useRef(false);
  const busy = write.busy || !!draft.pending;
  const channel = context.taskChannelName ? "#" + context.taskChannelName : "频道 " + scope.channel_id;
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
        if (element) element.setCustomValidity(required && element.value && !element.value.trim() ? "请填写" + label + "。" : "");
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
        target: body.problem, action: "保存项目经验", receipt: "项目经验已保存。",
      }, error => {
        const { status = 0 } = failure(error);
        rejected = status >= 400 && status < 500;
      });
      if (result) {
        editor.clear(scope.project_id, body);
        onSaved(result);
      } else editor.fail(body, rejected);
    }}>
      {field("problem", "问题")}
      {field("decision", "确认的结论", 3)}
      <ExperienceMessages scope={scope} context={context} selection={draft} onChange={edit} />
      <div className="experience-applicability">
        {field("component", "适用组件")}
        {field("applicable_version", "适用版本")}
      </div>
      {adding ? field("conditions", "适用或失效条件", 3) :
        <button type="button" className="button-link" onClick={() => setAdding(true)}>添加适用或失效条件</button>}
      {children}
      <footer>
        <div ref={context.feedbackSlot} />
        {!busy && !!pending.length && !(draft.submitted && write.feedback) && <p role="status">
          {same ? "这份经验待确认，可原样重试。" : "本频道还有待确认的经验。保存当前内容会另建一条。"}
        </p>}
        <div className="experience-destination">
          <span>{target}</span>
          {dirty && <button ref={discardTrigger} type="button" className="button-ghost" onClick={() => {
            discard.current?.showModal();
            keep.current?.focus();
          }}>丢弃草稿</button>}
          <Submit label={same && !busy ? "重试保存项目经验" : "保存项目经验"} busy={busy || !scope.channel_id} primary />
        </div>
      </footer>
    </Form>
    <dialog ref={discard} className="ui-dialog task-discard-dialog" aria-label="丢弃经验草稿" aria-describedby={discardSummaryId}
      onCancel={event => {
        if (composing.current) event.preventDefault();
      }}
      onClose={() => { discardTrigger.current?.focus({ preventScroll: true }); }}
      onKeyDown={event => {
        if (event.key !== "Escape") return;
        event.stopPropagation();
        if (event.nativeEvent.isComposing || composing.current || event.nativeEvent.keyCode === 229) event.preventDefault();
      }}
      onClick={event => { if (event.target === event.currentTarget) discard.current?.close(); }}>
      <header className="ui-dialog-header">
        <h3>丢弃经验草稿？</h3>
        <button type="button" className="icon-button" aria-label="关闭丢弃草稿" onClick={() => discard.current?.close()}>
          <Icon name="close" size={16} />
        </button>
      </header>
      <div className="ui-dialog-body">
        <p id={discardSummaryId}>将清除「{target}」中尚未保存的内容和来源选择。丢弃后无法恢复。{pending.length > 0 && "待确认的原请求仍可在「写入待确认」核对。"}</p>
      </div>
      <footer className="ui-dialog-footer">
        <button type="button" className="button-secondary" ref={keep} onClick={() => discard.current?.close()}>继续编辑</button>
        <button type="button" className="danger-solid" disabled={busy || context.readOnly} onClick={() => {
          discard.current?.close();
          write.dismiss();
          editor.discard();
          onLeave();
        }}>确认丢弃</button>
      </footer>
    </dialog>
  </div>;
}

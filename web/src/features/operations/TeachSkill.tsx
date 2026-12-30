import { useLayoutEffect, useRef, useState, type RefObject } from "react";
import { createPortal } from "react-dom";
import { t } from "../../i18n/tasks";
import type { AgentRun, TaskDetails } from "../../api/types";
import { Icon } from "../../Icon";
import { AlertBanner } from "../../ui/Alert";
import { Button } from "../../ui/Button";
import { Dialog, useDialogExit } from "../../ui/Dialog";
import { Form, value } from "../../ui/FormControls";
import { Input } from "../../ui/Input";
import { Data } from "../../ui/ReadState";
import { Textarea } from "../../ui/Textarea";
import { recordedToolAction } from "../toolAction";
import { SkillDetail } from "./library";
import { SkillEditor } from "./SkillForms";
import { useSkillDraft } from "./skill-draft";
import { id, useRead, type PanelContext, type Write } from "./shared";
import "./teach-skill.css";

type Props = {
  task: TaskDetails;
  runId: string;
  context: PanelContext;
  write: Write;
  refreshing: boolean;
  trigger: RefObject<HTMLButtonElement | null>;
  onClose: () => void;
};

const sections = [
  ["steps", "操作步骤", "按执行顺序列出要做的事。"],
  ["rules", "判断规则", "遇到哪些情况要改用其他方法？"],
  ["checks", "校验方法", "用什么依据判断结果正确？"],
  ["approval", "审批边界", "哪些操作需要先征得同意？"],
] as const;

function confirmedRun(run: AgentRun, task: TaskDetails, runId: string) {
  const attempt = run.attempt;
  return run.project_id === task.project_id && run.channel_id === task.channel_id &&
    run.task_id === task.id && run.id === runId && run.state === "succeeded" && run.receipt?.state === "succeeded" &&
    !!attempt && attempt.id === task.completed_attempt_id && attempt.task_id === task.id && attempt.turn_id === run.id &&
    attempt.project_id === task.project_id && attempt.channel_id === task.channel_id && attempt.state === "succeeded";
}

function lesson(data: FormData) {
  const name = value(data, "name");
  const description = value(data, "description");
  const body = sections.map(([field, label]) => "## " + t(label) + "\n\n" + value(data, field)).join("\n\n");
  return { name, content: "---\nname: " + JSON.stringify(name) + "\ndescription: " + JSON.stringify(description) + "\n---\n\n" + body + "\n" };
}

function RecordSteps({ run, onReview, readOnly }: {
  run: AgentRun; onReview: (draft: ReturnType<typeof lesson>) => void; readOnly: boolean;
}) {
  const steps = (run.receipt?.tools ?? []).filter(tool => tool.state === "succeeded" && !tool.uncertain)
    .map(recordedToolAction).filter(Boolean).map((name, i) => `${i + 1}. ${name}`).join("\n");
  const [missing, setMissing] = useState(false);
  return <Form readOnly={readOnly} onSubmit={data => {
    if (!value(data, "description") || sections.some(([field]) => !value(data, field))) {
      setMissing(true);
      return;
    }
    onReview(lesson(data));
  }}>
    <p className="muted">{steps ? t("已从本次交付的执行回执提取成功操作。请补充做法，去掉私密信息。") :
      t("本次交付没有可提取的成功操作。请手动填写步骤，不要写入私密信息。")}</p>
    {run.receipt?.tools_cropped && <AlertBanner variant="warning" size="sm" title={t("执行回执中的操作记录不完整，请补全步骤。")} />}
    <Input label={t("技能名称")} name="name" size="sm" required autoFocus autoComplete="off" autoCapitalize="none"
      maxLength={64} pattern="[a-z0-9]+(-[a-z0-9]+)*" title={t("名称由小写字母、数字组成，可用连字符分隔。")} placeholder="invoice-check" />
    <Input label={t("技能用途")} name="description" size="sm" required maxLength={1024}
      placeholder={t("什么情况下用这个技能？")} />
    {sections.map(([field, label, prompt]) => <Textarea key={field} label={t(label)} name={field}
      required rows={2} defaultValue={field === "steps" ? steps : ""} placeholder={t(prompt)} />)}
    {missing && <AlertBanner variant="danger" size="sm" title={t("请填写技能用途和每一项示教内容。")} />}
    <div className="skill-actions"><Button type="submit" variant="primary" size="sm">{t("核对技能正文")}</Button></div>
  </Form>;
}

export default function TeachSkill({ task, runId, context, write, refreshing, trigger, onClose }: Props) {
  const dialog = useDialogExit(onClose);
  const [page, setPage] = useState<"record" | "review" | { id: string; workspace: boolean }>("record");
  const receipt = useRead<AgentRun>(context, typeof page === "object" ? undefined : "/api/v1/me/agent-runs/" + id(runId), "retain");
  const run = receipt.data && confirmedRun(receipt.data, task, runId) ? receipt.data : undefined;
  const error = receipt.data && !run ? t("执行回执与本次交付不符，请重新读取。") : receipt.error;
  const editor = useSkillDraft(context.scope);
  const saved = (id: string) => setPage({ id, workspace: true });
  const marker = useRef<HTMLDivElement>(null);
  const body = useRef<HTMLDivElement>(null);
  const heading = useRef<HTMLHeadingElement>(null);
  const blocked = !!context.readOnly || refreshing || receipt.loading || !!error;
  useLayoutEffect(() => {
    if (write.path !== "/api/v1/skills") return;
    context.feedbackSlot?.(marker.current);
    return () => context.feedbackSlot?.(null);
  }, [context.feedbackSlot, write.path]);
  useLayoutEffect(() => {
    if (!body.current || page === "record") return;
    body.current.scrollTop = 0;
    if (page === "review") body.current.querySelector<HTMLElement>("input[name=name]")?.focus({ preventScroll: true });
    else heading.current?.focus({ preventScroll: true });
  }, [page]);
  return createPortal(<Dialog {...dialog} title={t("示教为技能")} description={task.title} className="teach-skill" icon={<Icon name="skills" />}
    bodyRef={body} headingRef={heading} trigger={trigger.current} busy={write.busy} dismissOnBackdrop={false}>
    <div ref={marker} className="teach-feedback" />
    <div className="ops teach-lesson" data-section="skills">
      {typeof page === "object" ? <>
        {page.workspace && <p className="muted">{t("在 Bot 资料的「技能」栏输入名称，选择要复用的版本。")}</p>}
        <SkillDetail key={page.id} selected={page.id} context={page.workspace ? { ...context, scope: undefined } : context}
          write={write} onSaved={saved} />
      </> :
        <Data {...receipt} label={t("执行回执")} data={run} error={error}>{run && (page === "review" ? <>
          <p className="muted">{t("先保存到当前频道。确认提升为全局技能后，才能在其他 Bot 的技能中选用。")}</p>
          <SkillEditor editor={editor} context={{ ...context, readOnly: blocked }} write={write}
            onSaved={id => setPage({ id, workspace: false })} />
        </> : <RecordSteps run={run} readOnly={blocked} onReview={draft => { editor.save(draft); setPage("review"); }} />)}</Data>}
    </div>
  </Dialog>, document.body);
}

import { useState } from "react";
import type { ProjectExperience, Scope, WorkReport } from "../../api/types";
import { memberLabels } from "../../memberLabels";
import { formatDateTime } from "../../ui/format";
import { channelPath, Data, id, TechnicalFacts, useRead, type PanelContext } from "./shared";
import "./experience-evidence.css";

function EvidenceTime({ at }: { at: string }) {
  const label = new Date(at).getUTCFullYear() > 1 ? formatDateTime(at) : "未检测";
  return <button type="button" className="experience-time button-link" data-tip={at} data-tip-on-click aria-description={at}>
    <time dateTime={at}>{label}</time>
  </button>;
}

type SourceProps = { context: PanelContext; scope: Required<Scope> };

function ExperienceReport({ context, scope, label, task, report }: SourceProps & {
  label: string; task: string; report: string;
}) {
  const [open, setOpen] = useState(false);
  const path = channelPath(scope) + "/tasks/" + id(task) + "/reports/" + id(report);
  const { data, error, retry, loading } = useRead<WorkReport>(context, open ? path : undefined, true);
  const matches = data && data.project_id === scope.project_id && data.channel_id === scope.channel_id &&
    data.task_id === task && data.id === report;
  const author = data?.author_id;
  const member = context.members.find(person => person.id === author);
  const name = author === "user" ? "你" : member ? [member.name || "未命名成员", memberLabels(context.members).get(member.id)?.suffix]
    .filter(Boolean).join(" · ") : author ? "成员 " + author : "成员";
  return <details className="experience-report" open={open}>
    <summary onClick={event => {
      event.preventDefault();
      setOpen(previous => !previous);
    }}>查看{label}</summary>
    {open && <Data data={matches ? data : undefined} loading={loading} retry={retry} label={label}
      error={data && !matches ? "返回的报告与原任务或频道不符。" : error}>
      {matches && <>
        <p className="experience-meta">{name}{data.created_at && <EvidenceTime at={data.created_at} />}</p>
        <p className="ops-prose">{data.report}</p>
      </>}
    </Data>}
  </details>;
}

export function ExperienceEvidence({ item, context, scope }: SourceProps & { item: ProjectExperience }) {
  const retired = item.retirement;
  function sourceMessage(label: string, message_id?: string) {
    if (!message_id || !context.onMessageJump) return;
    return <button type="button" className="button-link" onClick={() => context.onMessageJump?.({ ...scope, message_id })}>
      {label}
    </button>;
  }
  return <>
    <div className="experience-evidence">
      <h3>{item.problem}{item.retired_at && <small>已停用</small>}</h3>
      <p className="ops-prose">{item.decision}</p>
      <dl className="experience-range">
        {item.component && <div><dt>适用组件</dt><dd>{item.component}</dd></div>}
        {item.applicable_version && <div><dt>适用版本</dt><dd>{item.applicable_version}</dd></div>}
        {item.conditions && <div className="experience-conditions"><dt>适用或失效条件</dt><dd>{item.conditions}</dd></div>}
      </dl>
      {item.retired_at && <div className="experience-retirement">
        <p className="experience-meta">停用时间 <EvidenceTime at={item.retired_at} /></p>
        {retired?.replacement_version && <p>替代版本 <span>{retired.replacement_version}</span></p>}
        {sourceMessage("查看停用消息", retired?.retirement_message_id)}
      </div>}
      {item.confirmed_at && <p className="experience-meta">确认时间 <EvidenceTime at={item.confirmed_at} /></p>}
      {context.onMessageJump && (item.original_message_id || item.confirmation_message_id) &&
        <div className="experience-links">
          {sourceMessage("查看原始消息", item.original_message_id)}
          {sourceMessage("查看确认消息", item.confirmation_message_id)}
        </div>}
    </div>
    <div className="experience-references">
      {item.task_id && item.report_id && <ExperienceReport context={context} scope={scope}
        label="来源报告" task={item.task_id} report={item.report_id} />}
      {retired?.task_id && retired.report_id && <ExperienceReport context={context} scope={scope}
        label="停用报告" task={retired.task_id} report={retired.report_id} />}
      <TechnicalFacts label={item.selected_at ? "收录时间与技术标识" : "查看技术标识"} rows={[
        ["经验 ID", item.id], ["项目 ID", item.project_id], ["频道 ID", item.channel_id],
        ["收录时间", item.selected_at && <EvidenceTime at={item.selected_at} />],
        ["确认时间原值", item.confirmed_at], ["停用时间原值", item.retired_at],
        ["原始消息 ID", item.original_message_id], ["确认消息 ID", item.confirmation_message_id],
        ["停用消息 ID", retired?.retirement_message_id], ["来源任务", item.task_id], ["来源报告", item.report_id],
        ["停用任务", retired?.task_id], ["停用报告", retired?.report_id],
      ]} />
    </div>
  </>;
}

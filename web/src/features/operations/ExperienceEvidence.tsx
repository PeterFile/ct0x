import { useState } from "react";
import { memoryPath, validMemory, type BotMemory } from "../../api/botMemory";
import { activeMemory } from "../../api/memoryPromotion";
import type { ProjectExperience, Scope, WorkReport } from "../../api/types";
import { memberLabels } from "../../memberLabels";
import { Badge } from "../../ui/Badge";
import { Button } from "../../ui/Button";
import { Data } from "../../ui/ReadState";
import { TechnicalFacts, TimeHint } from "../../ui/RecordDisplay";
import { channelPath, id, useRead, type PanelContext } from "./shared";
import "./experience-evidence.css";

type SourceProps = { context: PanelContext; scope: Required<Scope> };

function ExperienceMemory({ context, scope, source }: SourceProps & { source: NonNullable<ProjectExperience["memory_source"]> }) {
  const [open, setOpen] = useState(false);
  const { data, error, retry, loading } = useRead<BotMemory>(context, open ? memoryPath(source.bot_id) : undefined, true);
  const valid = data && validMemory(data, source.bot_id);
  const item = valid && !data.conflict && data.items.find(entry => entry.id === source.source_memory_id &&
    entry.source_revision === source.source_revision && (!entry.project_id || entry.project_id === scope.project_id) &&
    (!entry.channel_id || entry.channel_id === scope.channel_id) && activeMemory(entry));
  return <details className="experience-report" open={open}>
    <summary onClick={event => {
      event.preventDefault();
      setOpen(previous => !previous);
    }}>查看来源记忆</summary>
    {open && <Data data={valid ? data : undefined} loading={loading} retry={retry} label="来源记忆"
      error={data && !valid ? "记忆与来源 Bot 不符或内容不完整。" : error}>
      {item ? <p className="ops-prose"><bdi>{item.content}</bdi></p> :
        <p>原记忆已变更或不可用。可在此 Bot 的「文档」中打开 MEMORY.md 的「版本历史」，按来源版本核对。</p>}
    </Data>}
  </details>;
}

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
    .filter(Boolean).join(" ") : author ? "成员 " + author : "成员";
  return <details className="experience-report" open={open}>
    <summary onClick={event => {
      event.preventDefault();
      setOpen(previous => !previous);
    }}>查看{label}</summary>
    {open && <Data data={matches ? data : undefined} loading={loading} retry={retry} label={label}
      error={data && !matches ? "返回的报告与原任务或频道不符。" : error}>
      {matches && <>
        <p className="experience-meta">{name}{data.created_at && <TimeHint at={data.created_at} className="experience-time" invalid="未检测" />}</p>
        <p className="ops-prose">{data.report}</p>
      </>}
    </Data>}
  </details>;
}

export function ExperienceEvidence({ item, context, scope }: SourceProps & { item: ProjectExperience }) {
  const retired = item.retirement;
  const memory = item.memory_source;
  const original = memory?.system_receipt ? "系统确认记录" : "原始消息";
  function sourceMessage(label: string, message_id?: string) {
    if (!message_id || !context.onMessageJump) return;
    return <Button type="button" variant="link" onClick={() => context.onMessageJump?.({ ...scope, message_id })}>
      {label}
    </Button>;
  }
  return <>
    <div className="experience-evidence">
      <h3>{item.problem}{item.retired_at && <Badge size="sm" tone="warning">已停用</Badge>}</h3>
      <p className="ops-prose">{item.decision}</p>
      <dl className="experience-range">
        {item.component && <div><dt>适用组件</dt><dd>{item.component}</dd></div>}
        {item.applicable_version && <div><dt>适用版本</dt><dd>{item.applicable_version}</dd></div>}
        {item.conditions && <div className="experience-conditions"><dt>适用或失效条件</dt><dd>{item.conditions}</dd></div>}
      </dl>
      {item.retired_at && <div className="experience-retirement">
        <p className="experience-meta">停用时间 <TimeHint at={item.retired_at} className="experience-time" invalid="未检测" /></p>
        {retired?.replacement_version && <p>替代版本 <span>{retired.replacement_version}</span></p>}
        {sourceMessage("查看停用消息", retired?.retirement_message_id)}
      </div>}
      {item.confirmed_at && <p className="experience-meta">确认时间 <TimeHint at={item.confirmed_at} className="experience-time" invalid="未检测" /></p>}
      {memory && <p className="experience-meta">来自 Bot 记忆 · {original}</p>}
      {context.onMessageJump && (item.original_message_id || item.confirmation_message_id) &&
        <div className="experience-links">
          {sourceMessage("查看" + original, item.original_message_id)}
          {sourceMessage("查看确认消息", item.confirmation_message_id)}
        </div>}
    </div>
    <div className="experience-references">
      {memory && <ExperienceMemory context={context} scope={scope} source={memory} />}
      {item.task_id && item.report_id && <ExperienceReport context={context} scope={scope}
        label="来源报告" task={item.task_id} report={item.report_id} />}
      {retired?.task_id && retired.report_id && <ExperienceReport context={context} scope={scope}
        label="停用报告" task={retired.task_id} report={retired.report_id} />}
      <TechnicalFacts label={item.selected_at ? "收录时间与技术标识" : "查看技术标识"} rows={[
        ["Bot ID", memory?.bot_id], ["记忆 ID", memory?.source_memory_id], ["来源版本", memory?.source_revision],
        ["经验 ID", item.id], ["项目 ID", item.project_id], ["频道 ID", item.channel_id],
        ["收录时间", item.selected_at && <TimeHint at={item.selected_at} className="experience-time" invalid="未检测" />],
        ["确认时间原值", item.confirmed_at], ["停用时间原值", item.retired_at],
        [original + " ID", item.original_message_id], ["确认消息 ID", item.confirmation_message_id],
        ["停用消息 ID", retired?.retirement_message_id], ["来源任务", item.task_id], ["来源报告", item.report_id],
        ["停用任务", retired?.task_id], ["停用报告", retired?.report_id],
      ]} />
    </div>
  </>;
}

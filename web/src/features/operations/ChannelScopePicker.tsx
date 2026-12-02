import type { Channel, Project, Scope, SourceChannel } from "../../api/types";
import { Data, projectPath, Select, usePage, type PanelContext } from "./shared";

const labels = {
  source: { toggle: "从其他频道选择上游任务", project: "来源项目", channel: "来源频道" },
  target: { toggle: "分享给其他频道", project: "目标项目", channel: "目标频道" },
};

export type ChannelSelection = { project?: Project; channel?: Channel };

export function selectedChannelScope(current: Scope, selection?: ChannelSelection): Scope | undefined {
  if (!selection) return current;
  const { project, channel } = selection;
  return project && channel && { project_id: project.id, channel_id: channel.id };
}

export function sourceChannelFields(source: Scope, target: Scope): SourceChannel {
  return source.project_id === target.project_id && source.channel_id === target.channel_id ? {} : {
    source_project_id: source.project_id, source_channel_id: source.channel_id,
  };
}

function withSelection<T extends { id: string }>(items: T[], selected?: T) {
  return selected && !items.some(item => item.id === selected.id) ? [selected, ...items] : items;
}

type PickerProps = {
  context: PanelContext;
  mode: keyof typeof labels;
  selection?: ChannelSelection;
  onChange: (selection?: ChannelSelection) => void;
};

export function ChannelScopePicker({ context, mode, selection, onChange }: PickerProps) {
  return <>
    <label className="ops-check"><input type="checkbox" checked={!!selection}
      onChange={event => onChange(event.currentTarget.checked ? {} : undefined)} />{labels[mode].toggle}</label>
    {selection && <ChannelFields context={context} mode={mode} selection={selection} onChange={onChange} />}
  </>;
}

function ChannelFields({ context, mode, selection: { project, channel }, onChange }: PickerProps & { selection: ChannelSelection }) {
  const projects = usePage<Project>(context, "/api/v1/projects");
  const channels = usePage<Channel>(context, project ? projectPath({ project_id: project.id }) + "/channels" : "");
  const projectOptions = withSelection(projects.data?.items ?? [], project);
  const channelOptions = withSelection(channels.data?.items.filter(item =>
    project?.id !== context.scope?.project_id || item.id !== context.scope?.channel_id) ?? [], channel);
  return <>
    <Select name={`${mode}_project_id`} label={labels[mode].project} selected={project?.id ?? ""}
      options={projectOptions.map(item => [item.id, item.name])} placeholder="选择项目"
      onChange={next => onChange({ project: projectOptions.find(item => item.id === next) })} />
    <Data {...projects}>{projects.controls}</Data>
    {project && <>
      <Select name={`${mode}_channel_id`} label={labels[mode].channel} selected={channel?.id ?? ""}
        options={channelOptions.map(item => [item.id, item.name])} placeholder="选择频道"
        onChange={next => onChange({ project, channel: channelOptions.find(item => item.id === next) })} />
      <Data {...channels}>
        {!channelOptions.length && <p>此页没有可选频道。</p>}
        {channels.controls}
      </Data>
    </>}
  </>;
}

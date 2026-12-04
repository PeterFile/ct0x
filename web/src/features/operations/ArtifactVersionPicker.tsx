import { useState } from "react";
import type { Artifact, ArtifactVersion, Scope } from "../../api/types";
import { channelPath, Data, id, Select, usePage, type PanelContext } from "./shared";

export type ArtifactVersionSelection = { artifact: Artifact; version?: ArtifactVersion };

type Props = {
  context: PanelContext;
  scope?: Scope;
  summary: string;
  selection?: ArtifactVersionSelection;
  onSelect: (selection?: ArtifactVersionSelection) => void;
};

export function ArtifactVersionPicker({ context, scope = context.scope, summary, selection, onSelect }: Props) {
  const [opened, setOpened] = useState(false);
  const path = opened && scope?.channel_id ? channelPath(scope) + "/artifacts" : "";
  const artifacts = usePage<Artifact>(context, path);
  const artifact = selection?.artifact.project_id === scope?.project_id && selection?.artifact.channel_id === scope?.channel_id
    ? selection?.artifact : undefined;
  const versions = usePage<ArtifactVersion>(context, path && artifact ? path + "/" + id(artifact.id) + "/versions" : "");
  const items = (artifacts.data?.items ?? []).filter(item =>
    item.project_id === scope?.project_id && item.channel_id === scope?.channel_id);
  const values = (versions.data?.items ?? []).filter(item => item.artifact_id === artifact?.id);
  const version = artifact && selection?.version?.artifact_id === artifact.id ? selection.version : undefined;
  const artifactOptions = keepSelection(items, artifact);
  const versionOptions = keepSelection(values, version);

  return <details onToggle={event => {
    if (event.currentTarget.open) setOpened(true);
  }}>
    <summary>{summary}</summary>
    {opened && path && <>
      {artifactOptions.length > 0 && <Select label="成果" name="artifact_id" selected={artifact?.id ?? ""}
        placeholder="不附成果" options={artifactOptions.map(item => [item.id, item.name])}
        onChange={value => {
          const next = artifactOptions.find(item => item.id === value);
          onSelect(next ? { artifact: next } : undefined);
        }} />}
      <Data {...artifacts}>
        {!artifactOptions.length && <p>此页没有可选成果。</p>}
        {artifacts.controls}
      </Data>
      {artifact && <>
        {versionOptions.length > 0 && <Select label="固定版本" name="version_id" selected={version?.id ?? ""}
          placeholder="选择固定版本" options={versionOptions.map(item => [item.id, versionLabel(item, artifact)])}
          onChange={value => onSelect({ artifact, version: versionOptions.find(item => item.id === value) })} required />}
        <Data {...versions}>
          {!versionOptions.length && <p>此页没有可选版本。</p>}
          {versions.controls}
        </Data>
      </>}
    </>}
  </details>;
}

function keepSelection<T extends { id: string }>(items: T[], selected?: T) {
  return selected && !items.some(item => item.id === selected.id) ? [selected, ...items] : items;
}

function versionLabel(version: ArtifactVersion, artifact: Artifact) {
  const kind = version.id === artifact.current_version_id ? "当前版本" : version.applied ? "已发布版本" : "冲突版本";
  return `${kind} · ${new Date(version.created_at).toLocaleString("zh-CN")}`;
}

import type { Anchor, ArtifactVersion } from "./preview";

export type Note = {
  id: string;
  revision: number;
  artifact_id: string;
  version_id: string;
  anchor: Anchor;
  body: string;
  state: "draft" | "submitted" | "reported" | "resolved" | "ignored";
  created_at: string;
  updated_at: string;
  version: ArtifactVersion;
  parent_id?: string;
  batch_id?: string;
  part?: number;
  parts?: number;
  result_deleted?: boolean;
  instruction?: string;
  progress?: string;
  reason?: string;
  result_version_id?: string;
  result_run_id?: string;
  report?: string;
  history?: { state: Note["state"]; at: string; body?: string; report?: string; reason?: string }[];
  current_version_id?: string;
};
export type NoteAction = {
  action: "create" | "edit" | "delete" | "submit" | "resolve" | "ignore";
  version_id?: string;
  parent_id?: string;
  anchor?: Anchor;
  body?: string;
  instruction?: string;
  items?: { id: string; revision: number }[];
};

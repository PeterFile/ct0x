import { useState } from "react";
import type { GrantInput, GrantScope, WorkspaceGrant } from "../../api/types";
import { DirectoryField } from "../directories/DirectoryField";
import { Form, id, Select, Submit, value, type ApiRequest, type Write } from "./shared";

type Props = {
  grant?: WorkspaceGrant;
  members: readonly (readonly [string, string])[];
  access: readonly (readonly [GrantScope, string])[];
  path: string;
  read: ApiRequest;
  write: Write;
  onSaved: (grant: WorkspaceGrant) => void;
};

export function WorkspaceGrantForm({ grant, members, access, path, read, write, onSaved }: Props) {
  const [root, setRoot] = useState(grant?.root ?? "");

  async function save(data: FormData) {
    const body: GrantInput = { member_id: value(data, "member_id"), root, scope: value(data, "scope") as GrantScope };
    if (!body.member_id || !root) return;
    const result = await write.send<WorkspaceGrant>(grant ? `${path}/${id(grant.id)}` : path,
      grant ? "PATCH" : "POST", body, grant ? "授权已更新。" : "目录授权已添加。");
    if (result) onSaved(result);
  }

  return <Form onSubmit={save}>
    <Select label="成员" name="member_id" options={members} initial={grant?.member_id ?? (members.length === 1 ? members[0][0] : undefined)} placeholder="选择成员" required />
    <DirectoryField label="目录路径" path={root} initialDirectory={root === grant?.root ? grant?.resolved_root : undefined}
      onSelect={setRoot} read={read} />
    <Select label="访问范围" name="scope" options={access} initial={grant?.scope} />
    {members.length === 0 && <p>请先添加频道成员。</p>}
    <Submit label={grant ? "保存目录授权" : "添加目录授权"} busy={write.busy || !root || members.length === 0} />
  </Form>;
}

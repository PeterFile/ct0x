import { useState } from "react";
import type { FormEvent } from "react";
import { api, errorText, projectPath, request } from "../../api/client";
import type { Channel, ChannelInput, Project, ProjectInput } from "../../api/types";
import { DirectoryField } from "../directories/DirectoryField";

type Props = {
  workspace?: string;
  projects?: Project[];
  channels?: Channel[];
  projectId?: string;
  channelId?: string;
  error?: string;
  onProject: (id: string) => void;
  onChannel: (projectId: string, channelId: string) => void;
  onCreated: (type: "project" | "channel") => void;
};

export function ProjectTree({ workspace, projects, channels, projectId, channelId, error, onProject, onChannel, onCreated }: Props) {
  const [form, setForm] = useState<"folder" | "project" | "channel" | null>(null);
  const [rootPath, setRootPath] = useState("");
  const [failure, setFailure] = useState("");
  const [busy, setBusy] = useState(false);

  async function create(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (busy || !form) return;
    const data = new FormData(event.currentTarget);
    const name = String(data.get("name") ?? "").trim();
    const description = String(data.get("description") ?? "").trim() || undefined;
    if (!name) return setFailure("请输入名称。");
    setFailure("");
    setBusy(true);
    try {
      if (form === "channel" && projectId) {
        const body: ChannelInput = { name, description };
        const channel = await request<Channel>(`${projectPath(projectId)}/channels`, { method: "POST", body });
        onCreated("channel");
        onChannel(projectId, channel.id);
      } else {
        const root_path = form === "folder" ? rootPath : undefined;
        if (form === "folder" && !root_path) return setFailure("请选择本机目录。");
        const body: ProjectInput = { name, description, root_path, default_policy_tier: "chat_only", create_default_channel: true };
        const project = await request<Project>(`${api}/projects`, { method: "POST", body });
        onCreated("project");
        if (project.default_channel_id) onChannel(project.id, project.default_channel_id);
        else onProject(project.id);
      }
      setForm(null);
    } catch (error) {
      setFailure(errorText(error));
    } finally {
      setBusy(false);
    }
  }

  function show(next: typeof form) {
    setFailure("");
    setRootPath("");
    setForm(next);
  }

  return <>
    <header className="im-brand"><span className="brand-mark" aria-hidden="true" /><h1>{workspace ?? "协作工作台"}</h1></header>
    <div className="tree-actions">
      <button onClick={() => show("folder")}>打开已有文件夹</button>
      <button onClick={() => show("project")}>新建项目</button>
    </div>
    <div className="im-tree-body">
      {error && <p role="alert">{error}</p>}
      {form && <form className="ws-form" key={form} onSubmit={create}>
        <h2>{form === "channel" ? "新建频道" : form === "folder" ? "从文件夹新建项目" : "新建项目"}</h2>
        <label>名称<input name="name" required autoFocus /></label>
        {form === "folder" && <DirectoryField label="本机目录路径" path={rootPath} onSelect={setRootPath} />}
        <label>简介<input name="description" /></label>
        {form !== "channel" && <small>默认仅聊天，无目录读取或写入授权。</small>}
        <div className="button-row"><button disabled={busy || (form === "folder" && !rootPath)}>创建</button><button type="button" onClick={() => show(null)}>关闭</button></div>
        {failure && <p role="alert">{failure}</p>}
      </form>}
      <nav aria-label="项目与频道" className="project-tree">
        {projects?.map(project => <div key={project.id} className="project-branch">
          <button className="tree-project" aria-expanded={project.id === projectId} onClick={() => onProject(project.id)}>{project.name}</button>
          {project.id === projectId && <div className="tree-channels">
            {channels?.map(channel => <button key={channel.id} className="tree-channel" aria-current={channel.id === channelId ? "page" : undefined} onClick={() => onChannel(project.id, channel.id)}><span aria-hidden="true"># </span>{channel.name}</button>)}
            <button className="tree-add" onClick={() => show("channel")}>＋ 新建频道</button>
          </div>}
        </div>)}
        {projects?.length === 0 && !form && <p className="muted">暂无项目</p>}
      </nav>
    </div>
  </>;
}

import { useState } from "react";
import { useCatalog } from "../../api/queries";
import type { ChannelTodo } from "../../api/types";
import { Icon } from "../../Icon";
import { statusTone } from "../../ui/format";
import { taskStates } from "../operations/task-status";
import "./channel-todos.css";

type Props = { path: string; revision: number; onOpenTask: (id: string) => void };

export function ChannelTodos({ path, revision, onOpenTask }: Props) {
  const [open, setOpen] = useState(false);
  const { data, error } = useCatalog<ChannelTodo>(open ? path + "/todos" : "", revision);
  return <div className="channel-todos" data-open={open}>
    <button type="button" className="button-ghost channel-todos-toggle" aria-label="频道待办" aria-expanded={open} onClick={() => setOpen(!open)}>
      <Icon name="down" size={14} />
      <span className="channel-todos-title">频道待办</span>
      {open && data && data.length > 0 && <span className="channel-todos-count">{data.length}</span>}
    </button>
    {open && <div className="channel-todos-body">
      {error ? <p role="alert">{error}</p> : !data ? <p>正在读取待办…</p> : !data.length ?
        <p>暂无待办。可以在主频道告诉接话人要记下什么。</p> :
        <ul>{data.map(item => {
          const task = item.task_id;
          return <li key={item.id} data-done={item.done}>
            {task && item.status ? <button type="button" onClick={() => onOpenTask(task)}>
              <span className="channel-todos-item-title">{item.title}</span>
              <small className="ui-badge" data-tone={statusTone(item.status)}>{taskStates[item.status]}</small>
            </button> : <>
              <span className="channel-todos-item-title">{item.title}</span>
              <small className="ui-badge" data-tone={item.done ? "success" : "neutral"}>{item.done ? "已完成" : "待办"}</small>
            </>}
          </li>;
        })}</ul>}
    </div>}
  </div>;
}

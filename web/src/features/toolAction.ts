import { t } from "../i18n/ui";
import { publicTool, type LiveTool } from "../api/liveActivity";

const actions = { read: "读取文件", write: "写入文件", edit: "编辑文件", command: "运行命令", connector: "调用连接器", tool: "调用工具" } as const;
const toolActions = new Map(Object.entries({
  read: "读取文件", read_file: "读取文件", write: "写入文件", edit: "编辑文件", multiedit: "编辑文件", notebookedit: "编辑笔记本",
  grep: "搜索文本", rg: "搜索文本", find: "查找文件", glob: "查找文件", ls: "查看目录", cat: "读取内容",
  head: "读取开头", sed: "处理文本", sleep: "暂停执行",
  "git diff": "查看改动", "git status": "检查工作区", "git fetch": "获取远程更新",
  "go test": "运行测试", "npm test": "运行测试", "pnpm test": "运行测试", "cargo test": "运行测试",
  "go build": "构建项目", "go vet": "静态检查", "npm run": "执行脚本", "pnpm run": "执行脚本", "cargo build": "构建项目",
} as const));

function knownAction(tool: LiveTool) {
  const key = tool.kind === "command" ? tool.summary : tool.name?.toLowerCase();
  return toolActions.get(key ?? "");
}

export function recordedToolAction(tool: LiveTool) {
  if (tool.source === "platform" && tool.operation) {
    const { index, kind, state, source, operation } = tool;
    return publicTool({ index, kind, state, source, operation }).name;
  }
  if (Object.hasOwn(actions, tool.kind)) return t(knownAction(tool) ?? actions[tool.kind]);
}

export function toolAction(tool: LiveTool) {
  const action = knownAction(tool);
  const fallback = t(actions[tool.kind]);
  const name = action ? t(action) : tool.name && (tool.operation || !/^[a-z][\w.]*$/i.test(tool.name)) ? tool.name : fallback;
  const detail = tool.summary || (name === fallback && tool.name !== name ? tool.name : undefined);
  return { name, detail };
}

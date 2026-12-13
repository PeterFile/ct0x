import { createHash } from "node:crypto";
import { readFileSync, writeFileSync } from "node:fs";
import {
  createBashToolDefinition,
  createEditToolDefinition,
  createReadToolDefinition,
  createWriteToolDefinition,
  type BashOperations,
  type ExtensionAPI,
} from "@earendil-works/pi-coding-agent";

type Event = {
  v: number;
  id: number;
  kind: "chunk" | "end";
  seq?: number;
  data?: string;
  mime?: string;
  exitCode?: number;
  error?: string;
  truncated?: boolean;
};

export default function (pi: ExtensionAPI) {
  const endpoint = new URL(process.env.AW_PI_NATIVE_URL ?? "");
  const binding = process.env.AW_PI_NATIVE_TOKEN_FILE;
  if (!binding || endpoint.protocol !== "http:" || endpoint.hostname !== "127.0.0.1" ||
      !endpoint.port || endpoint.pathname !== "/v1/pi-native/operation" ||
      endpoint.search || endpoint.hash || endpoint.username || endpoint.password) {
    throw new Error("缺少 Pi 执行端绑定");
  }
  const token = readFileSync(binding, "utf8");
  if (!/^[0-9a-f]{64}$/.test(token)) throw new Error("Pi 执行端绑定无效");

  const invoke = async (op: string, args: object, signal?: AbortSignal, onData?: (data: Buffer) => void): Promise<Event> => {
    const response = await fetch(endpoint, {
      method: "POST",
      redirect: "error",
      signal,
      headers: { "Authorization": `Bearer ${token}`, "Content-Type": "application/json" },
      body: JSON.stringify({ op, ...args }),
    });
    if (!response.ok || !response.body) throw new Error("Pi 执行端不可用");
    const stream = response.body.getReader();
    const decoder = new TextDecoder();
    let unmatched = "", id = 0, seq = 0;
    try {
      for (;;) {
        const read = await stream.read();
        if (read.done) break;
        unmatched += decoder.decode(read.value, { stream: true });
        if (unmatched.length > (16 << 20)) throw new Error("Pi 工具回执超过限制");
        for (let newline = unmatched.indexOf("\n"); newline !== -1; newline = unmatched.indexOf("\n")) {
          const row = JSON.parse(unmatched.slice(0, newline)) as Event;
          unmatched = unmatched.slice(newline + 1);
          if (row.v !== 1 || !Number.isSafeInteger(row.id) || row.id <= 0 || (id !== 0 && row.id !== id)) {
            throw new Error("Pi 工具回执无效");
          }
          id = row.id;
          if (row.kind === "chunk" && onData && row.seq === ++seq && typeof row.data === "string") {
            onData(Buffer.from(row.data, "base64"));
          } else if (row.kind === "end") {
            if (row.error) throw new Error(row.error);
            if (row.truncated && onData) onData(Buffer.from("\n[执行端已截断过长输出]\n"));
            return row;
          } else {
            throw new Error("Pi 工具回执无效");
          }
        }
      }
      throw new Error("Pi 执行端没有返回完整结果");
    } finally {
      await stream.cancel().catch(() => {});
    }
  };

  const readFile = async (path: string) => Buffer.from((await invoke("read", { path })).data ?? "", "base64");
  const readAccess = async (path: string) => { await invoke("read-access", { path }); };
  const writeFile = async (path: string, content: string) => {
    await invoke("write", { path, data: Buffer.from(content).toString("base64") });
  };
  const bash: BashOperations = {
    async exec(command, cwd, { onData, signal, timeout }) {
      const timeoutMs = timeout === undefined ? undefined : Math.ceil(timeout * 1000);
      const result = await invoke("bash", { command, cwd, timeoutMs }, signal, onData);
      return { exitCode: typeof result.exitCode === "number" ? result.exitCode : null };
    },
  };
  const cwd = process.cwd();
  const readOnly = process.env.AW_PI_NATIVE_READ_ONLY === "1";
  const questions = process.argv.includes("--aw-questions");
  pi.registerTool(createReadToolDefinition(cwd, {
    operations: { readFile, access: readAccess, detectImageMimeType: async (path) => (await invoke("mime", { path })).mime },
  }));
  if (!readOnly) {
    pi.registerTool(createEditToolDefinition(cwd, {
      operations: { readFile, writeFile, access: async (path) => { await invoke("edit-access", { path }); } },
    }));
    pi.registerTool(createWriteToolDefinition(cwd, {
      operations: { writeFile, mkdir: async (path) => { await invoke("mkdir", { path }); } },
    }));
  }
  pi.registerTool(createBashToolDefinition(cwd, { operations: bash, exposeSessionEnvironment: false }));
  const applyNativeActiveTools = () => {
    if (!readOnly) return;
    const allowed = new Set(["read", "bash"]);
    if (questions) allowed.add("aw_ask_user");
    pi.setActiveTools(pi.getActiveTools().filter(name => allowed.has(name) || name.startsWith("mcp__aw_member__")));
  };
  pi.on("session_start", applyNativeActiveTools);
  pi.registerCommand("aw-pi-native-tools", {
    description: "检查原生执行工具绑定",
    handler: async () => {
      applyNativeActiveTools();
      const active = pi.getActiveTools().filter(name => !name.startsWith("mcp__aw_member__"));
      const expected = readOnly ? ["read", "bash"] : ["read", "write", "edit", "bash"];
      if (questions) expected.push("aw_ask_user");
      if (active.length !== expected.length || !expected.every(name => active.includes(name))) {
        throw new Error("Pi 原生工具目录不匹配");
      }
      const sources = new Map(pi.getAllTools().map(tool => [tool.name, tool.sourceInfo?.source]));
      if (!active.every(name => sources.get(name) === "cli")) {
        throw new Error("Pi 原生工具未全部绑定隔离执行端");
      }
      const ack = process.env.AW_PI_NATIVE_ACK_FILE;
      if (!ack || !ack.startsWith("/")) throw new Error("缺少 Pi 原生执行核验文件");
      writeFileSync(ack, createHash("sha256").update(token).digest("hex"), { mode: 0o600, flag: "wx" });
    },
  });
  pi.on("user_bash", () => ({ operations: bash }));
}

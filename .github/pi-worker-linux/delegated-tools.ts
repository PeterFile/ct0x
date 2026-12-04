import {
  createBashToolDefinition,
  createEditToolDefinition,
  createReadToolDefinition,
  createWriteToolDefinition,
  type BashOperations,
  type ExtensionAPI,
} from "@earendil-works/pi-coding-agent";

export default function (pi: ExtensionAPI) {
  const broker = process.env.FIXTURE_WORKER_URL!;
  const token = process.env.FIXTURE_WORKER_TOKEN!;
  const cwd = process.cwd();
  const call = async (op: string, params: object, signal?: AbortSignal) => {
    const reply = await fetch(broker, {
      method: "POST", signal,
      headers: { "Authorization": `Bearer ${token}`, "Content-Type": "application/json" },
      body: JSON.stringify({ op, ...params }),
    });
    const data = await reply.json();
    if (!reply.ok || data.error) throw new Error(data.error || "Worker unavailable");
    return data;
  };
  const readFile = async (path: string) => Buffer.from((await call("read", { path })).data, "base64");
  const check = async (path: string) => { await call("read-access", { path }); };
  const writeFile = async (path: string, content: string) => { await call("write", { path, content }); };
  const bash: BashOperations = {
    async exec(command, cwd, { onData, signal }) {
      const reply = await call("bash", { command, cwd }, signal);
      onData(Buffer.from(reply.output));
      return { exitCode: reply.exitCode };
    },
  };
  pi.registerTool(createReadToolDefinition(cwd, { operations: { readFile, access: check } }));
  pi.registerTool(createWriteToolDefinition(cwd, { operations: {
    writeFile, mkdir: async (path) => { await call("mkdir", { path }); },
  } }));
  pi.registerTool(createEditToolDefinition(cwd, { operations: {
    readFile, writeFile, access: async (path) => { await call("edit-access", { path }); },
  } }));
  pi.registerTool(createBashToolDefinition(cwd, { operations: bash, exposeSessionEnvironment: false }));
  pi.on("user_bash", () => ({ operations: bash }));
}

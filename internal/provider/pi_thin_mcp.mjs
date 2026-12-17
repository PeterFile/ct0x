import { Type } from "typebox";
import Value from "typebox/value";
import { createHash } from "node:crypto";
import { readFileSync, writeFileSync } from "node:fs";

export default function (pi) {
  const applyPromptCache = (event) => {
    let binding;
    try {
      binding = JSON.parse(readFileSync(new URL("./prompt-cache-binding.json", import.meta.url), "utf8"));
    } catch {
      return;
    }
    if (typeof binding?.key !== "string" || !binding.key || typeof binding.nonce !== "string" || !binding.nonce) {
      return;
    }
    const payload = event.payload;
    const next = payload && typeof payload === "object" && !Array.isArray(payload) &&
      Object.hasOwn(payload, "prompt_cache_key") && typeof payload.prompt_cache_key === "string"
      ? { ...payload, prompt_cache_key: binding.key }
      : undefined;
    try {
      const proof = next ? "./prompt-cache-applied" : "./prompt-cache-unchanged";
      writeFileSync(new URL(proof, import.meta.url), binding.nonce, { mode: 0o600, flag: "wx" });
    } catch {}
    return next;
  };
  try {
    pi.on("before_provider_request", applyPromptCache);
  } catch {}
  pi.registerFlag("aw-questions", { type: "boolean", default: false, description: "Allow user questions for this turn" });
  pi.on("session_start", () => {
    if (!pi.getFlag("aw-questions")) return;
    const question = Type.Object({
      method: Type.String({ enum: ["select", "confirm", "input", "editor"] }),
      question: Type.String(),
      options: Type.Optional(Type.Array(Type.Object({
        label: Type.String(),
        impact: Type.Optional(Type.String()),
        recommended_reason: Type.Optional(Type.String()),
      }, { additionalProperties: false }))),
    }, { additionalProperties: false });
    pi.registerTool({
      name: "aw_ask_user",
      label: "询问用户",
      description: "",
      executionMode: "sequential",
      parameters: Type.Object({}, { additionalProperties: true }),
      async execute(id, args, signal, _, ctx) {
        if (Object.keys(args).length === 0) {
          try {
            const text = readFileSync(new URL("./aw_ask_user.md", import.meta.url), "utf8");
            return { content: [{ type: "text", text }] };
          } catch {
            throw new Error("无法读取提问用法");
          }
        }
        if (!Value.Check(question, args)) throw new Error("提问参数无效");
        const { method, options } = args;
        const title = "aw:" + ctx.sessionManager.getSessionId() + ":" + id;
        let reply;
        if (method === "select") {
          reply = await ctx.ui.select(title, options.map(option => option.label), { signal });
        } else if (method === "confirm") {
          const yes = await ctx.ui.confirm(title, "普通问答", { signal });
          if (!signal?.aborted) reply = await ctx.ui.input(title + ":" + yes, "", { signal });
        } else if (method === "input") {
          reply = await ctx.ui.input(title, "", { signal });
        } else if (method === "editor") {
          reply = await ctx.ui.editor(title, "");
        }
        if (signal?.aborted || reply === undefined) throw new Error("本轮提问已取消");
        return { content: [{ type: "text", text: reply }] };
      },
    });
  });
  const url = process.env.AW_MEMBER_MCP_URL;
  const binding = process.env.AW_MEMBER_MCP_BINDING_FILE;
  if (!url && !binding) {
    return;
  }
  if (!url || !binding) {
    throw new Error("缺少成员工具会话配置");
  }
  const endpoint = new URL(url);
  const loopback = /^127\.\d+\.\d+\.\d+$/.test(endpoint.hostname) || endpoint.hostname === "[::1]";
  const memberURL = "http://" + endpoint.hostname + ":" + (endpoint.port || "80") + "/api/v1/member-tools/mcp";
  if (!loopback || endpoint.port === "0" || url !== memberURL) {
    throw new Error("成员工具地址无效");
  }
  const register = () => {
    const current = readFileSync(binding, "utf8");
    if (!current || /[\r\n\0]/.test(current)) {
      throw new Error("成员工具凭据无效");
    }
    pi.registerMcpServer("aw_member", {
      url,
      headers: {
        Authorization: "Bearer " + current,
      },
      exposure: "direct",
      enabled: true,
      timeout: 30,
    });
    return current;
  };
  pi.registerCommand("aw-member-rebind", {
    description: "Refresh member tools for this turn",
    handler: async () => {
      const deadline = Date.now() + 3000;
      const awaitCatalog = async (present) => {
        while (pi.getActiveTools().some(name => name.startsWith("mcp__aw_member__")) !== present) {
          if (Date.now() >= deadline) {
            throw new Error("成员工具目录未就绪");
          }
          await new Promise(resolve => setTimeout(resolve, 25));
        }
      };
      pi.unregisterMcpServer("aw_member");
      await awaitCatalog(false);
      const current = register();
      await awaitCatalog(true);
      writeFileSync(new URL("./member-binding.ack", import.meta.url),
        createHash("sha256").update(current).digest("hex"), { mode: 0o600, flag: "wx" });
    },
  });
}

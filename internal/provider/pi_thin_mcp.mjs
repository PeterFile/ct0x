import { Type } from "typebox";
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
  pi.registerFlag("aw-questions", { type: "boolean", default: false, description: "允许本轮向用户提问" });
  pi.on("session_start", () => {
    if (!pi.getFlag("aw-questions")) return;
    pi.registerTool({
      name: "aw_ask_user",
      label: "询问用户",
      description: "仅在需要用户取舍时问一个普通问题。select 给出选项、影响和推荐理由，confirm 询问是非，input 或 editor 征询文字。不要索要秘密或申请权限。多选或多题用 propose_task_decision。",
      executionMode: "sequential",
      parameters: Type.Object({
        method: Type.String({ enum: ["select", "confirm", "input", "editor"] }),
        question: Type.String(),
        options: Type.Optional(Type.Array(Type.Object({
          label: Type.String(),
          impact: Type.Optional(Type.String()),
          recommended_reason: Type.Optional(Type.String()),
        }, { additionalProperties: false }))),
      }, { additionalProperties: false }),
      async execute(id, { method, options }, signal, _, ctx) {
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
  const memberTool = name => name.startsWith("mcp__aw_member__") || (pi.getFlag("aw-questions") && name === "aw_ask_user");
  if (!process.env.AW_PI_NATIVE_URL) {
    const restrictToMemberMCP = () => {
      pi.setActiveTools(pi.getActiveTools().filter(memberTool));
    };
    try {
      pi.on("session_start", restrictToMemberMCP);
    } catch {}
    pi.registerCommand("aw-member-rebind-restrict", { description: "internal", handler: async () => { restrictToMemberMCP(); } });
  }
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
    description: "刷新本轮成员工具",
    handler: async () => {
      const deadline = Date.now() + 3000;
      const awaitCatalog = async (present) => {
        while (pi.getActiveTools().includes("mcp__aw_member__list_members") !== present) {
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
      if (!process.env.AW_PI_NATIVE_URL) {
        pi.setActiveTools(pi.getActiveTools().filter(memberTool));
        if (!pi.getActiveTools().every(memberTool)) {
          throw new Error("普通会话不能暴露本地内置工具");
        }
      }
      writeFileSync(new URL("./member-binding.ack", import.meta.url),
        createHash("sha256").update(current).digest("hex"), { mode: 0o600, flag: "wx" });
    },
  });
}

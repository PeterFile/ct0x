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
  if (!process.env.AW_PI_NATIVE_URL) {
    const restrictToMemberMCP = () => {
      pi.setActiveTools(pi.getActiveTools().filter(name => name.startsWith("mcp__aw_member__")));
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
        pi.setActiveTools(pi.getActiveTools().filter(name => name.startsWith("mcp__aw_member__")));
        if (!pi.getActiveTools().every(name => name.startsWith("mcp__aw_member__"))) {
          throw new Error("普通会话不能暴露本地内置工具");
        }
      }
      writeFileSync(new URL("./member-binding.ack", import.meta.url),
        createHash("sha256").update(current).digest("hex"), { mode: 0o600, flag: "wx" });
    },
  });
}

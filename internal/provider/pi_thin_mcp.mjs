import { createHash } from "node:crypto";
import { readFileSync, writeFileSync } from "node:fs";

export default function (pi) {
  const url = process.env.AW_MEMBER_MCP_URL;
  const token = process.env.AW_MEMBER_MCP_TOKEN;
  const binding = process.env.AW_MEMBER_MCP_BINDING_FILE;
  if (!url && !token && !binding) {
    return;
  }
  if (!url || (!token && !binding)) {
    throw new Error("缺少成员工具会话配置");
  }
  const endpoint = new URL(url);
  const loopback = endpoint.hostname.startsWith("127.") || endpoint.hostname === "[::1]";
  if (endpoint.protocol !== "http:" || !loopback) {
    throw new Error("成员工具地址必须位于本机");
  }
  const register = () => {
    const current = binding ? readFileSync(binding, "utf8") : token;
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
  register();
  if (!binding) {
    return;
  }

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
      writeFileSync(new URL("./member-binding.ack", import.meta.url),
        createHash("sha256").update(current).digest("hex"), { mode: 0o600, flag: "wx" });
    },
  });
}

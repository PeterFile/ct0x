export default function (pi) {
  const url = process.env.AW_MEMBER_MCP_URL;
  const token = process.env.AW_MEMBER_MCP_TOKEN;
  if (!url && !token) {
    return;
  }
  if (!url || !token) {
    throw new Error("缺少成员工具会话配置");
  }
  const endpoint = new URL(url);
  const loopback = endpoint.hostname.startsWith("127.") || endpoint.hostname === "[::1]";
  if (endpoint.protocol !== "http:" || !loopback) {
    throw new Error("成员工具地址必须位于本机");
  }
  pi.registerMcpServer("aw_member", {
    url,
    headers: {
      Authorization: `Bearer ${token}`,
    },
    exposure: "direct",
    enabled: true,
    timeout: 30,
  });
}

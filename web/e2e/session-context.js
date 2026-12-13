async page => {
  page.setDefaultTimeout(10000);
  await page.setViewportSize({ width: 1440, height: 900 });
  const button = name => page.getByRole("button", { name, exact: true });
  await button("测试").click();
  await button("群").click();
  await page.getByLabel("更多", { exact: true }).click();
  const detail = page.waitForResponse(r => r.request().method() === "GET" && /\/sessions\/[^/]+\/context$/.test(new URL(r.url()).pathname));
  await button("会话").click();
  const data = await (await detail).json();
  if (data.window?.latest_tokens !== 13000 || data.items?.[0]?.before?.latest_tokens !== 42000 || data.items[0].first_after?.latest_tokens !== 13000) {
    throw new Error("窗口和压缩记录与运行回执不符");
  }
  const panel = page.getByRole("region", { name: "会话", exact: true });
  const window = panel.getByRole("region", { name: "上下文占用" });
  const history = panel.getByRole("region", { name: "压缩历史" });
  await window.getByText("13%", { exact: true }).waitFor();
  await window.getByText("估算", { exact: true }).waitFor();
  await history.getByText("42,000", { exact: true }).waitFor();
  await history.getByText("13,000", { exact: true }).waitFor();
  if ((await panel.innerText()).includes("812,345")) throw new Error("累计用量不应计作当前窗口");
  await page.screenshot({ path: "session-desktop.png" });
  await page.setViewportSize({ width: 390, height: 844 });
  await button("请求压缩会话").waitFor();
  if (await panel.evaluate(node => node.scrollWidth > node.clientWidth)) throw new Error("会话页横向溢出");
  await page.screenshot({ path: "session-mobile.png" });
  const request = page.waitForResponse(r => r.request().method() === "POST" && r.url().endsWith("/compact"));
  await button("请求压缩会话").click();
  if (!(await request).ok()) throw new Error("手动压缩请求失败");
  await history.getByRole("listitem").nth(1).waitFor();
  await history.getByRole("listitem").first().getByText("已完成", { exact: true }).waitFor();
  await window.getByText("暂无可核对的上下文回执").waitFor();
  if ((await panel.innerText()).includes("等待回执")) throw new Error("压缩已完成后仍显示等待回执");
  await page.screenshot({ path: "session-after.png" });
  return "session-context-e2e passed";
}

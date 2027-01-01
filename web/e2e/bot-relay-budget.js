async page => {
  page.setDefaultTimeout(15000);
  const button = (area, name) => area.getByRole("button", { name, exact: true });
  const actions = [];
  const failures = [];
  const diagnostics = [];
  page.on("response", res => {
    if (res.status() >= 400) failures.push([res.status(), new URL(res.url()).pathname]);
  });
  page.on("console", msg => {
    if (msg.type() === "error" || msg.type() === "warning") diagnostics.push(msg.text());
  });
  page.on("pageerror", () => diagnostics.push("pageerror"));
  page.on("request", req => {
    if (req.method() === "POST" && new URL(req.url()).pathname.includes("/relays/")) {
      actions.push(req.postDataJSON().action);
    }
  });
  await page.setViewportSize({ width: 1440, height: 900 });
  await button(page.getByRole("group", { name: "会话导航" }), "Bot").click();
  await button(page.locator("#project-list"), "小云").click();
  const plan = page.getByRole("region", { name: "接力分工", exact: true });
  await button(plan, "查看 Bot 小圆").waitFor();
  await plan.getByText("仅发送这一步的文字，不共享文件或其他私聊。", { exact: true }).waitFor();
  if (await plan.locator(".bot-relay-words").textContent() !== "核对预算与表格") throw Error("收件内容有误");
  const decide = async (name, shot) => {
    const control = button(plan, name);
    await control.click({ trial: true });
    if (!await control.evaluate(el => {
      const r = el.getBoundingClientRect();
      return r.left >= 0 && r.right <= innerWidth && r.top >= 0 && r.bottom <= innerHeight &&
        el.contains(document.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2)) &&
        document.documentElement.scrollWidth <= innerWidth;
    })) throw Error("接力操作遮挡或出界");
    await page.screenshot({ path: shot + ".png", animations: "disabled" });
    const answer = page.waitForResponse(r => r.request().method() === "POST" && new URL(r.url()).pathname.includes("/relays/"));
    await control.click();
    return answer;
  };
  const denied = await decide("确认接力", "review");
  const path = new URL(denied.url()).pathname;
  if (!/^\/api\/v1\/direct-chats\/[a-z0-9_-]+\/relays\/[a-z0-9_-]+$/i.test(path) ||
      denied.status() !== 412 || (await denied.json()).error?.code !== "precondition_failed") throw Error("未明确拒绝");
  await plan.getByText("分工不可用", { exact: true }).waitFor();
  if (await button(plan, "确认接力").count() || await button(plan, "核对原回执").count()) throw Error("明确拒绝被当作未知或继续确认");
  await page.setViewportSize({ width: 390, height: 844 });
  const cancelled = await decide("取消接力", "rejected-mobile");
  const receipt = await cancelled.json();
  if (new URL(cancelled.url()).pathname !== path || !cancelled.ok() || receipt.state !== "dismissed" ||
      receipt.id !== path.split("/").at(-1)) throw Error("不是原申请的取消回执");
  await plan.getByText("已取消接力", { exact: true }).waitFor();
  await page.reload();
  await plan.getByText("已取消接力", { exact: true }).waitFor();
  if (actions.join(",") !== "confirm,dismiss") throw Error("审批或取消次数错误");
  if (failures.length !== 1 || failures[0][0] !== 412 || failures[0][1] !== path ||
      diagnostics.length !== 1 || !diagnostics[0].includes("412 (Precondition Failed)")) throw Error("除原审批被拒外出现异常");
  return { result: "bot-relay-budget-e2e passed", id: receipt.id, actions, path };
}

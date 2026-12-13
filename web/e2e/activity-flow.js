async page => {
  page.setDefaultTimeout(8000);
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.getByRole("button", { name: "测试", exact: true }).click();
  await page.getByRole("button", { name: "群", exact: true }).click();
  const input = page.getByRole("textbox", { name: "消息", exact: true });
  const timeline = page.getByRole("region", { name: "消息时间线" });
  const running = page.getByRole("region", { name: "当前运行" });
  const progress = page.getByRole("region", { name: "回复进度" });
  const developer = progress.getByRole("group", { name: "导出开发", exact: true });
  const stop = developer.getByRole("button", { name: "停止运行", exact: true });
  const prompt = "请检查新版 CSV 的列名。";
  const original = timeline.getByText(prompt, { exact: true });
  const draft = "空文件也要保留表头。";
  const messageY = {};

  async function fixture(action) {
    const status = await page.evaluate(async action => (await fetch("/__fixture/" + action, { method: "POST" })).status, action);
    if (status !== 204) throw new Error(`夹具操作 ${action} 返回 ${status}`);
  }

  async function capture(stage, ordered, status) {
    messageY[stage] = {};
    for (const [view, width, height] of [["desktop", 1440, 900], ["mobile", 390, 844]]) {
      await page.setViewportSize({ width, height });
      await input.waitFor();
      if (status) await developer.getByText(status, { exact: true }).waitFor();
      const controls = await progress.allInnerTexts();
      if (status) {
        if ((await timeline.innerText()).includes(status)) throw new Error(`${stage} 回复进度重复占据了消息行`);
        if (controls.length !== 1 || controls[0].split(status).length !== 2) throw new Error(`${stage} 回复进度缺失或重复`);
      }
      const text = status === "正在思考" ? controls[0] : await running.innerText();
      let previous = -1;
      for (const item of ordered) {
        const index = text.indexOf(item);
        if (index <= previous || text.lastIndexOf(item) !== index) throw new Error(`${stage} 缺失、重复或乱序：${item}\n${text}`);
        previous = index;
      }
      if (text.includes("private-") || controls.some(line => line.includes("private-"))) throw new Error("运行中显示了内部工具标识");
      if (await original.count() !== 1) throw new Error(`${stage} 原消息缺失或重复`);
      if (!(await input.isEditable()) || await input.inputValue() !== draft) throw new Error(`${stage} 输入框不可用或草稿丢失`);
      if (await page.evaluate(() => document.documentElement.scrollWidth > window.innerWidth)) throw new Error(`${stage} 页面横向溢出`);
      messageY[stage][view] = (await original.boundingBox()).y;
      await page.screenshot({ path: `${view}/${stage}.png` });
    }
  }

  async function advance(stage, expected, ordered, status) {
    await fixture("advance");
    await running.getByText(expected, { exact: true }).waitFor();
    await capture(stage, ordered, status);
  }

  await input.fill(prompt);
  await input.press("Enter");
  await original.waitFor();
  await developer.getByText("导出开发", { exact: true }).waitFor();
  await developer.getByText("正在思考", { exact: true }).waitFor();
  if (await running.count() || !await stop.isEnabled()) throw new Error("思考期间出现独立消息或无法停止");
  const avatar = developer.getByRole("img", { name: "导出开发 · 正在思考" });
  await page.emulateMedia({ reducedMotion: "no-preference" });
  await avatar.waitFor();
  const isMoving = () => avatar.evaluate(node => node.getAnimations({ subtree: true }).length > 0);
  if (!await isMoving()) throw new Error("思考头像未播放");
  await page.emulateMedia({ reducedMotion: "reduce" });
  if (await isMoving()) throw new Error("减少动效时仍播放头像动画");
  await page.emulateMedia({ reducedMotion: null });
  await page.getByRole("button", { name: "成员", exact: true }).click();
  const panel = page.getByRole("complementary", { name: "频道详情" });
  const face = panel.getByRole("button", { name: /^成员头像 导出开发/ });
  await face.hover();
  if (!await face.evaluate(node => getComputedStyle(node, "::after").content.includes("正在思考"))) throw new Error("悬停未显示当前动作");
  await page.screenshot({ path: "desktop/avatar-thinking.png" });
  await face.press("Enter");
  const menu = page.getByRole("menu", { name: /^导出开发/ });
  await menu.getByText("正在思考", { exact: true }).waitFor();
  await menu.getByRole("group", { name: "当前运行" }).getByText(prompt, { exact: true }).waitFor();
  await menu.getByRole("menuitem", { name: "用量 · " + prompt }).waitFor();
  await page.screenshot({ path: "desktop/member-work.png" });
  await page.keyboard.press("Escape");
  await input.hover();
  if (!await face.evaluate(node => node === document.activeElement && getComputedStyle(node, "::after").content.includes("正在思考"))) {
    throw new Error("键盘聚焦头像时未显示当前动作");
  }
  await panel.getByRole("button", { name: "关闭详情" }).click();
  await page.setViewportSize({ width: 390, height: 844 });
  await avatar.click();
  await menu.getByText(prompt, { exact: true }).waitFor();
  const bounds = await menu.boundingBox();
  if (!bounds || bounds.x < 0 || bounds.x + bounds.width > 390 || bounds.y < 0 || bounds.y + bounds.height > 844) {
    throw new Error("窄屏成员面板超出可视范围");
  }
  await page.screenshot({ path: "mobile/member-work.png" });
  await menu.getByRole("menuitem", { name: "关闭成员资料" }).click();
  await input.fill(draft);
  await capture("01-thinking", ["导出开发", "正在思考"], "正在思考");
  await advance("02-first-character", "我", ["导出开发", "我"], "正在回复");
  await running.getByRole("img", { name: "导出开发 · 正在回复" }).waitFor();
  const introduction = "我先核对表头。";
  await advance("03-first-sentence", introduction, [introduction]);

  const sample = [introduction, "读取样例", "导出样例.csv"];
  await advance("04-tool-pending", "等待执行", [...sample, "等待执行"]);
  await advance("05-tool-running", "进行中", [...sample, "进行中"]);
  await developer.getByRole("img", { name: /正在执行 · 读取样例/ }).waitFor();
  await advance("06-tool-succeeded", "已完成", [...sample, "已完成"]);
  const group = "已完成 2 项工具操作";
  const summary = running.getByText(group, { exact: true });
  await advance("07-tools-grouped", group, [introduction, group]);
  const headers = running.getByText("旧版表头.csv", { exact: true });
  if (await headers.isVisible()) throw new Error("连续成功的工具未折叠");
  await summary.press("Enter");
  await headers.waitFor();
  await capture("08-tools-expanded", [...sample, "核对列名", "旧版表头.csv"]);
  await summary.press("Enter");
  await headers.waitFor({ state: "hidden" });

  const tools = [introduction, group, "运行测试", "go test ./..."];
  await advance("09-tool-failed", "失败", [...tools, "失败"]);
  const continued = [...tools, "表头一致，测试未通过。"];
  await advance("10-continued", "表头一致，测试未通过。", continued);
  await fixture("disconnect-events");
  const offline = page.getByText("连接中断，正在重连", { exact: true });
  await offline.waitFor();
  await developer.getByRole("img", { name: /连接中断，当前动作未知/ }).waitFor();
  if (await stop.isEnabled()) throw new Error("断线时仍可停止运行");
  await capture("11-disconnected", continued);
  await fixture("advance");
  const reconnected = page.waitForResponse(response => {
    const url = new URL(response.url());
    return url.pathname === "/api/v1/events" && url.searchParams.get("after") && response.status() === 200;
  });
  await fixture("reconnect-events");
  await reconnected;
  await offline.waitFor({ state: "hidden" });
  const extra = "我会排查失败原因。";
  await running.getByText(extra).waitFor();
  await running.getByText("失败", { exact: true }).waitFor();
  await capture("12-reconnected", [...continued, extra]);

  const cancellation = page.waitForResponse("**/attempts/*/cancel");
  await stop.click();
  const answer = await cancellation;
  if (answer.status() !== 202 || (await answer.json()).state !== "cancel_requested") throw new Error("停止请求未确认");
  const pending = developer.getByText("等待停止回执", { exact: true });
  await pending.waitFor();
  await developer.getByRole("img", { name: /等待停止回执/ }).waitFor();
  if (await page.getByText(/已停止/).count()) throw new Error("终态回执前已显示停止");
  await capture("13-waiting-receipt", [...continued, extra], "等待停止回执");
  const stopped = "已停止，未完成的回复未发送";
  await advance("14-stopped", stopped, ["运行测试", "go test ./...", "失败", stopped]);
  for (const text of [introduction, "表头一致，测试未通过。", extra]) {
    if (await timeline.getByText(text).count()) throw new Error("停止后仍显示临时文字");
  }
  if (await pending.isVisible() || await stop.isVisible()) throw new Error("停止后仍显示等待回执或停止操作");
  await page.getByRole("button", { name: "成员", exact: true }).click();
  await face.click();
  const history = menu.getByRole("group", { name: "历史记录" });
  await history.getByRole("menuitem", { name: /追踪.*已停止/ }).waitFor();
  await history.getByRole("menuitem", { name: "用量 · " + prompt }).click();
  const usage = page.getByRole("heading", { name: "用量", exact: true });
  await usage.waitFor();
  if (!await usage.evaluate(node => document.activeElement === node)) throw new Error("未定位到所选轮次的用量");
  await page.getByText("回执未提供累计用量。", { exact: true }).waitFor();
  await page.screenshot({ path: "mobile/member-usage.png" });
  return { result: "activity-flow-e2e passed", messageY };
}

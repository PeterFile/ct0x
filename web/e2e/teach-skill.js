async page => {
  const button = (root, name) => root.getByRole("button", { name, exact: true });
  const field = (root, name) => root.getByRole("textbox", { name, exact: true });
  const sidebar = page.locator("#project-list");
  const dialog = page.getByRole("dialog", { name: "示教为技能" });
  const selected = "invoice-check";
  const posts = [];
  page.on("request", request => {
    if (request.method() === "POST" && request.url().endsWith("/skills")) posts.push(request.postDataJSON());
  });
  const capture = async (stage, width) => {
    await page.setViewportSize({ width, height: width === 390 ? 844 : 900 });
    const fits = await dialog.evaluate(async el => {
      await Promise.allSettled(el.getAnimations().map(item => item.finished));
      const bounds = el.getBoundingClientRect();
      return el.scrollWidth <= el.clientWidth && document.documentElement.scrollWidth <= innerWidth &&
        bounds.left >= 0 && bounds.right <= innerWidth && bounds.top >= 0 && bounds.bottom <= innerHeight;
    });
    await page.screenshot({ path: stage + "-" + width + ".png" });
    if (!fits) throw Error("示教窗口超出屏幕");
  };
  const save = async (root, name, method, suffix) => {
    const [receipt] = await Promise.all([
      page.waitForResponse(response => response.request().method() === method && new URL(response.url()).pathname.endsWith(suffix)),
      button(root, name).click(),
    ]);
    if (!receipt.ok()) throw Error("保存失败 " + name + " " + receipt.status());
    return receipt.json();
  };
  try {
    await page.setViewportSize({ width: 1440, height: 900 });
    await button(sidebar, "项目").click();
    await button(sidebar, "群").click();
    await button(page, "频道侧栏").click();
    await button(page, "核对月末发票 已完成").click();
    await button(page, "更多任务操作").click();
    await page.getByRole("menuitem", { name: "任务产物", exact: true }).waitFor();
    await page.getByRole("menuitem", { name: "任务变更", exact: true }).click();
    await page.getByRole("region", { name: "任务变更记录" }).waitFor();
    await button(page, "返回任务活动").click();
    await button(page, "更多任务操作").click();
    await page.getByRole("menuitem", { name: "示教为技能" }).click();
    const steps = field(dialog, "操作步骤");
    if (await steps.inputValue() !== "1. 读取文件") throw Error("未从最终执行回执提取成功步骤");
    if (await dialog.getByText(/内部回执|内部路径/).count()) throw Error("原始私密内容进入示教窗口");
    await field(dialog, "技能名称").fill(selected);
    await field(dialog, "技能用途").fill("整理每月交易凭证");
    await steps.fill("1. 读取文件\n2. 核对发票金额");
    await field(dialog, "判断规则").fill("扣除退款");
    await field(dialog, "校验方法").fill("对照银行流水");
    await field(dialog, "审批边界").fill("发送前先确认");
    await capture("record", 1440);
    await capture("record", 390);
    await button(dialog, "核对技能正文").click();
    const content = await field(dialog, "SKILL.md 正文").inputValue();
    if (!content.includes("核对发票金额") || content.includes("内部") || posts.length) throw Error("核对阶段的正文或写入次数不符");
    await capture("review", 390);
    await capture("review", 1440);
    const draft = await save(dialog, "保存频道技能草稿", "POST", "/skills");
    if (draft.source !== "project_draft" || !draft.project_id || !draft.channel_id || posts.length !== 1) throw Error("未保存到来源频道");
    await dialog.getByText("提升为全局技能", { exact: true }).click();
    await button(dialog, "确认提升").click();
    if (posts.length !== 1) throw Error("未授权发布");
    await dialog.getByRole("switch", { name: "确认允许在全局技能库复用此正文" }).click();
    const global = await save(dialog, "确认提升", "POST", "/skills");
    if (global.id === draft.id || global.content_sha256 !== draft.content_sha256 || global.source !== "user" ||
        global.channel_id || global.project_id || posts.length !== 2 || posts[1].promote_from !== draft.id) throw Error("提升结果与草稿不符");
    await dialog.getByText("用户安装", { exact: true }).waitFor();
    if (await dialog.getByText("名称冲突", { exact: true }).count()) throw Error("将同名频道草稿误算为工作区冲突");
    await capture("shared", 1440);
    await page.keyboard.press("Escape");
    await dialog.waitFor({ state: "hidden" });
    await button(sidebar, "返回会话").click();
    await button(sidebar, "Bot").click();
    const bots = await page.evaluate(async () => (await (await fetch("/api/v1/bots")).json()).items);
    for (const name of ["月结", "复核"]) {
      await button(sidebar, "管理 " + name).click();
      await page.getByRole("menuitem", { name: "编辑 Bot" }).click();
      const home = page.getByRole("region", { name: "Bot 工作区" });
      const skill = home.getByLabel("技能", { exact: true });
      await skill.fill(selected);
      const option = home.getByRole("option", { name: /invoice-check/ });
      await option.waitFor();
      if (await option.count() !== 1 || !await option.getByText("整理每月交易凭证", { exact: true }).isVisible()) throw Error("技能选择器混入其他版本");
      await page.waitForFunction(() => getComputedStyle(document.querySelector('[role="listbox"]').parentElement).opacity === "1");
      await page.screenshot({ path: "bind-" + name + ".png" });
      await option.click();
      const bot = await save(home, "保存更改", "PUT", "/bots/" + bots.find(item => item.name === name).id);
      if (bot.name !== name || bot.skills?.length !== 1 || bot.skills[0] !== global.id) throw Error("Bot 未绑定确认的版本");
    }
  } catch (error) {
    await page.screenshot({ path: "failure.png" });
    throw error;
  }
  return "teach-skill-e2e passed";
}

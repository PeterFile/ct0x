async page => {
  const button = name => page.getByRole("button", { name, exact: true });
  const dialog = name => page.getByRole("dialog", { name, exact: true });
  const skill = "check-list";
  const toggle = page.getByRole("switch", { name: "启用「" + skill + "」", exact: true });
  const visible = async (selector, name) => {
    await selector.waitFor();
    const bounds = await selector.evaluate(async el => {
      await new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)));
      await Promise.allSettled(el.getAnimations().map(animation => animation.finished));
      const box = el.getBoundingClientRect();
      return { scroll: el.scrollWidth, width: el.clientWidth, right: box.right, left: box.left,
        page: document.documentElement.scrollWidth, viewport: innerWidth };
    });
    if (bounds.scroll > bounds.width + 1 || bounds.right > bounds.viewport || bounds.left < 0 || bounds.page > bounds.viewport) {
      throw Error(name + " 内容溢出 " + JSON.stringify(bounds));
    }
  };
  await page.setViewportSize({ width: 1440, height: 900 });
  await button("工作区设置").click();
  await page.locator('#settings-navigation [data-route="skills"]').click();
  await button("添加技能").click();
  const add = dialog("添加技能");
  const source = add.getByRole("combobox", { name: "来源类型" });
  const fields = [["技能名称", "monthly-final-check"], ["技能用途", "检查月报"], ["工作方式", "请逐行检查本月产出。\n  校对总计。"]];
  const field = label => add.getByRole("textbox", { name: label, exact: true });
  const verifyDraft = async () => {
    for (const [label, value] of fields) {
      if (await field(label).inputValue() !== value) throw Error("技能草稿丢失" + label);
    }
    const persisted = await page.evaluate(fields => {
      const stored = JSON.stringify([location.href, history.state, localStorage, sessionStorage]);
      return fields.some(([, value]) => stored.includes(value.split("\n")[0]));
    }, fields);
    if (persisted) throw Error("草稿内容写入地址、浏览器历史或存储");
  };
  await source.selectOption("draft");
  await button("手动填写").click();
  for (const [label, value] of fields) await field(label).fill(value);
  await source.selectOption("git");
  await field("仓库地址").waitFor();
  await source.selectOption("draft");
  await verifyDraft();
  await page.goBack();
  await button("放弃草稿").waitFor();
  await page.goForward();
  await verifyDraft();
  await button("关闭技能详情").click();
  await button("放弃草稿").click();
  await button("确认放弃").click();
  await button("添加技能").click();
  await source.selectOption("draft");
  await add.getByRole("combobox", { name: "起草 Agent" }).selectOption({ label: "总管" });
  await add.getByRole("textbox", { name: "描述一个新技能" }).fill("请核对所有引用的来源。");
  await button("生成草稿").click();
  await add.getByRole("textbox", { name: "工作方式" }).waitFor();
  const read = () => page.evaluate(async () => {
    const response = await fetch("/api/v1/installed-skills?q=check-list");
    if (!response.ok) throw Error("未能读取技能");
    return (await response.json()).items;
  });
  if ((await read()).length !== 0) throw Error("草稿未经确认已经安装");
  await page.screenshot({ path: "draft.png" });
  await button("确认保存").click();
  const detail = dialog("技能详情");
  await detail.getByRole("heading", { name: skill }).waitFor();
  await button("修改范围").click();
  await button("指定 Agent").click();
  await detail.getByRole("switch", { name: "总管" }).click();
  await button("保存范围").click();
  await detail.getByText("总管", { exact: true }).waitFor();
  if ((await read())[0].access.bot_ids.length !== 1) throw Error("范围没有保存");
  await button("关闭技能详情").click();
  await toggle.click();
  await button("停用技能").click();
  await page.getByRole("switch", { name: "启用「check-list」", checked: false }).waitFor();
  await page.reload();
  await page.getByRole("switch", { name: "启用「check-list」", checked: false }).waitFor();
  for (const width of [1440, 1200, 900, 390, 1440]) {
    await page.setViewportSize({ width, height: width === 390 ? 844 : 900 });
    await visible(page.getByRole("region", { name: "技能列表" }), "技能列表 " + width);
    await page.screenshot({ path: "skills-" + width + ".png" });
    const trigger = button("check-list 用户安装");
    await trigger.click();
    await detail.getByRole("heading", { name: skill }).waitFor();
    await visible(detail, "详情 " + width);
    await page.screenshot({ path: "detail-" + width + ".png" });
    await page.keyboard.press("Escape");
    await detail.waitFor({ state: "hidden" });
    if (!await trigger.evaluate(node => node === document.activeElement)) throw Error("关闭抽屉没有回到触发器");
  }
  await toggle.click();
  await button("启用技能").click();
  await page.getByRole("switch", { name: "启用「check-list」", checked: true }).waitFor();
  return "skill-access-e2e passed";
}

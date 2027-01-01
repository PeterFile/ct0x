async page => {
  const button = name => page.getByRole("button", { name, exact: true });
  await page.setViewportSize({ width: 1360, height: 860 });
  await button("Bot").click();
  await button("从模板创建").click();
  await button("管理模板").click();
  const edit = async () => {
    await button("编辑模板").click();
    await button("查看或切换账号").click();
    const picker = page.getByRole("combobox", { name: "执行账号" });
    await picker.waitFor();
    return picker;
  };
  const picker = await edit();
  if (!(await picker.locator("option:checked").innerText()).includes("备用")) throw Error("模板缺少原账号");
  await picker.selectOption({ label: "固定使用 工作" });
  await page.screenshot({ path: "account-template.png" });
  await button("保存更改").click();
  const saved = await edit();
  if (!(await saved.locator("option:checked").innerText()).includes("工作")) throw Error("模板账号没有保存");
  await button("返回模板列表").click();
  await page.getByRole("dialog", { name: "管理模板" }).getByRole("button", { name: "关闭" }).click();
  await button("返回 Bot 列表").click();
  await page.goto(new URL("#aw?page=accounts", page.url()).href);
  const work = page.getByRole("article", { name: "工作", exact: true });
  await work.locator("summary").click();
  await work.getByText(/模板 工程师 固定使用/).waitFor();
  await page.screenshot({ path: "account-assignments.png" });
  return "member-account-e2e passed";
}

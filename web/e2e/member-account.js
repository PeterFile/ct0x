async page => {
  const button = name => page.getByRole("button", { name, exact: true });
  await page.setViewportSize({ width: 1360, height: 860 });
  await button("工作区设置").click();
  await button("Bot 与模板").click();
  await page.getByRole("tab", { name: "预设模板" }).click();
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
  await page.getByRole("button", { name: "账号与额度", exact: true }).click();
  const work = page.getByRole("article", { name: "工作", exact: true });
  await work.locator("summary").click();
  await work.getByText(/模板 工程师 固定使用/).waitFor();
  await page.screenshot({ path: "account-assignments.png" });
  return "member-account-e2e passed";
}

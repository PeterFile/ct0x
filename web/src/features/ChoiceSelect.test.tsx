import { fireEvent, render, screen } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import { ChoiceSelect } from "./ChoiceSelect";

const options = [
  { value: "atlas", label: "Atlas" },
  { value: "swift", label: "Swift" },
  { value: "nova", label: "Nova" },
];

it("toggles open and closed on click for non-searchable and searchable modes", () => {
  const { container, rerender } = render(
    <ChoiceSelect label="推理级别" value="atlas" options={options} onChange={vi.fn()} />,
  );
  const root = container.querySelector(".choice-select")!;
  const input = screen.getByRole("combobox", { name: "推理级别" });

  expect(root).not.toHaveAttribute("data-open");
  fireEvent.click(input);
  expect(root).toHaveAttribute("data-open", "true");
  expect(screen.getByRole("listbox", { name: "推理级别" })).toBeVisible();
  fireEvent.click(input);
  expect(root).not.toHaveAttribute("data-open");
  expect(screen.queryByRole("listbox")).toBeNull();

  rerender(<ChoiceSelect label="模型" value="atlas" options={options} onChange={vi.fn()} searchable />);
  const search = screen.getByRole("combobox", { name: "模型" });
  fireEvent.click(search);
  expect(root).toHaveAttribute("data-open", "true");
  fireEvent.click(search);
  expect(root).not.toHaveAttribute("data-open");

  fireEvent.click(search);
  fireEvent.change(search, { target: { value: "sw" } });
  fireEvent.click(search);
  expect(root).toHaveAttribute("data-open", "true");
  expect(screen.getByRole("listbox", { name: "模型" })).toBeVisible();
});

it("keeps a single highlighted option when hovering with mouseEnter", () => {
  const { container } = render(
    <ChoiceSelect label="模型" value="atlas" options={options} onChange={vi.fn()} />,
  );
  fireEvent.click(screen.getByRole("combobox", { name: "模型" }));
  const swift = screen.getByRole("option", { name: "Swift" });
  const nova = screen.getByRole("option", { name: "Nova" });

  fireEvent.mouseEnter(swift);
  expect(swift).toHaveAttribute("data-highlight", "true");
  expect(container.querySelectorAll('[data-highlight="true"]')).toHaveLength(1);

  fireEvent.mouseEnter(nova);
  expect(swift).toHaveAttribute("data-highlight", "false");
  expect(nova).toHaveAttribute("data-highlight", "true");
  expect(container.querySelectorAll('[data-highlight="true"]')).toHaveLength(1);
});

it("reflects disabled state via data-disabled and ignores clicks", () => {
  const { container } = render(
    <ChoiceSelect label="推理级别" value="" options={[]} onChange={vi.fn()} disabled />,
  );
  const root = container.querySelector(".choice-select")!;
  expect(root).toHaveAttribute("data-disabled", "true");
  fireEvent.click(screen.getByRole("combobox", { name: "推理级别" }));
  expect(root).not.toHaveAttribute("data-open");
  expect(screen.queryByRole("listbox")).toBeNull();
});

it("shows search placeholder with current selected label when open", () => {
  const { rerender } = render(
    <ChoiceSelect label="模型" value="atlas" options={options} onChange={vi.fn()} searchable />,
  );
  const input = screen.getByRole("combobox", { name: "模型" });
  fireEvent.click(input);
  expect(input).toHaveAttribute("placeholder", "搜索 模型（当前：Atlas）");

  rerender(<ChoiceSelect label="模型" value="" options={options} onChange={vi.fn()} searchable />);
  expect(input).toHaveAttribute("placeholder", "搜索 模型");
});

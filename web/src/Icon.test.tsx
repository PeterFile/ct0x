import { render } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { Icon, iconNames } from "./Icon";

describe("Icon", () => {
  it.each(iconNames)("renders %s as an accessible-hidden svg with geometry", (name) => {
    const { container } = render(<Icon name={name} size={18} />);
    const svg = container.querySelector("svg");
    expect(svg).not.toBeNull();
    expect(svg).toHaveAttribute("aria-hidden", "true");
    expect(svg).toHaveAttribute("width", "18");
    expect(svg).toHaveAttribute("height", "18");
    expect(svg?.children.length).toBeGreaterThan(0);
  });

  it("applies distinct optical fill, stroke width, and optional className", () => {
    const { container: stopBox } = render(<Icon name="stop" className="custom-icon" />);
    const stopSvg = stopBox.querySelector("svg");
    expect(stopSvg?.querySelector("path")).toHaveAttribute("fill", "currentColor");
    expect(stopSvg).toHaveClass("custom-icon");

    const { container: hashBox } = render(<Icon name="hash" />);
    expect(hashBox.querySelector("svg path")).toHaveAttribute("stroke-width", "2");
    expect(hashBox.querySelector("svg path")).toHaveAttribute("fill", "none");

    const { container: searchBox } = render(<Icon name="search" />);
    expect(searchBox.querySelector("svg path")).toHaveAttribute("stroke-width", "1.75");
  });
});

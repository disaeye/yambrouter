import { describe, expect, it, vi } from "vitest";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { Combobox } from "./combobox";
import { seriousA11yViolations } from "../../test/a11y";

const options = [
  { value: "", label: "全部渠道" },
  { value: "p1", label: "Anthropic Main" },
  { value: "p2", label: "DeepSeek" },
];

describe("Combobox", () => {
  it("filters options and selects with the keyboard", async () => {
    const onChange = vi.fn();
    render(<Combobox label="渠道筛选" value="" onChange={onChange} options={options} />);

    const trigger = screen.getByRole("combobox", { name: "渠道筛选" });
    expect(trigger).toHaveAttribute("aria-expanded", "false");
    await userEvent.click(trigger);

    const search = screen.getByRole("textbox", { name: "搜索渠道筛选" });
    await userEvent.type(search, "deep");
    expect(screen.getByRole("option", { name: /DeepSeek/ })).toBeInTheDocument();
    expect(screen.queryByRole("option", { name: /Anthropic/ })).not.toBeInTheDocument();

    await userEvent.keyboard("{ArrowDown}{Enter}");
    expect(onChange).toHaveBeenCalledWith("p2");
  });

  it("shows the selected label on the trigger", () => {
    render(<Combobox label="渠道筛选" value="p1" onChange={() => {}} options={options} />);
    expect(screen.getByRole("combobox", { name: "渠道筛选" })).toHaveTextContent("Anthropic Main");
  });

  it("has no serious accessibility violations", async () => {
    const { container } = render(
      <Combobox label="渠道筛选" value="" onChange={() => {}} options={options} />,
    );
    expect(await seriousA11yViolations(container)).toEqual([]);
  });
});

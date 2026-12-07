import { describe, expect, it, vi } from "vitest";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { CopyValue, DescriptionList, Metric, ProgressMeter, StatusBadge } from "./display";
import { seriousA11yViolations } from "../../test/a11y";

describe("StatusBadge", () => {
  it("carries the semantic tone and a readable label", () => {
    render(<StatusBadge status={{ label: "熔断", tone: "danger" }} />);
    expect(screen.getByText("熔断")).toBeInTheDocument();
  });
});

describe("Metric", () => {
  it("keeps value, unit and hint together", () => {
    render(
      <Metric label="成功率" value="98.5%" tone="ok" hint={<span>100 个请求</span>} trend={{ direction: "up", label: "1.2%", good: true }} />,
    );
    expect(screen.getByText("成功率")).toBeInTheDocument();
    expect(screen.getByText("98.5%")).toBeInTheDocument();
    expect(screen.getByText("100 个请求")).toBeInTheDocument();
    expect(screen.getByText(/↑ 1.2%/)).toBeInTheDocument();
  });
});

describe("CopyValue", () => {
  it("copies the full value even when the display is shortened", async () => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    Object.assign(navigator, { clipboard: { writeText } });

    render(<CopyValue value="req_0123456789abcdef" display="req_0123…cdef" />);
    expect(screen.getByText("req_0123…cdef")).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: /复制/ }));
    expect(writeText).toHaveBeenCalledWith("req_0123456789abcdef");
  });
});

describe("ProgressMeter", () => {
  it("exposes its value to assistive technology", () => {
    render(<ProgressMeter value={64.2} label="预算使用" />);
    const bar = screen.getByRole("progressbar", { name: "预算使用" });
    expect(bar).toHaveAttribute("aria-valuenow", "64");
  });
});

describe("DescriptionList", () => {
  it("has no serious accessibility violations", async () => {
    const { container } = render(
      <DescriptionList
        items={[
          { label: "渠道", value: "DeepSeek" },
          { label: "延迟", value: "120ms", mono: true },
        ]}
      />,
    );
    expect(await seriousA11yViolations(container)).toEqual([]);
  });
});

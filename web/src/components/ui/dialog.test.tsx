import { useState } from "react";
import { describe, expect, it } from "vitest";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { Dialog } from "./dialog";
import { seriousA11yViolations } from "../../test/a11y";

function Harness() {
  const [open, setOpen] = useState(false);
  return (
    <div>
      <button type="button" onClick={() => setOpen(true)}>
        打开
      </button>
      <Dialog
        open={open}
        onOpenChange={setOpen}
        title="确认动作"
        description="这会改变渠道状态。"
        footer={
          <button type="button" onClick={() => setOpen(false)}>
            完成
          </button>
        }
      >
        <p>对话框内容</p>
      </Dialog>
    </div>
  );
}

describe("Dialog", () => {
  it("exposes a named modal and closes on Escape", async () => {
    render(<Harness />);
    await userEvent.click(screen.getByRole("button", { name: "打开" }));

    const dialog = await screen.findByRole("dialog");
    expect(screen.getByText("确认动作")).toBeInTheDocument();
    expect(dialog).toHaveAccessibleDescription("这会改变渠道状态。");

    await userEvent.keyboard("{Escape}");
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
  });

  it("has no serious accessibility violations", async () => {
    render(<Harness />);
    await userEvent.click(screen.getByRole("button", { name: "打开" }));
    await screen.findByRole("dialog");
    expect(await seriousA11yViolations(document.body)).toEqual([]);
  });
});

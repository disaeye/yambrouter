import { describe, expect, it } from "vitest";
import { render } from "@testing-library/react";
import { RouterProvider, createMemoryRouter } from "react-router-dom";
import { DirtyFormGuard } from "./dirty-form-guard";

function renderGuard(dirty: boolean) {
  const router = createMemoryRouter([
    {
      path: "/",
      element: (
        <DirtyFormGuard dirty={dirty}>
          <div>表单内容</div>
        </DirtyFormGuard>
      ),
    },
  ]);
  return render(<RouterProvider router={router} />);
}

describe("DirtyFormGuard", () => {
  it("prevents unload while the form is dirty", () => {
    renderGuard(true);
    const event = new Event("beforeunload", { cancelable: true });
    window.dispatchEvent(event);
    expect(event.defaultPrevented).toBe(true);
  });

  it("allows unload when the form is clean", () => {
    renderGuard(false);
    const event = new Event("beforeunload", { cancelable: true });
    window.dispatchEvent(event);
    expect(event.defaultPrevented).toBe(false);
  });
});

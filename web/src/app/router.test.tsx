import { describe, expect, it } from "vitest";
import { render, screen } from "@testing-library/react";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import { ROUTE_PATHS } from "./router";
import HelpPage from "../features/HelpPage";

describe("router configuration", () => {
  it("registers every required console route", () => {
    for (const path of [
      "/overview",
      "/requests",
      "/channels",
      "/models",
      "/proxies",
      "/plugins",
      "/routes",
      "/resilience",
      "/cache",
      "/tracing",
      "/playground",
      "/generations",
      "/cost",
      "/cost/prices",
      "/quotas/projects",
      "/access/api-keys",
      "/access/admin-tokens",
      "/access/actions",
      "/system/cache",
      "/system/tracing",
      "/system/plugins",
      "/system/resilience",
      "/system/actions",
      "/getting-started",
      "/help",
    ]) {
      expect(ROUTE_PATHS).toContain(path);
    }
  });

  it("renders the help route", () => {
    render(
      <MemoryRouter initialEntries={["/help"]}>
        <Routes>
          <Route path="/help" element={<HelpPage />} />
        </Routes>
      </MemoryRouter>,
    );
    expect(screen.getByRole("heading", { name: "快捷键与使用帮助" })).toBeInTheDocument();
    expect(screen.getByText("Ctrl / ⌘ + K")).toBeInTheDocument();
  });
});

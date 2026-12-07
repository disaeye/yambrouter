import { afterEach, describe, expect, it, vi } from "vitest";
import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter, Route, RouterProvider, Routes, createMemoryRouter } from "react-router-dom";
import { AppShell } from "../app/AppShell";
import { AppProviders } from "../app/providers";
import { ToastProvider } from "../components/ui/toast";
import { TooltipProvider } from "../components/ui/menu";
import * as apiModule from "../lib/api";
import { api } from "../lib/api";
import OverviewPage from "./overview/OverviewPage";
import GettingStartedPage from "./getting-started/GettingStartedPage";
import PluginEditorPage from "./system/PluginEditorPage";

function makeClient() {
  return new QueryClient({
    defaultOptions: { queries: { retry: false, gcTime: 0, staleTime: 0 } },
  });
}

afterEach(() => {
  vi.restoreAllMocks();
  localStorage.clear();
});

describe("AppShell IA consolidation", () => {
  it("renders 7 core links plus collapsed 系统管理 without duplicate horizontal sub-nav in main", () => {
    vi.spyOn(apiModule, "probeGateway").mockResolvedValue({ ok: true, status: 200, message: "网关就绪" });
    render(
      <AppProviders>
        <MemoryRouter initialEntries={["/channels"]}>
          <Routes>
            <Route element={<AppShell />}>
              <Route path="/channels" element={<div>Channels Body</div>} />
            </Route>
          </Routes>
        </MemoryRouter>
      </AppProviders>,
    );

    const nav = screen.getByRole("navigation", { name: "主导航" });
    for (const label of ["运行总览", "渠道管理", "路由规则", "请求中心", "成本与配额", "访问控制", "对话调试"]) {
      expect(within(nav).getByRole("link", { name: label })).toBeInTheDocument();
    }

    const systemToggle = within(nav).getByRole("button", { name: "系统管理" });
    expect(systemToggle).toHaveAttribute("aria-expanded", "false");
    expect(within(nav).queryByRole("link", { name: "代理配置" })).not.toBeInTheDocument();

    const main = screen.getByRole("main");
    expect(within(main).queryByRole("navigation")).not.toBeInTheDocument();
  });
});

describe("OverviewPage deduplication", () => {
  it("renders 渠道状态 once without duplicated 渠道与用量窗口看板 grids", async () => {
    vi.spyOn(api, "getActor").mockResolvedValue({ actor: "admin", scope: "admin" });
    vi.spyOn(api, "getOverview").mockResolvedValue({
      uptime_seconds: 120,
      active_sessions: 1,
      requests_last_5m: 10,
      qps_last_5m: 0.5,
      p95_ms: 150,
      error_rate: 0,
    } as never);
    vi.spyOn(api, "getWorkbench").mockResolvedValue({
      total: 1,
      today_cost: 0.12,
      today_currency: "USD",
      today_requests: 10,
      alerts: [],
      channels: [
        {
          provider_id: "p-1",
          provider_name: "主力通道",
          driver: "openai",
          status: "active",
          health_state: "healthy",
          priority: 1,
          latency_ms: 80,
          samples: 10,
          success_rate: 100,
          p95_ms: 140,
        },
      ],
    } as never);
    vi.spyOn(api, "getOverviewSeries").mockResolvedValue({
      points: [],
      window: {
        requests: 10,
        previous_requests: 5,
        success_rate: 100,
        previous_success_rate: 100,
        samples: 10,
        p95_ms: 140,
        previous_p95_ms: 150,
        latency_buckets: [],
      },
    } as never);
    vi.spyOn(api, "getLogs").mockResolvedValue({ items: [], total: 1 } as never);
    vi.spyOn(api, "getGenerationTasks").mockResolvedValue({ items: [], total: 0 } as never);
    vi.spyOn(api, "getCostReport").mockResolvedValue({
      report: { total: 0.12, requests: 10, unpriced_requests: 0 },
      price_table: {},
    } as never);
    vi.spyOn(api, "getProjects").mockResolvedValue([] as never);

    render(
      <QueryClientProvider client={makeClient()}>
        <TooltipProvider>
          <ToastProvider>
            <MemoryRouter initialEntries={["/overview"]}>
              <OverviewPage />
            </MemoryRouter>
          </ToastProvider>
        </TooltipProvider>
      </QueryClientProvider>,
    );

    expect(await screen.findByRole("link", { name: "主力通道" })).toBeInTheDocument();
    expect(screen.queryByRole("region", { name: "渠道与用量窗口看板" })).not.toBeInTheDocument();
    expect(screen.getAllByRole("heading", { name: "渠道状态" })).toHaveLength(1);
  });
});

describe("GettingStartedPage masked key safety", () => {
  it("never injects masked keys from GET /api/v1/keys into runnable snippets", async () => {
    vi.spyOn(api, "getActor").mockResolvedValue({ actor: "admin", scope: "admin" });
    vi.spyOn(api, "getProviders").mockResolvedValue({
      items: [{ id: "p1", name: "Test", driver: "openai", models_supported: "gpt-4o", status: "active" }],
      total: 1,
    } as never);
    vi.spyOn(api, "getKeys").mockResolvedValue({
      items: [{ id: "k1", name: "existing-key", key: "sk-yamb****1234", status: "active", role: "standard", tokens_used: 0, token_quota: 0 }],
      total: 1,
    } as never);
    vi.spyOn(api, "getRoutes").mockResolvedValue([] as never);
    vi.spyOn(api, "getLogs").mockResolvedValue({ items: [], total: 0 } as never);

    render(
      <QueryClientProvider client={makeClient()}>
        <TooltipProvider>
          <ToastProvider>
            <MemoryRouter initialEntries={["/getting-started"]}>
              <GettingStartedPage />
            </MemoryRouter>
          </ToastProvider>
        </TooltipProvider>
      </QueryClientProvider>,
    );

    const codeBlock = await screen.findByLabelText("代码内容");
    expect(codeBlock.textContent).toContain("YOUR_GATEWAY_KEY");
    expect(codeBlock.textContent).not.toContain("****");
  });
});

describe("PluginEditorPage malformed JSON handling", () => {
  it("reports an inline JSON error instead of throwing when validating malformed JSON", async () => {
    vi.spyOn(api, "getActor").mockResolvedValue({ actor: "admin", scope: "admin" });
    vi.spyOn(api, "getProviders").mockResolvedValue({ items: [], total: 0 } as never);

    const router = createMemoryRouter(
      [
        {
          path: "/plugins/:pluginId",
          element: <PluginEditorPage />,
        },
      ],
      { initialEntries: ["/plugins/new"] },
    );

    render(
      <QueryClientProvider client={makeClient()}>
        <TooltipProvider>
          <ToastProvider>
            <RouterProvider router={router} />
          </ToastProvider>
        </TooltipProvider>
      </QueryClientProvider>,
    );

    await userEvent.click(screen.getByRole("tab", { name: "JSON 编辑" }));
    const editor = screen.getByLabelText("插件清单 JSON");
    await userEvent.clear(editor);
    await userEvent.type(editor, "{{broken");
    await userEvent.click(screen.getAllByRole("button", { name: "校验" })[0]);

    expect(await screen.findByText("JSON 解析失败")).toBeInTheDocument();
  });
});

import { describe, expect, it } from "vitest";
import { render, screen } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import RequestsPage from "./RequestsPage";
import { ToastProvider } from "../../components/ui/toast";

function renderAt(path: string) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false, gcTime: 0, staleTime: 0 } },
  });
  return render(
    <QueryClientProvider client={client}>
      <ToastProvider>
        <MemoryRouter initialEntries={[path]}>
          <Routes>
            <Route path="/requests" element={<RequestsPage />} />
          </Routes>
        </MemoryRouter>
      </ToastProvider>
    </QueryClientProvider>,
  );
}

describe("RequestsPage URL filters", () => {
  it("restores every filter from the query string", () => {
    renderAt(
      "/requests?outcome=timeout&model=gpt-4o&losses=1&protocol=openai.chat&project_id=team-a",
    );

    expect(screen.getByRole("button", { name: "移除筛选 模型：gpt-4o" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "移除筛选 仅看转换损失" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "移除筛选 协议：OpenAI Chat" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "移除筛选 项目：team-a" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "移除筛选 超时" })).toBeInTheDocument();
  });
});

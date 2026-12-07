import { describe, expect, it, vi } from "vitest";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { DataTable, Pagination } from "./table";
import type { Column } from "./table";

interface Row {
  id: string;
  name: string;
  requests: number;
}

const columns: Column<Row>[] = [
  { id: "name", header: "名称", cell: (row) => row.name, sortable: true },
  { id: "requests", header: "请求", cell: (row) => row.requests, align: "right" },
];

const rows: Row[] = [
  { id: "a", name: "Alpha", requests: 12 },
  { id: "b", name: "Beta", requests: 3 },
];

describe("DataTable", () => {
  it("renders rows and reports sorting intent", async () => {
    const onSortChange = vi.fn();
    render(
      <DataTable
        columns={columns}
        rows={rows}
        rowKey={(row) => row.id}
        sort={{ id: "name", direction: "desc" }}
        onSortChange={onSortChange}
        caption="渠道列表"
      />,
    );

    expect(screen.getByRole("table", { name: "渠道列表" })).toBeInTheDocument();
    expect(screen.getByText("Alpha")).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: /名称/ }));
    expect(onSortChange).toHaveBeenCalledWith({ id: "name", direction: "asc" });
  });

  it("opens a row with the keyboard through the row button", async () => {
    const onRowClick = vi.fn();
    render(
      <DataTable columns={columns} rows={rows} rowKey={(row) => row.id} onRowClick={onRowClick} />,
    );
    await userEvent.click(screen.getByText("Beta"));
    expect(onRowClick).toHaveBeenCalledWith(rows[1]);
  });

  it("shows a distinct empty state and an error state", () => {
    const { rerender } = render(
      <DataTable columns={columns} rows={[]} rowKey={(row) => row.id} empty={<p>没有渠道</p>} />,
    );
    expect(screen.getByText("没有渠道")).toBeInTheDocument();

    rerender(
      <DataTable
        columns={columns}
        rows={[]}
        rowKey={(row) => row.id}
        error={new Error("网关未响应")}
        onRetry={() => {}}
      />,
    );
    expect(screen.getByText("网关未响应")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "重试" })).toBeInTheDocument();
  });
});

describe("DataTable keyboard", () => {
  it("opens a row with Enter and moves focus with arrow keys", async () => {
    const onRowClick = vi.fn();
    render(<DataTable columns={columns} rows={rows} rowKey={(row) => row.id} onRowClick={onRowClick} />);

    const bodyRows = screen.getAllByRole("row").slice(1);
    bodyRows[0].focus();
    await userEvent.keyboard("{Enter}");
    expect(onRowClick).toHaveBeenCalledWith(rows[0]);

    bodyRows[0].focus();
    await userEvent.keyboard("{ArrowDown}");
    expect(document.activeElement).toBe(bodyRows[1]);
    await userEvent.keyboard("{ArrowUp}");
    expect(document.activeElement).toBe(bodyRows[0]);
  });
});

describe("Pagination", () => {
  it("describes the visible range and disables impossible moves", async () => {
    const onPageChange = vi.fn();
    render(<Pagination page={1} pageSize={20} total={45} onPageChange={onPageChange} />);

    expect(screen.getByText("第 1–20 条，共 45 条")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "上一页" })).toBeDisabled();
    await userEvent.click(screen.getByRole("button", { name: "下一页" }));
    expect(onPageChange).toHaveBeenCalledWith(2);
  });

  it("changes page size through the selector", async () => {
    const onPageSizeChange = vi.fn();
    render(
      <Pagination
        page={1}
        pageSize={20}
        total={100}
        onPageChange={() => {}}
        onPageSizeChange={onPageSizeChange}
      />,
    );

    await userEvent.selectOptions(screen.getByRole("combobox", { name: /每页/ }), "50");
    expect(onPageSizeChange).toHaveBeenCalledWith(50);
  });
});

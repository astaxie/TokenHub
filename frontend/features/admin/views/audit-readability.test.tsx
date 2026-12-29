import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, it, vi } from "vitest";
import { emptyData } from "../domain/catalog";
import type { AdminUser, ApiContext, RequestDetail } from "../core/types";
import { AuditView, RequestDetailPanel } from "./audit";

const detail: RequestDetail = {
  log: { id: "log", request_id: "req-one", project_id: "p", api_key_id: "k", model: "rerank", status_code: 200, latency_ms: 12, created_at: "2026-09-22T00:00:00Z" },
  attempts: [], usage: [],
  payload: { id: "body", request_id: "req-one", request_body: '{"query":"capital"}', response_body: '{"results":[{"index":1}]}', request_truncated: false, response_truncated: false, created_at: "2026-09-22T00:00:00Z" },
};

it("keeps request tabs independent and resets them when selecting another request", async () => {
  const errors = vi.spyOn(console, "error").mockImplementation(() => {});
  try {
    const user = userEvent.setup();
    const props = { data: emptyData(), requestID: "req-one", detail, loading: false, error: "", showProviderCost: false };
    const view = render(<RequestDetailPanel {...props} />);
    expect(screen.getByRole("tabpanel", { name: "Response" })).toHaveTextContent("results");
    await user.click(screen.getByRole("tab", { name: "Request" }));
    expect(screen.getByRole("tabpanel", { name: "Request" })).toHaveTextContent("capital");
    view.rerender(<RequestDetailPanel {...props} requestID="req-two" detail={{ ...detail, log: { ...detail.log, request_id: "req-two" } }} />);
    expect(screen.getByRole("tabpanel", { name: "Response" })).toHaveTextContent("results");
    expect(errors).not.toHaveBeenCalled();
  } finally { errors.mockRestore(); }
});

it("shows an unavailable summary with retry instead of zero metrics", async () => {
  const user = userEvent.setup();
  let summaryCalls = 0;
  vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL) => {
    const path = new URL(String(input)).pathname;
    if (path === "/api/admin/audit/requests/summary") {
      summaryCalls += 1;
      if (summaryCalls === 1) return new Response(JSON.stringify({ error: "summary failed" }), { status: 503 });
      return new Response(JSON.stringify({ all: 0, ok: 0, error: 0, average_latency_ms: 0 }));
    }
    if (path === "/api/admin/audit/requests") {
      return new Response(JSON.stringify({ data: [], pagination: { page: 1, page_size: 20, total: 0, total_pages: 0 } }));
    }
    throw new Error(`unexpected request: ${path}`);
  }));
  const api: ApiContext = { baseURL: "http://localhost:8080", adminToken: "synthetic-token" };
  const userInfo: AdminUser = { id: "admin", username: "admin", name: "Admin", email: "admin@example.test", role: "admin", status: "active" };
  render(<AuditView api={api} data={emptyData()} user={userInfo} />);

  const alert = await screen.findByRole("alert");
  expect(alert).toHaveTextContent("请求统计暂时不可用");
  expect(screen.queryByText("成功率")).not.toBeInTheDocument();
  expect(screen.getByRole("tab", { name: /大模型请求历史/ })).toHaveTextContent("—");

  await user.click(screen.getByRole("button", { name: "重试" }));
  expect(await screen.findByText("成功率")).toBeInTheDocument();
  expect(screen.getByText("成功率").closest("article")).toHaveTextContent("0%");
  expect(screen.getByText("总请求").closest("article")).toHaveTextContent("0");
  expect(summaryCalls).toBe(2);
});

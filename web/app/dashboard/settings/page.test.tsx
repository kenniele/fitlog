import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import SettingsPage from "@/app/dashboard/settings/page";

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

describe("SettingsPage query errors", () => {
  it("keeps preferences editable when sources fail and retries only sources", async () => {
    const requested: string[] = [];
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = String(input);
      requested.push(url);
      if (url.endsWith("/sources")) {
        return new Response(JSON.stringify({ error: { code: "sources_unavailable", message: "Источники временно недоступны" } }), { status: 503, headers: { "content-type": "application/json" } });
      }
      return new Response(JSON.stringify({ data: { timezone: "Europe/Moscow", first_day_of_week: 1, units: "metric" } }), { status: 200, headers: { "content-type": "application/json" } });
    });
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const user = userEvent.setup();

    render(<QueryClientProvider client={client}><SettingsPage /></QueryClientProvider>);

    expect(await screen.findByRole("alert")).toHaveTextContent("Источники временно недоступны");
    const calories = screen.getByLabelText("Калории, ккал");
    await user.type(calories, "2300");
    await user.click(screen.getByRole("button", { name: "Повторить" }));
    await waitFor(() => {
      expect(requested.filter((url) => url.endsWith("/settings"))).toHaveLength(1);
      expect(requested.filter((url) => url.endsWith("/sources"))).toHaveLength(2);
    });
    expect(calories).toHaveValue(2300);
    expect(screen.getByRole("button", { name: "Сохранить настройки" })).toBeEnabled();
  });
});

it("opens Apple Health setup through the authenticated settings endpoint", async () => {
  const fetchMock = vi.spyOn(globalThis, "fetch").mockImplementation(async (input, request) => {
    const path = String(input);
    let status = 200;
    let payload: object;
    if (path.endsWith("/apple-health/link")) {
      expect(request?.method).toBe("POST");
      expect(request?.credentials).toBe("include");
      expect(new Headers(request?.headers).get("X-Fitlog-Request")).toBe("1");
      status = 503;
      payload = { error: { message: "Подключение временно недоступно" } };
    } else if (path.endsWith("/sources")) {
      payload = { data: [{ source: "apple_health", label: "Apple Health", status: "awaiting_sync", connected: false }] };
    } else {
      payload = { data: { timezone: "Europe/Moscow", first_day_of_week: 1, units: "metric" } };
    }
    return new Response(JSON.stringify(payload), { status, headers: { "content-type": "application/json" } });
  });
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const user = userEvent.setup();
  render(<QueryClientProvider client={client}><SettingsPage /></QueryClientProvider>);
  expect(await screen.findByText("Ожидает данных")).toBeVisible();
  expect(fetchMock.mock.calls.every(([url]) => !String(url).endsWith("/apple-health/link"))).toBe(true);
  await user.click(screen.getByRole("button", { name: "Настроить Apple Health" }));
  expect(await screen.findByRole("alert")).toHaveTextContent("Подключение временно недоступно");
});

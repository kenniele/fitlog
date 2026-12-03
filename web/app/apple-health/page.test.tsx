import { StrictMode } from "react";
import { cleanup, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";
import AppleHealthPage from "./page";

afterEach(() => {
  cleanup();
  history.replaceState(null, "", "/");
  vi.restoreAllMocks();
});

function reply(data: unknown, status = 200) {
  return new Response(JSON.stringify({ data }), { status, headers: { "content-type": "application/json" } });
}

it("keeps the setup key out of the URL and requires consent before issuing the shortcut token", async () => {
  history.replaceState(null, "", "/apple-health#one-time-key");
  const fetchMock = vi.spyOn(globalThis, "fetch").mockImplementation(async (path, request) => {
    expect(location.hash).toBe("");
    expect(new Headers(request?.headers).get("Authorization")).toBe("Bearer one-time-key");
    expect(request?.credentials).toBe("omit");
    expect(String(path)).not.toContain("one-time-key");
    if (path === "/api/v1/apple-health/status") return reply({ enabled: false, last_synced_at: null });
    expect(path).toBe("/api/v1/apple-health/connect");
    expect(request?.method).toBe("POST");
    return reply({ token: "shortcut-token" });
  });
  const user = userEvent.setup();
  render(<StrictMode><AppleHealthPage /></StrictMode>);
  const connect = await screen.findByRole("button", { name: "Подключить Apple Health" });
  expect(connect).toBeDisabled();
  expect(fetchMock.mock.calls.every(([url]) => String(url).endsWith("/status"))).toBe(true);
  await user.click(screen.getByRole("checkbox"));
  await user.click(connect);
  expect(await screen.findByDisplayValue("shortcut-token")).toHaveAttribute("readonly");
  expect(screen.getByRole("link", { name: /Скачать команду/ })).toHaveAttribute("href", "/shortcuts/FitLog-Health.shortcut");
  expect(screen.getByDisplayValue(location.origin + "/api/v1/apple-health/sync")).toBeInTheDocument();
});

it("offers an existing connection an explicit disconnect that keeps its history", async () => {
  history.replaceState(null, "", "/apple-health#second-key");
  vi.spyOn(globalThis, "fetch").mockImplementation(async (path, request) => {
    if (String(path).endsWith("/status")) return reply({ enabled: true, last_synced_at: null });
    expect(path).toBe("/api/v1/apple-health/connection");
    expect(request?.method).toBe("DELETE");
    expect(new Headers(request?.headers).get("Authorization")).toBe("Bearer second-key");
    return new Response(null, { status: 204 });
  });
  render(<AppleHealthPage />);
  const user = userEvent.setup();
  expect(await screen.findByRole("button", { name: "Заменить ключ" })).toBeDisabled();
  await user.click(screen.getByRole("button", { name: "Отключить" }));
  await user.click(screen.getByRole("button", { name: "Подтвердить отключение" }));
  expect(await screen.findByText(/Apple Health отключён/)).toBeVisible();
  expect(screen.queryByRole("checkbox")).not.toBeInTheDocument();
});

it("directs a visitor without a private link to their profile without calling the API", async () => {
  const fetchMock = vi.spyOn(globalThis, "fetch");
  render(<AppleHealthPage />);
  expect(await screen.findByText(/Откройте новую ссылку/)).toBeVisible();
  expect(fetchMock).not.toHaveBeenCalled();
});

it("shows the private profile link instruction after a used or expired setup link", async () => {
  history.replaceState(null, "", "/apple-health#used-key");
  const fetchMock = vi.spyOn(globalThis, "fetch").mockResolvedValue(reply({}, 401));
  render(<AppleHealthPage />);
  expect(await screen.findByRole("alert")).toHaveTextContent("Откройте новую ссылку");
  expect(screen.queryByRole("checkbox")).not.toBeInTheDocument();
  expect(fetchMock).toHaveBeenCalledTimes(1);
  expect(location.hash).toBe("");
});

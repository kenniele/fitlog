import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";
import CoachPage from "./page";

const token = "A".repeat(43);
const training = [{
  name: "Силовая", duration_seconds: 3600,
  exercises: [{ name: "Жим лёжа", sets: [
    { type: "warmup", weight_kg: null, reps: 12, rir: null },
    { type: "working", weight_kg: 62.5, reps: 8, rir: 0 },
  ] }],
}];
const nutrition = { calories_kcal: 1800, protein_g: 90, fat_g: 40, carbohydrates_g: 270, fiber_g: null, fiber_incomplete: false };
const recovery = {
  sleep_seconds: 27900, sleep_performance_percent: 95, deep_seconds: null, rem_seconds: null,
  recovery_score: 83, hrv_ms: 55, resting_heart_rate_bpm: 50, daily_strain: 13.5,
};
const days = [
  { date: "2026-12-18", training: [], nutrition: { ...nutrition, calories_kcal: null }, recovery },
  { date: "2026-12-19", training, nutrition, recovery },
];
const report = { days, timezone: "Europe/Moscow", expires_at: "2099-01-01T00:00:00Z" };

function reply(data: unknown, status = 200) {
  return new Response(JSON.stringify({ data }), { status, headers: { "content-type": "application/json" } });
}

function visit(hash = token) {
  history.replaceState(null, "", "/coach#" + hash);
  render(<CoachPage />);
}

afterEach(() => {
  cleanup();
  history.replaceState(null, "", "/");
  vi.restoreAllMocks();
});

it("starts on the latest day, shows meals and sets, and loads only the selected date's meals", async () => {
  const request = vi.spyOn(globalThis, "fetch").mockImplementation(async (path) => {
    if (path === "/api/v1/coach") return reply(report);
    if (path === "/api/v1/coach/activities") return reply({ items: [
      { date: days[0].date, name: "Велосипед", duration_seconds: 900, strain: 10, average_hr_bpm: 140, distance_m: 5200 },
    ] });
    if (path === "/api/v1/coach/meals?date=2026-12-19") return reply({ items: [
      { meal: "Breakfast", name: "Омлет", description: "Омлет (200 г)", units: 2, ...nutrition, calories_kcal: 350 },
    ] });
    return reply({ items: [] });
  });
  const user = userEvent.setup();
  visit();
  expect(await screen.findByText(/Омлет \(200 г\)/)).toBeVisible();
  expect(screen.getByText("Завтрак")).toBeVisible();
  expect(screen.getByText("Жим лёжа")).toBeVisible();
  expect(screen.getByText("62,5 кг")).toBeVisible();
  expect(screen.getByText("RIR 0")).toBeVisible();
  expect(screen.getByText("Разминка")).toBeVisible();
  expect(screen.queryByText("Велосипед")).toBeNull();
  expect(screen.getAllByText(/1\s?800 ккал/)).toHaveLength(2);
  await user.click(screen.getByRole("button", { name: /18 декабря/ }));
  expect(await screen.findByText("Велосипед")).toBeVisible();
  expect(screen.getByText(/5,2 км/)).toBeVisible();
  expect(screen.queryByText(/Омлет/)).toBeNull();
  expect(screen.queryByText("Жим лёжа")).toBeNull();
  expect(request.mock.calls.map(([url]) => url).sort()).toEqual([
    "/api/v1/coach", "/api/v1/coach/activities", "/api/v1/coach/meals?date=2026-12-18", "/api/v1/coach/meals?date=2026-12-19",
  ]);
  for (const [url, options] of request.mock.calls) {
    expect(String(url)).not.toContain(token);
    expect(new Headers(options?.headers).get("Authorization")).toBe("Bearer " + token);
    expect(options).toMatchObject({ credentials: "omit", cache: "no-store", referrerPolicy: "no-referrer", redirect: "error" });
  }
});

it("only shows permitted sections, then removes all data on a hash change", async () => {
  const request = vi.spyOn(globalThis, "fetch").mockImplementation(async () =>
    reply({ ...report, days: [{ date: days[1].date, training }] }));
  visit();
  expect(await screen.findByText("Жим лёжа")).toBeVisible();
  expect(screen.queryByText("Питание")).toBeNull();
  expect(screen.queryByText(/Сон/)).toBeNull();
  history.replaceState(null, "", "/coach#bad");
  fireEvent(window, new HashChangeEvent("hashchange"));
  expect(await screen.findByRole("alert")).toHaveTextContent(/Ссылка недоступна/);
  expect(screen.queryByText("Жим лёжа")).toBeNull();
  expect(request).toHaveBeenCalledTimes(1);
});

it("handles provider failures independently and rechecks access on refresh and focus", async () => {
  let access = true;
  vi.spyOn(globalThis, "fetch").mockImplementation(async (path) => {
    if (path === "/api/v1/coach") return reply(report, access ? 200 : 401);
    if (path === "/api/v1/coach/activities") return reply({}, 429);
    return reply({}, 503);
  });
  visit();
  expect(await screen.findByText(/FatSecret временно недоступен/)).toBeVisible();
  expect(await screen.findByText(/WHOOP временно недоступен/)).toBeVisible();
  expect(screen.getByText("Жим лёжа")).toBeVisible();
  await userEvent.setup().click(screen.getByRole("button", { name: "Обновить" }));
  expect(await screen.findByText("Жим лёжа")).toBeVisible();
  access = false;
  fireEvent.focus(window);
  expect(await screen.findByRole("alert")).toHaveTextContent(/Ссылка недоступна/);
  expect(screen.queryByText("Жим лёжа")).toBeNull();
});

it.each(["meals", "activities"])("clears the whole report on %s 401", async (endpoint) => {
  vi.spyOn(globalThis, "fetch").mockImplementation(async (path) => {
    if (path === "/api/v1/coach") return reply(report);
    return reply({ items: [] }, String(path).includes(endpoint) ? 401 : 200);
  });
  visit();
  expect(await screen.findByRole("alert")).toHaveTextContent(/Ссылка недоступна/);
  expect(screen.queryByText("Жим лёжа")).toBeNull();
});

it("discards a late response from a previous link", async () => {
  let release!: (response: Response) => void;
  const pending = new Promise<Response>((resolve) => { release = resolve; });
  const request = vi.spyOn(globalThis, "fetch").mockImplementationOnce(() => pending)
    .mockImplementation(async () => reply({}, 401));
  visit();
  await waitFor(() => expect(request).toHaveBeenCalledTimes(1));
  history.replaceState(null, "", "/coach#" + "B".repeat(43));
  fireEvent(window, new HashChangeEvent("hashchange"));
  expect(await screen.findByRole("alert")).toBeVisible();
  release(reply(report));
  expect(request.mock.calls[0][1]?.signal?.aborted).toBe(true);
  expect(screen.queryByText("Жим лёжа")).toBeNull();
});

it("keeps the report available when a meal day leaves the sharing window after midnight", async () => {
  vi.spyOn(globalThis, "fetch").mockImplementation(async (path) => {
    if (path === "/api/v1/coach") return reply(report);
    return reply({ items: [] }, String(path).includes("meals") ? 403 : 200);
  });
  visit();
  expect(await screen.findByText(/FatSecret временно недоступен/)).toBeVisible();
  expect(screen.getByText("Жим лёжа")).toBeVisible();
});

const archive = { ...report, all_history: true, today: "2024-03-01", expires_at: null };
const march = { ...archive, days: [{ ...days[1], date: "2024-03-01" }] };
const february = { ...archive, days: [
  { ...days[0], date: "2024-02-01" },
  { ...days[0], date: "2024-02-29" },
] };

it("opens all history without a deadline and navigates to a leap day with matching meals and WHOOP", async () => {
  const request = vi.spyOn(globalThis, "fetch").mockImplementation(async (path) => {
    if (path === "/api/v1/coach") return reply(march);
    if (path === "/api/v1/coach?month=2024-02") return reply(february);
    if (path === "/api/v1/coach/activities?month=2024-02") return reply({ items: [
      { date: "2024-02-29", name: "Плавание", duration_seconds: 900, strain: 10, average_hr_bpm: 120, distance_m: 300 },
    ] });
    if (path === "/api/v1/coach/meals?date=2024-02-29") return reply({ items: [
      { meal: "Dinner", name: "Гречка", description: "Гречка (120 г)", units: 1, ...nutrition },
    ] });
    return reply({ items: [] });
  });
  const user = userEvent.setup();
  visit();
  expect(await screen.findByText("Жим лёжа")).toBeVisible();
  expect(screen.getByText(/до отзыва/)).toBeVisible();
  expect(screen.getByRole("heading", { name: /2024/ })).toBeVisible();
  expect(screen.getByRole("button", { name: "Следующий день" })).toBeDisabled();
  expect(screen.getByRole("button", { name: "Следующий месяц" })).toBeDisabled();
  expect(screen.getByLabelText("Перейти к дате")).toHaveAttribute("max", archive.today);
  await user.click(screen.getByRole("button", { name: "Предыдущий день" }));
  expect(await screen.findByText("Плавание")).toBeVisible();
  expect(screen.getByText("Гречка (120 г)")).toBeVisible();
  expect(screen.getByRole("heading", { name: "29 февраля" })).toBeVisible();
  expect(screen.queryByText("Жим лёжа")).toBeNull();
  expect(screen.getByRole("button", { name: "Следующий месяц" })).toBeEnabled();
  await user.click(screen.getByRole("button", { name: "Следующий день" }));
  expect(await screen.findByText("Жим лёжа")).toBeVisible();
  expect(screen.queryByText("Плавание")).toBeNull();
  expect(screen.queryByText(/Гречка/)).toBeNull();
  expect(screen.getByRole("heading", { name: /Сегодня, 1 марта/ })).toBeVisible();
  fireEvent.change(screen.getByLabelText("Перейти к дате"), { target: { value: "2024-03-02" } });
  expect(screen.getByLabelText("Перейти к дате")).toHaveValue(archive.today);
  expect(request.mock.calls.some(([url]) => String(url).includes("2024-03-02"))).toBe(false);
});

it("limits monthly controls to all-history links and supports permanent rolling windows", async () => {
  vi.spyOn(globalThis, "fetch").mockImplementation(async (path) =>
    path === "/api/v1/coach" ? reply({ ...report, all_history: false, today: days[1].date, expires_at: null }) : reply({ items: [] }));
  visit();
  expect(await screen.findByText(/до отзыва/)).toBeVisible();
  expect(screen.queryByRole("button", { name: "Предыдущий месяц" })).toBeNull();
  expect(screen.queryByLabelText("Перейти к дате")).toBeNull();
  await userEvent.setup().click(screen.getByRole("button", { name: "Предыдущий день" }));
  expect(screen.getByRole("button", { name: "Предыдущий день" })).toBeDisabled();
});

it("jumps by calendar and month across a year boundary and returns to the owner's today", async () => {
  const request = vi.spyOn(globalThis, "fetch").mockImplementation(async (path) => {
    if (path === "/api/v1/coach") return reply(march);
    if (path === "/api/v1/coach?month=2023-12") return reply({ ...archive, days: [{ ...days[0], date: "2023-12-31" }] });
    if (path === "/api/v1/coach?month=2024-01") return reply({ ...archive, days: [{ ...days[0], date: "2024-01-31" }] });
    if (path === "/api/v1/coach?month=2024-02") return reply(february);
    return reply({ items: [] });
  });
  const user = userEvent.setup();
  visit();
  fireEvent.change(await screen.findByLabelText("Перейти к дате"), { target: { value: "2024-01-31" } });
  expect(await screen.findByRole("heading", { name: "31 января" })).toBeVisible();
  await user.click(screen.getByRole("button", { name: "Предыдущий месяц" }));
  expect(await screen.findByRole("heading", { name: /2023/ })).toBeVisible();
  expect(screen.getByLabelText("Перейти к дате")).toHaveValue("2023-12-31");
  await user.click(screen.getByRole("button", { name: "Следующий месяц" }));
  await user.click(await screen.findByRole("button", { name: "Следующий месяц" }));
  expect(await screen.findByRole("heading", { name: "29 февраля" })).toBeVisible();
  await user.click(screen.getByRole("button", { name: "Сегодня" }));
  expect(await screen.findByText("Жим лёжа")).toBeVisible();
  expect(request.mock.calls.filter(([url]) => url === "/api/v1/coach")).toHaveLength(2);
});

it("hides stale details during a month request and lets the coach return after an error", async () => {
  let release!: (response: Response) => void;
  const pending = new Promise<Response>((resolve) => { release = resolve; });
  vi.spyOn(globalThis, "fetch").mockImplementation(async (path) => {
    if (path === "/api/v1/coach") return reply(march);
    if (path === "/api/v1/coach?month=2024-02") return pending;
    return reply({ items: [] });
  });
  const user = userEvent.setup();
  visit();
  await user.click(await screen.findByRole("button", { name: "Предыдущий месяц" }));
  expect(screen.queryByText("Жим лёжа")).toBeNull();
  release(reply({}, 503));
  expect(await screen.findByRole("alert")).toHaveTextContent(/Не удалось загрузить/);
  await user.click(screen.getByRole("button", { name: "Сегодня" }));
  expect(await screen.findByText("Жим лёжа")).toBeVisible();
});

it("resets the archive on a link change and ignores a late denial for the old link", async () => {
  let release!: (response: Response) => void;
  const pending = new Promise<Response>((resolve) => { release = resolve; });
  const request = vi.spyOn(globalThis, "fetch").mockImplementation(async (path, options) => {
    if (path === "/api/v1/coach?month=2024-02") return pending;
    if (path !== "/api/v1/coach") return reply({ items: [] });
    const bearer = new Headers(options?.headers).get("Authorization");
    if (bearer === "Bearer " + token) return reply(march);
    return reply({ ...report, all_history: false, today: days[1].date });
  });
  visit();
  await userEvent.setup().click(await screen.findByRole("button", { name: "Предыдущий месяц" }));
  const old = request.mock.calls.find(([url]) => url === "/api/v1/coach?month=2024-02");
  history.replaceState(null, "", "/coach#" + "B".repeat(43));
  fireEvent(window, new HashChangeEvent("hashchange"));
  expect(await screen.findByRole("heading", { name: "Сегодня, 19 декабря" })).toBeVisible();
  expect(old?.[1]?.signal?.aborted).toBe(true);
  release(reply({}, 401));
  await pending;
  expect(screen.queryByLabelText("Перейти к дате")).toBeNull();
  expect(screen.getByText("Жим лёжа")).toBeVisible();
});

it("supports a timed full-history grant and disables navigation before the earliest calendar date", async () => {
  vi.spyOn(globalThis, "fetch").mockImplementation(async (path) => {
    if (path === "/api/v1/coach") return reply({ ...march, expires_at: report.expires_at });
    if (path === "/api/v1/coach?month=0001-01") {
      return reply({ ...archive, expires_at: report.expires_at, days: [{ ...days[0], date: "0001-01-01" }] });
    }
    return reply({ items: [] });
  });
  visit();
  fireEvent.change(await screen.findByLabelText("Перейти к дате"), { target: { value: "0001-01-01" } });
  expect(await screen.findByRole("heading", { name: "1 января" })).toBeVisible();
  expect(screen.getByRole("button", { name: "Предыдущий день" })).toBeDisabled();
  expect(screen.getByRole("button", { name: "Предыдущий месяц" })).toBeDisabled();
  expect(screen.getByText(/Доступ до .*2099/)).toBeVisible();
});

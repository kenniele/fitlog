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

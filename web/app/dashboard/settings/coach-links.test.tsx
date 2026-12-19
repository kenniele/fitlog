import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";
import SettingsPage from "@/app/dashboard/settings/page";

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

const endpoint = "/api/v1/settings/coach-links";
const defaults = { label: "", history_days: 14, expires_days: 30, nutrition: true, training: true, recovery: true };
const initial = { id: 8, label: "Зал", expires_at: "2030-07-14T05:30:00Z", history_days: 7, nutrition: false, training: true, recovery: false };

function setup(failList = false) {
  const links: Array<Omit<typeof initial, "expires_at"> & { expires_at: string | null; all_history?: boolean }> = [initial];
  const requests: { method: string; url: string; body?: object }[] = [];
  vi.spyOn(globalThis, "fetch").mockImplementation(async (input, request) => {
    const url = String(input);
    if (url.endsWith("/settings")) return Response.json({ data: { timezone: "Europe/Moscow", first_day_of_week: 1, units: "metric" } });
    if (url.endsWith("/sources")) return Response.json({ data: [] });
    const method = request?.method ?? "GET";
    const body = request?.body && JSON.parse(String(request.body));
    requests.push({ method, url, body });
    if (method === "DELETE") {
      links.splice(links.findIndex(({ id }) => url === endpoint + "/" + id), 1);
      return new Response(null, { status: 204 });
    }
    if (method === "POST") {
      const link = {
        id: links.length + 8, label: body.label, nutrition: body.nutrition, training: body.training, recovery: body.recovery,
        all_history: Boolean(body.all_history), history_days: body.all_history ? 0 : body.history_days,
        expires_at: body.never_expires ? null : "2030-07-10T18:00:00Z",
      };
      links.unshift(link);
      return Response.json({ data: { link, path: "/coach#test-token-" + link.id } });
    }
    if (failList) return Response.json({ error: { message: "Ссылки временно недоступны" } }, { status: 503 });
    return Response.json({ data: { items: [...links] } });
  });

  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const user = userEvent.setup();
  render(<QueryClientProvider client={client}><SettingsPage /></QueryClientProvider>);
  return { client, requests, user };
}

it("creates scoped links, retains the first URL and keeps secrets out of the query cache", async () => {
  const { client, requests, user } = setup();
  expect(await screen.findByText("Зал")).toBeVisible();
  expect(screen.queryByRole("link", { name: /Посмотреть/ })).toBeNull();
  await user.click(screen.getByRole("button", { name: "Новая ссылка" }));
  const dialog = within(screen.getByRole("dialog"));
  for (const name of ["Питание", "Тренировки", "Восстановление"]) {
    const checkbox = dialog.getByRole("checkbox", { name });
    expect(checkbox).toBeChecked();
    await user.click(checkbox);
  }
  expect(dialog.getByRole("button", { name: "Создать ссылку" })).toBeDisabled();
  await user.click(dialog.getByRole("checkbox", { name: /Питание/ }));
  await user.type(dialog.getByRole("textbox", { name: /Подпись/ }), " Нутрициолог ");
  await user.selectOptions(dialog.getByRole("combobox", { name: /История/ }), "30");
  await user.selectOptions(dialog.getByRole("combobox", { name: /Срок действия/ }), "7");
  await user.click(dialog.getByRole("button", { name: "Создать ссылку" }));

  const url = window.location.origin + "/coach#test-token-9";
  expect(await screen.findByDisplayValue(url)).toHaveAttribute("readonly");
  expect(requests).toContainEqual({ method: "POST", url: endpoint, body: {
    ...defaults, label: "Нутрициолог", history_days: 30, expires_days: 7, training: false, recovery: false,
  } });
  const preview = screen.getByRole("link", { name: /Посмотреть/ });
  expect(preview).toHaveAttribute("href", url);
  expect(preview).toHaveAttribute("target", "_blank");
  expect(preview).toHaveAttribute("rel", expect.stringContaining("noreferrer"));
  vi.spyOn(navigator.clipboard, "writeText").mockRejectedValueOnce(new Error("denied"));
  await user.click(screen.getByRole("button", { name: "Скопировать" }));
  expect(await screen.findByRole("alert")).toHaveTextContent(/вручную/);
  expect(screen.getByDisplayValue(url)).toBeVisible();
  expect(window.dispatchEvent(new Event("beforeunload", { cancelable: true }))).toBe(false);

  await user.click(screen.getByRole("button", { name: "Новая ссылка" }));
  await user.click(screen.getByRole("button", { name: "Создать ссылку" }));
  expect(await screen.findByDisplayValue(window.location.origin + "/coach#test-token-10")).toBeVisible();
  expect(requests).toContainEqual({ method: "POST", url: endpoint, body: defaults });
  await user.click(within(screen.getByText("Нутрициолог").closest("li")!).getByRole("button", { name: "Скопировать" }));
  expect(await navigator.clipboard.readText()).toBe(url);
  await user.click(within(screen.getByText("Ссылка №10").closest("li")!).getByRole("button", { name: "Скопировать" }));
  expect(window.dispatchEvent(new Event("beforeunload", { cancelable: true }))).toBe(true);
  expect(JSON.stringify(client.getQueryCache().getAll().map(({ state }) => state))).not.toContain("test-token");
  expect(JSON.stringify(client.getMutationCache().getAll().map(({ state }) => state))).not.toContain("test-token");
});

it("revokes only the selected link after confirmation", async () => {
  const { requests, user } = setup();
  await user.click(await screen.findByRole("button", { name: /Отозвать/ }));
  const dialog = within(screen.getByRole("dialog"));
  expect(dialog.getByText(/Зал/)).toBeVisible();
  expect(requests.some(({ method }) => method === "DELETE")).toBe(false);
  await user.click(dialog.getByRole("button", { name: "Отозвать" }));
  expect(await screen.findByText(/Активных ссылок нет/)).toBeVisible();
  expect(requests).toContainEqual({ method: "DELETE", url: endpoint + "/8", body: undefined });
});

it("keeps personal settings usable if the list is unavailable", async () => {
  const { user } = setup(true);
  expect(await screen.findByRole("alert")).toHaveTextContent("Ссылки временно недоступны");
  const calories = screen.getByLabelText("Калории, ккал");
  await user.type(calories, "2400");
  expect(calories).toHaveValue(2400);
  expect(screen.getByRole("button", { name: "Сохранить настройки" })).toBeEnabled();
});

it("refuses a link outside the coach page without losing the form", async () => {
  const { user } = setup();
  await screen.findByText("Зал");
  await user.click(screen.getByRole("button", { name: "Новая ссылка" }));
  const label = screen.getByRole("textbox", { name: /Подпись/ });
  await user.type(label, "Тренер");
  vi.mocked(globalThis.fetch).mockResolvedValueOnce(Response.json({ data: { link: initial, path: "//example.org/coach#wrong" } }));
  await user.click(screen.getByRole("button", { name: "Создать ссылку" }));
  expect(await screen.findByRole("alert")).toHaveTextContent("некорректную ссылку");
  expect(label).toHaveValue("Тренер");
  expect(screen.queryByRole("link", { name: /Посмотреть/ })).toBeNull();
});

it.each([
  { all: true, forever: true, expected: { all_history: true, never_expires: true } },
  { all: true, forever: false, expected: { all_history: true, expires_days: 90 } },
  { all: false, forever: true, expected: { history_days: 7, never_expires: true } },
])("shares history and duration independently (all=$all, forever=$forever)", async ({ all, forever, expected }) => {
  const { requests, user } = setup();
  expect(await screen.findByText(/Последние 7 дней · Доступ до/)).toBeVisible();
  await user.click(screen.getByRole("button", { name: "Новая ссылка" }));
  const dialog = within(screen.getByRole("dialog"));
  const history = dialog.getByRole("combobox", { name: "История" });
  const duration = dialog.getByRole("combobox", { name: "Срок действия" });
  const never = dialog.getByRole("checkbox", { name: "Без срока действия" });
  expect(history).toHaveValue("14");
  expect(duration).toHaveValue("30");
  expect(never).not.toBeChecked();

  await user.selectOptions(history, "Вся история");
  expect(dialog.getByText(/все прошлые и новые записи/)).toBeVisible();
  if (!all) await user.selectOptions(history, "7");
  await user.selectOptions(duration, "90");
  await user.click(never);
  expect(duration).toBeDisabled();
  expect(dialog.getByText(/пока вы не отзовёте ссылку/)).toBeVisible();
  if (!forever) {
    await user.click(never);
    expect(duration).toBeEnabled();
    expect(duration).toHaveValue("90");
  }
  await user.click(dialog.getByRole("button", { name: "Создать ссылку" }));
  const row = (await screen.findByText("Ссылка №9")).closest("li")!;
  expect(requests).toContainEqual({ method: "POST", url: endpoint, body: {
    label: "", nutrition: true, training: true, recovery: true, ...expected,
  } });
  expect(row).toHaveTextContent(all ? "Вся история" : "Последние 7 дней");
  expect(row).toHaveTextContent(forever ? "Без срока действия" : "Доступ до");
  expect(within(row).getByRole("button", { name: /Отозвать/ })).toBeEnabled();
});

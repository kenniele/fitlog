"use client";

import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { ChevronLeft, ChevronRight, RefreshCw } from "lucide-react";
import { APIError, apiFetch } from "@/lib/api";
import { formatDuration, formatNumber, formatPercent } from "@/lib/format";
import styles from "./report.module.css";

type Value = number | null;
type Macros = { calories_kcal: Value; protein_g: Value; fat_g: Value; carbohydrates_g: Value };
type Nutrition = Macros & { fiber_g: Value; fiber_incomplete: boolean };
type Recovery = {
  sleep_seconds: Value; sleep_performance_percent: Value; deep_seconds: Value; rem_seconds: Value;
  recovery_score: Value; hrv_ms: Value; resting_heart_rate_bpm: Value; daily_strain: Value;
};
const setNames = { warmup: "Разминка", working: "Рабочий", drop: "Дроп-сет" };
type ExerciseSet = { type: keyof typeof setNames; weight_kg: Value; reps: Value; rir: Value };
type Workout = { name: string; duration_seconds: Value; exercises: { name: string; sets: ExerciseSet[] }[] };
type Day = { date: string; nutrition?: Nutrition; training?: Workout[]; recovery?: Recovery };
type Report = { timezone: string; today: string; all_history: boolean; expires_at: string | null; days: Day[] };
const meals = { Breakfast: "Завтрак", Lunch: "Обед", Dinner: "Ужин", Other: "Перекусы" };
type Food = Macros & { meal: keyof typeof meals; name: string; description: string; units: Value };
type Activity = { date: string; name: string; duration_seconds: Value; strain: Value; average_hr_bpm: Value; distance_m: Value };

type Access = { token: string; revision: number; deny: () => void };

// Each link owns its requests and results. Neither the token nor the report enters the dashboard cache.
function useReportData<T>(path: string, access: Access) {
  const [result, setResult] = useState<{ path: string; data: T | "error" }>();
  // Hide the previous month immediately, even before the next request starts.
  const data = result?.path === path ? result.data : "loading";
  const [pending, setPending] = useState(true);
  useEffect(() => {
    const controller = new AbortController();
    setPending(true);
    const { signal } = controller;
    apiFetch<T>(path, {
      signal, credentials: "omit", redirect: "error", referrerPolicy: "no-referrer",
      headers: { Authorization: "Bearer " + access.token },
    }).then((data) => {
      if (!signal.aborted) setResult({ path, data });
    }).catch((error) => {
      if (signal.aborted) return;
      if (error instanceof APIError && [401, 410].includes(error.status)) access.deny();
      else setResult({ path, data: "error" });
    }).finally(() => {
      if (!signal.aborted) setPending(false);
    });
    return () => controller.abort();
  }, [path, access]);
  return { data, pending: pending || data === "loading" } as const;
}

export default function CoachPage() {
  const [token, setToken] = useState<string | null>(null);
  const deny = useCallback(() => setToken(""), []);

  useEffect(() => {
    const readLink = () => {
      const key = location.hash.slice(1);
      setToken(/^[A-Za-z0-9_-]{43}$/.test(key) ? key : "");
    };
    readLink();
    window.addEventListener("hashchange", readLink);
    return () => window.removeEventListener("hashchange", readLink);
  }, []);

  return <main className={styles.page}>
    <div className={styles.sheet}>
      {token ? <Journal key={token} token={token} deny={deny} /> : <>
        <h1 className={styles.brand}>FitLog</h1>
        {token === null ? <p role="status">Открываем отчёт…</p> :
          <p role="alert">Ссылка недоступна. Попросите владельца дневника прислать новую ссылку.</p>}
      </>}
    </div>
  </main>;
}

function monthQuery(month: string) {
  return month ? "?month=" + month : "";
}

function Journal({ token, deny }: { token: string; deny: () => void }) {
  const [revision, setRevision] = useState(0);
  const [{ month, selected }, navigate] = useState({ month: "", selected: "" });
  const access = useMemo(() => ({ token, revision, deny }), [token, revision, deny]);
  const { data: report, pending } = useReportData<Report>("/coach" + monthQuery(month), access);
  const refresh = useCallback(() => setRevision((n) => n + 1), []);
  const expires = typeof report === "object" && report.expires_at ? Date.parse(report.expires_at) : null;

  function select(date: string) {
    if (typeof report !== "object") return;
    const target = date.slice(0, 7);
    navigate({
      month: report.all_history && target !== report.today.slice(0, 7) ? target : "",
      selected: date === report.today ? "" : date,
    });
  }

  useEffect(() => {
    window.addEventListener("focus", refresh);
    return () => window.removeEventListener("focus", refresh);
  }, [refresh]);

  useEffect(() => {
    if (expires == null) return;
    const deadline = expires;
    let timer: number;
    function checkExpiry() {
      const remaining = deadline - Date.now();
      if (remaining > 0) timer = window.setTimeout(checkExpiry, Math.min(remaining, 2_147_483_647));
      else deny();
    }
    checkExpiry();
    return () => clearTimeout(timer);
  }, [expires, deny]);

  return <>
    <header className={styles.header}>
      <strong className={styles.brand}>FitLog</strong>
      <h1>Отчёт для тренера</h1>
      <button onClick={refresh} disabled={pending}><RefreshCw size={16} aria-hidden />{pending ? "Обновляем…" : "Обновить"}</button>
    </header>
    {report === "loading" ? <p role="status">Открываем отчёт…</p> :
      report === "error" || !report.days.length ? <>
        {report === "error" ? <p role="alert">Не удалось загрузить отчёт. Нажмите «Обновить», чтобы попробовать снова.</p> :
          <p>За этот период записей нет.</p>}
        {month && <button onClick={() => navigate({ month: "", selected: "" })}>Сегодня</button>}
      </> :
      <ReportView report={report} access={access} selected={selected} select={select} />}
  </>;
}

const dayFormat = new Intl.DateTimeFormat("ru-RU", { day: "numeric", month: "long", timeZone: "UTC" });
const monthFormat = new Intl.DateTimeFormat("ru-RU", { month: "long", year: "numeric", timeZone: "UTC" });
const weekday = new Intl.DateTimeFormat("ru-RU", { weekday: "short", timeZone: "UTC" });
const amount = (value: Value, unit: string) => formatNumber(value, { maximumFractionDigits: 2 }, " " + unit);

const firstDate = "0001-01-01";

// These are calendar dates in the owner's timezone. Use UTC arithmetic to avoid browser timezone and DST shifts.
function shiftDate(date: string, step: number, unit: "day" | "month") {
  const next = new Date(date);
  if (unit === "month") {
    const day = next.getUTCDate();
    next.setUTCMonth(next.getUTCMonth() + step + 1, 0);
    next.setUTCDate(Math.min(day, next.getUTCDate()));
  } else {
    next.setUTCDate(next.getUTCDate() + step);
  }
  return next.toISOString().slice(0, 10);
}

function ArchiveControls({ date, today, select }: { date: string; today: string; select: (date: string) => void }) {
  const month = date.slice(0, 7);
  function shiftMonth(step: number) {
    const target = shiftDate(date, step, "month");
    select(target > today ? today : target);
  }
  return <div className={styles.archive}>
    <div className={styles.month}>
      <button aria-label="Предыдущий месяц" disabled={month === firstDate.slice(0, 7)} onClick={() => shiftMonth(-1)}><ChevronLeft /></button>
      <h2 aria-live="polite">{monthFormat.format(new Date(date))}</h2>
      <button aria-label="Следующий месяц" disabled={month >= today.slice(0, 7)} onClick={() => shiftMonth(1)}><ChevronRight /></button>
    </div>
    <div className={styles.calendar}>
      <label>Дата
        <input type="date" aria-label="Перейти к дате" min={firstDate} max={today} value={date} onChange={(event) => {
          const value = event.currentTarget.value;
          if (value.length === 10 && value >= firstDate && value <= today && event.currentTarget.validity.valid) select(value);
        }} />
      </label>
      <button onClick={() => select(today)} disabled={date === today}>Сегодня</button>
    </div>
  </div>;
}

function ReportView({ report, access, selected, select }: {
  report: Report; access: Access; selected: string; select: (date: string) => void;
}) {
  const { days, timezone, all_history: archive } = report;
  const last = days[days.length - 1];
  const today = report.today ?? last.date;
  const day = days.find((item) => item.date === selected) ?? last;
  const start = archive ? firstDate : days[0].date;
  const range = dayFormat.formatRange(new Date(days[0].date), new Date(last.date));
  const expiry = report.expires_at && new Date(report.expires_at).toLocaleString("ru-RU", { dateStyle: "long", timeStyle: "short", timeZone: timezone });
  return <>
    {archive && <ArchiveControls date={day.date} today={today} select={select} />}
    <div className={styles.period}>
      {archive ? <p>{range}</p> : <h2>{range}</h2>}
      <p>{timezone} · Только чтение</p>
    </div>
    <Summary days={days} />
    <Timeline days={days} active={day} select={select} />
    <div className={styles.navigation}>
      <h2 aria-live="polite">{day.date === today && "Сегодня, "}{dayFormat.format(new Date(day.date))}</h2>
      <button aria-label="Предыдущий день" disabled={day.date <= start} onClick={() => select(shiftDate(day.date, -1, "day"))}><ChevronLeft /></button>
      <button aria-label="Следующий день" disabled={day.date >= today} onClick={() => select(shiftDate(day.date, 1, "day"))}><ChevronRight /></button>
    </div>
    <div className={styles.columns}>
      {day.nutrition && <FoodLog key={day.date} date={day.date} totals={day.nutrition} access={access} />}
      {(day.training || day.recovery) && <div>
        {day.training && <Training workouts={day.training} />}
        {day.recovery && <Health metrics={day.recovery} date={day.date} month={archive ? day.date.slice(0, 7) : ""} access={access} />}
      </div>}
    </div>
    <footer>{expiry ? `Доступ до ${expiry} (${timezone}).` : "Доступ без срока действия, до отзыва владельцем."} Не пересылайте личную ссылку.</footer>
  </>;
}

function Summary({ days }: { days: Day[] }) {
  const scope = days[0];
  const workouts = days.flatMap((day) => day.training ?? []);
  const sets = workouts.flatMap((workout) => workout.exercises).flatMap((ex) => ex.sets);
  function average(label: string, pick: (day: Day) => Value | undefined, format: (value: Value) => string) {
    const values = days.map(pick).filter((value): value is number => value != null);
    const mean = values.length ? values.reduce((sum, value) => sum + value, 0) / values.length : null;
    return <div><dt>{label}</dt><dd>{format(mean)}</dd><small>{values.length ? `Среднее за ${values.length} из ${days.length} дн.` : "За весь период"}</small></div>;
  }
  return <dl className={styles.summary}>
    {scope.nutrition && <>
      {average("Питание", (day) => day.nutrition?.calories_kcal, (n) => formatNumber(n, { maximumFractionDigits: 0 }, " ккал"))}
      {average("Белок", (day) => day.nutrition?.protein_g, (n) => amount(n, "г"))}
    </>}
    {scope.training && <>
      <div><dt>Тренировки</dt><dd>{workouts.length}</dd><small>За весь период</small></div>
      <div><dt>Рабочие подходы</dt><dd>{sets.filter((set) => set.type !== "warmup").length}</dd><small>Включая дроп-сеты</small></div>
    </>}
    {scope.recovery && <>
      {average("Сон за ночь", (day) => day.recovery?.sleep_seconds, formatDuration)}
      {average("Восстановление", (day) => day.recovery?.recovery_score, formatPercent)}
    </>}
  </dl>;
}

function Timeline({ days, active, select }: { days: Day[]; active: Day; select: (date: string) => void }) {
  const selected = useRef<HTMLButtonElement>(null);
  useEffect(() => {
    const reveal = () => {
      const button = selected.current;
      const strip = button?.parentElement;
      if (!button || !strip) return;
      // Keep whole columns in view so a clipped calorie value cannot be mistaken for a smaller one.
      const columns = Math.max(1, Math.floor(strip.clientWidth / 70));
      strip.style.setProperty("--day-width", 100 / columns + "%");
      const right = button.offsetLeft + button.offsetWidth;
      if (button.offsetLeft < strip.scrollLeft) strip.scrollLeft = button.offsetLeft;
      else if (right > strip.scrollLeft + strip.clientWidth) strip.scrollLeft = right - strip.clientWidth;
    };
    reveal();
    window.addEventListener("resize", reveal);
    return () => window.removeEventListener("resize", reveal);
  }, [active.date]);
  const compact = (n: Value | undefined) => n == null ? "—" : formatNumber(n);
  return <div className={styles.timeline}>
    <div className={styles.legend}>
      <b>Дата</b>
      {active.nutrition && <span>ккал</span>}
      {active.training && <span>Тренировки</span>}
      {active.recovery && <><span>Сон, ч</span><span>Нагрузка</span></>}
    </div>
    <div className={styles.dates} role="group" aria-label="Выберите день">
      {days.map((day) => <button key={day.date} aria-pressed={day === active}
        ref={day === active ? selected : undefined} onClick={() => select(day.date)}>
        <b><span aria-hidden>{weekday.format(new Date(day.date))}</span>
          <span className="sr-only">{dayFormat.format(new Date(day.date))}</span><strong aria-hidden>{day.date.slice(-2)}</strong>
        </b>
        {day.nutrition && <span>{day.nutrition.calories_kcal == null ? "—" : compact(Math.round(day.nutrition.calories_kcal))}<span className="sr-only"> ккал</span></span>}
        {day.training && <span><span className="sr-only">Тренировки </span>{day.training.length}</span>}
        {day.recovery && <>
          <span><span className="sr-only">Сон в часах </span>{compact(day.recovery.sleep_seconds == null ? null : day.recovery.sleep_seconds / 3600)}</span>
          <span><span className="sr-only">Нагрузка </span>{compact(day.recovery.daily_strain)}</span>
        </>}
      </button>)}
    </div>
  </div>;
}

function FoodLog({ date, totals, access }: { date: string; totals: Nutrition; access: Access }) {
  const { data: food } = useReportData<{ items: Food[] }>("/coach/meals?date=" + date, access);
  return <section>
    <h3>Питание</h3>
    <dl className={styles.metrics}>
      <div><dt>Энергия</dt><dd>{amount(totals.calories_kcal, "ккал")}</dd></div>
      <div><dt>Белки</dt><dd>{amount(totals.protein_g, "г")}</dd></div>
      <div><dt>Жиры</dt><dd>{amount(totals.fat_g, "г")}</dd></div>
      <div><dt>Углеводы</dt><dd>{amount(totals.carbohydrates_g, "г")}</dd></div>
      <div><dt>Клетчатка</dt><dd>{amount(totals.fiber_g, "г")}{totals.fiber_incomplete && " (неполные данные)"}</dd></div>
    </dl>
    <p>Итоги дня из FitLog. Продукты из FatSecret могут обновиться раньше.</p>
    {food === "loading" ? <p role="status">Загружаем продукты…</p> :
      food === "error" ? <p role="status">FatSecret временно недоступен. Обновите отчёт позже.</p> :
      !food.items.length ? <p>В FatSecret за этот день нет записей о продуктах.</p> :
      Object.entries(meals).map(([key, title]) => {
        const items = food.items.filter((item) => item.meal === key);
        return items.length > 0 && <div key={key}>
          <h4>{title}</h4>
          <ul>{items.map((item, index) => {
            const portion = item.description || (item.units != null ? amount(item.units, "ед.") : "");
            const fullName = portion.toLowerCase().includes(item.name.toLowerCase());
            return <li key={index} className={styles.food}>
              <b>{fullName ? portion : item.name}{!fullName && portion && " · " + portion}</b>
              <span>{amount(item.calories_kcal, "ккал")}</span>
              <small>Б {amount(item.protein_g, "г")} · Ж {amount(item.fat_g, "г")} · У {amount(item.carbohydrates_g, "г")}</small>
            </li>;
          })}</ul>
        </div>;
      })}
  </section>;
}

function Training({ workouts }: { workouts: Workout[] }) {
  return <section>
    <h3>Тренировки</h3>
    {!workouts.length && <p>Завершённых тренировок за этот день нет.</p>}
    {workouts.map((workout, index) => <div key={index}>
      <h4>{workout.name}{workout.duration_seconds != null && " · " + formatDuration(workout.duration_seconds)}</h4>
      {!workout.exercises.length && <p>Нет записей о подходах.</p>}
      {workout.exercises.map((exercise, i) => <div key={i}>
        <b className={styles.exercise}>{exercise.name}</b>
        <ol>{exercise.sets.map((set, j) => <li className={styles.set} key={j}>
          <span>{setNames[set.type]}</span>
          <b>{set.weight_kg != null && <span>{amount(set.weight_kg, "кг")}</span>}
            {set.weight_kg != null && set.reps != null && " × "}
            {set.reps != null ? amount(set.reps, "повт.") : set.weight_kg == null && "Без данных"}</b>
          {set.rir != null && <span>RIR {formatNumber(set.rir)}</span>}
        </li>)}</ol>
      </div>)}
    </div>)}
  </section>;
}

function Health({ metrics, date, month, access }: { metrics: Recovery; date: string; month: string; access: Access }) {
  const { data: activities } = useReportData<{ items: Activity[] }>("/coach/activities" + monthQuery(month), access);
  const items = typeof activities === "object" ? activities.items.filter((item) => item.date === date) : [];
  return <section>
    <h3>Сон и восстановление</h3>
    <dl className={styles.metrics}>
      <div><dt>Ночной сон</dt><dd>{formatDuration(metrics.sleep_seconds)}</dd></div>
      <div><dt>Выполнение нормы сна</dt><dd>{formatPercent(metrics.sleep_performance_percent)}</dd></div>
      <div><dt>Глубокий сон</dt><dd>{formatDuration(metrics.deep_seconds)}</dd></div>
      <div><dt>Быстрый сон</dt><dd>{formatDuration(metrics.rem_seconds)}</dd></div>
      <div><dt>Восстановление</dt><dd>{formatPercent(metrics.recovery_score)}</dd></div>
      <div><dt>Вариабельность пульса</dt><dd>{amount(metrics.hrv_ms, "мс")}</dd></div>
      <div><dt>Пульс в покое</dt><dd>{amount(metrics.resting_heart_rate_bpm, "уд/мин")}</dd></div>
      <div><dt>Нагрузка за день</dt><dd>{metrics.daily_strain == null ? "Без данных" : formatNumber(metrics.daily_strain) + " / 21"}</dd></div>
    </dl>
    <h4>Активность WHOOP</h4>
    {activities === "loading" ? <p role="status">Загружаем активности…</p> :
      activities === "error" ? <p role="status">WHOOP временно недоступен. Обновите отчёт позже.</p> :
      !items.length ? <p>За этот день нет записей об активности.</p> : <>
        <ul>{items.map((item, index) => <li className={styles.food} key={index}>
          <b>{item.name}</b><span>{formatDuration(item.duration_seconds)}</span>
          <small>{[
            item.strain != null && "Нагрузка " + formatNumber(item.strain),
            item.average_hr_bpm != null && "Средний пульс " + amount(item.average_hr_bpm, "уд/мин"),
            item.distance_m != null && amount(item.distance_m / 1000, "км"),
          ].filter(Boolean).join(" · ")}</small>
        </li>)}</ul>
        <p>Записи WHOOP могут совпадать с занятиями в FitLog.</p>
      </>}
  </section>;
}

"use client";
import { useState } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import { apiFetch, listItems, type ListResponse } from "@/lib/api";
import type { WorkoutSession } from "@/lib/types";
import { Button } from "@/components/ui/button";
import { InlineError } from "@/components/ui/states";
import { SubjectPreview, type Selection } from "./selection";
import { isPulldown, readArtifact, type MotionResult } from "./timeline";
import { labels, type Analysis } from "./types";

export function SetPicker({
  value,
  onChange,
}: {
  value: string;
  onChange: (value: string) => void;
}) {
  const [session, setSession] = useState("");
  const [page, setPage] = useState(1);
  const sessions = useQuery({
    queryKey: ["motion-workouts", page],
    queryFn: () =>
      apiFetch<ListResponse<WorkoutSession>>(
        "/workout-sessions?page_size=30&page=" + page,
      ),
  });
  const detail = useQuery({
    queryKey: ["workout-session", session],
    queryFn: () => apiFetch<WorkoutSession>("/workout-sessions/" + session),
    enabled: !!session,
  });
  return (
    <div className="ml-picker">
      <label>
        Тренировка
        <select
          value={session}
          onChange={(e) => {
            setSession(e.target.value);
            onChange("");
          }}
        >
          <option value="">Выберите тренировку</option>
          {listItems(sessions.data).map((s) => (
            <option key={s.id} value={s.id}>
              {(
                s.actual_date ??
                s.date ??
                s.started_at ??
                s.scheduled_at
              )?.slice(0, 10)}{" "}
              · {s.template_name ?? s.plan_name ?? "Тренировка"}
            </option>
          ))}
        </select>
      </label>
      {(page > 1 || listItems(sessions.data).length === 30) && (
        <div>
          <button
            type="button"
            disabled={page === 1}
            onClick={() => setPage(page - 1)}
          >
            Новее
          </button>{" "}
          <button
            type="button"
            disabled={listItems(sessions.data).length < 30}
            onClick={() => setPage(page + 1)}
          >
            Раньше
          </button>
        </div>
      )}
      {session && (
        <label>
          Выполненный подход
          <select value={value} onChange={(e) => onChange(e.target.value)}>
            <option value="">Выберите подход</option>
            {detail.data?.exercises
              ?.filter((ex) => isPulldown(ex.exercise_name ?? ex.name ?? ""))
              .flatMap(
                (ex) =>
                  ex.sets?.map((s, i) =>
                    s.id && (s.completed || s.completed_at) ? (
                      <option key={s.id} value={s.id}>
                        {ex.exercise_name ?? ex.name} · №{i + 1}
                      </option>
                    ) : null,
                  ) ?? [],
              )}
          </select>
        </label>
      )}
      <InlineError error={sessions.error ?? detail.error} />
    </div>
  );
}

export function EditLink({
  analysis,
  onDone,
}: {
  analysis: Analysis;
  onDone: () => void;
}) {
  const [value, setValue] = useState("");
  const change = useMutation({
    mutationFn: (id: number | null) =>
      apiFetch("/motion-lab/analyses/" + analysis.id + "/link", {
        method: "PATCH",
        body: { workout_set_id: id },
      }),
    onSuccess: onDone,
  });
  return (
    <details className="ml-edit">
      <summary>
        {analysis.workout_set_id
          ? "Привязан подход №" + analysis.workout_set_id
          : "Привязать к тренировке"}
      </summary>
      <SetPicker value={value} onChange={setValue} />
      <Button
        size="sm"
        disabled={!value || change.isPending}
        onClick={() => change.mutate(Number(value))}
      >
        Привязать
      </Button>{" "}
      {analysis.workout_set_id && (
        <Button
          size="sm"
          disabled={change.isPending}
          onClick={() => change.mutate(null)}
        >
          Отвязать
        </Button>
      )}
      <InlineError error={change.error} />
    </details>
  );
}

export function Segmentation({
  data,
  analysis,
  onDone,
}: {
  data: MotionResult;
  analysis: Analysis;
  onDone: () => void;
}) {
  const [rows, setRows] = useState(() =>
    data.repetitions.map((r) =>
      [r.start_s, r.turn_s, r.end_s].map((t) => String(t)),
    ),
  );
  const [error, setError] = useState("");
  const save = useMutation({
    mutationFn: (
      repetitions: { start_s: number; turn_s: number; end_s: number }[],
    ) =>
      apiFetch("/motion-lab/analyses/" + analysis.id + "/segmentation", {
        method: "PATCH",
        body: { revision: analysis.revision, repetitions },
      }),
    onSuccess: onDone,
  });
  return (
    <details className="ml-edit">
      <summary>Исправить границы повторов</summary>
      <form
        onSubmit={(e) => {
          e.preventDefault();
          const repetitions = rows.map(([start, turn, end]) => ({
            start_s: Number(start),
            turn_s: Number(turn),
            end_s: Number(end),
          }));
          if (
            repetitions.some(
              (r, i) =>
                r.start_s < 0 ||
                r.turn_s <= r.start_s ||
                r.end_s <= r.turn_s ||
                r.end_s > (analysis.clip_end_s ?? data.duration_s) ||
                (i > 0 && r.start_s < repetitions[i - 1].end_s),
            )
          ) {
            setError(
              "Укажите последовательные границы внутри видео. Повторы могут иметь общую границу.",
            );
            return;
          }
          setError("");
          save.mutate(repetitions);
        }}
      >
        <p>Укажите время по шкале видео. Метрики и отчёт будут пересчитаны.</p>
        {rows.map((row, i) => (
          <div key={i} className="ml-edit-row">
            <strong>№{i + 1}</strong>
            {row.map((v, j) => (
              <label key={j}>
                {["Начало, с", "Разворот, с", "Конец, с"][j]}
                <input
                  type="number"
                  step="any"
                  min="0"
                  max={analysis.clip_end_s ?? data.duration_s}
                  value={v}
                  required
                  onChange={(e) =>
                    setRows(
                      rows.map((r, n) =>
                        n === i
                          ? r.map((x, k) => (k === j ? e.target.value : x))
                          : r,
                      ),
                    )
                  }
                />
              </label>
            ))}
            <button
              type="button"
              onClick={() => setRows(rows.filter((_, n) => n !== i))}
            >
              Убрать
            </button>
          </div>
        ))}
        <Button
          type="button"
          size="sm"
          onClick={() => setRows([...rows, ["", "", ""]])}
        >
          Добавить повтор
        </Button>{" "}
        <Button
          type="submit"
          size="sm"
          variant="primary"
          loading={save.isPending}
        >
          Сохранить границы
        </Button>
        {error && <p role="alert">{error}</p>}
        <InlineError error={save.error} />
      </form>
    </details>
  );
}

export function EditTracking({
  analysis,
  base,
  onDone,
}: {
  analysis: Analysis;
  base: string;
  onDone: () => void;
}) {
  const [open, setOpen] = useState(false);
  const [selection, setSelection] = useState<Selection>(
    analysis.athlete_x != null && analysis.athlete_y != null
      ? [analysis.athlete_x, analysis.athlete_y]
      : null,
  );
  const [start, setStart] = useState(
    analysis.trim_start_s != null ? String(analysis.trim_start_s) : "",
  );
  const [end, setEnd] = useState(
    analysis.trim_end_s != null ? String(analysis.trim_end_s) : "",
  );
  const timeline = useQuery({
    queryKey: ["motion-clock", base, analysis.revision],
    enabled: open,
    queryFn: ({ signal }) =>
      readArtifact<{
        source_pts_s: number[];
        source_pts_origin_s: number;
        fps: number;
        original_duration_s: number;
      }>(base + "/timeline.json", signal),
  });
  const change = useMutation({
    mutationFn: () =>
      apiFetch("/motion-lab/analyses/" + analysis.id + "/segmentation", {
        method: "PATCH",
        body: {
          revision: analysis.revision,
          ...(start !==
          (analysis.trim_start_s != null ? String(analysis.trim_start_s) : "")
            ? { trim_start_s: start === "" ? null : Number(start) }
            : {}),
          ...(end !==
          (analysis.trim_end_s != null ? String(analysis.trim_end_s) : "")
            ? { trim_end_s: end === "" ? null : Number(end) }
            : {}),
          athlete_x: selection?.[0] ?? null,
          athlete_y: selection?.[1] ?? null,
        },
      }),
    onSuccess: onDone,
  });
  const tl = timeline.data;
  const offset = (tl?.source_pts_s?.[0] ?? 0) - (tl?.source_pts_origin_s ?? 0);
  const at = Number(start || 0) - offset;
  return (
    <details
      className="ml-edit"
      onToggle={(e) => setOpen(e.currentTarget.open)}
    >
      <summary>Изменить участок видео или выбрать атлета</summary>
      {open && (
        <form
          className="ml-form"
          onSubmit={(e) => {
            e.preventDefault();
            change.mutate();
          }}
        >
          <p>
            Границы указаны в секундах от начала оригинала. Изменение участка
            заново запускает обработку.
          </p>
          <div className="ml-fields">
            <label>
              Начало оригинала, с
              <input
                type="number"
                step="any"
                min="0"
                max={tl?.original_duration_s}
                value={start}
                onChange={(e) => {
                  setStart(e.target.value);
                  setSelection(null);
                }}
                placeholder="0"
              />
            </label>
            <label>
              Конец оригинала, с
              <input
                type="number"
                step="any"
                min={Number(start || 0)}
                max={tl?.original_duration_s}
                value={end}
                onChange={(e) => setEnd(e.target.value)}
                placeholder={tl?.original_duration_s?.toFixed(2)}
              />
            </label>
          </div>
          {tl && at >= -0.04 && at < tl.source_pts_s.length / tl.fps ? (
            <SubjectPreview
              url={base + "/proxy.mp4"}
              time={Math.max(0, at)}
              selection={selection}
              onSelect={setSelection}
            />
          ) : (
            <p>
              Для выбора атлета за пределами текущего видео сначала сохраните
              новый участок.
            </p>
          )}
          <Button
            size="sm"
            type="submit"
            disabled={end !== "" && Number(end) <= Number(start || 0)}
            loading={change.isPending}
          >
            Пересчитать разбор
          </Button>
          <InlineError error={change.error ?? timeline.error} />
        </form>
      )}
    </details>
  );
}

export function Diagnostics() {
  const [open, setOpen] = useState(false);
  const query = useQuery({
    queryKey: ["motion-health"],
    enabled: open,
    refetchInterval: open ? 10000 : false,
    queryFn: () =>
      apiFetch<{
        active_jobs: number;
        waiting_jobs: number;
        oldest_wait_s: number | null;
        failed_analyses: number;
        partial_analyses: number;
        sample_days: number;
        stage_latency_ms: Record<
          string,
          { samples: number; p50: number; p95: number }
        >;
      }>("/motion-lab/health"),
  });
  const h = query.data;
  return (
    <details
      className="ml-method"
      onToggle={(e) => setOpen(e.currentTarget.open)}
    >
      <summary>Состояние обработки</summary>
      {h && (
        <>
          <p>
            В работе · {h.active_jobs}. В очереди · {h.waiting_jobs}.
            {h.oldest_wait_s != null
              ? " Ожидание старейшей задачи · " +
                Math.round(h.oldest_wait_s) +
                " с."
              : ""}{" "}
            Ошибки · {h.failed_analyses}. Частичные результаты ·{" "}
            {h.partial_analyses}.
          </p>
          {Object.entries(h.stage_latency_ms).map(([stage, t]) => (
            <p key={stage}>
              {labels[stage] ?? stage} · p50 {(t.p50 / 1000).toFixed(2)} с · p95{" "}
              {(t.p95 / 1000).toFixed(2)} с · {t.samples} замеров за{" "}
              {h.sample_days} дн.
            </p>
          ))}
        </>
      )}
      {query.isFetching && !h && <p>Проверка очереди…</p>}
      <InlineError error={query.error} />
    </details>
  );
}

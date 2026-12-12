"use client";
import { useEffect, useState } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import { apiFetch } from "@/lib/api";
import { Button } from "@/components/ui/button";
import { InlineError } from "@/components/ui/states";
import { SubjectPreview } from "./selection";
import { SetPicker } from "./edits";
import { value } from "./timeline";
import type { Analysis } from "./types";

export function Upload({
  params,
  onCreated,
}: {
  params: URLSearchParams;
  onCreated: (id: string) => void;
}) {
  const [linked, setLinked] = useState(params.get("set") ?? "");
  const [file, setFile] = useState<File | null>(null);
  const [url, setURL] = useState("");
  const [ai, setAI] = useState(false);
  const [subject, setSubject] = useState<[number, number] | null>(null);
  const [error, setError] = useState("");
  const [startTime, setStartTime] = useState(0);
  const [limit, setLimit] = useState<number>();
  useEffect(() => {
    if (!file) {
      setURL("");
      return;
    }
    const u = URL.createObjectURL(file);
    setURL(u);
    return () => URL.revokeObjectURL(u);
  }, [file]);
  const profiles = useQuery({
    queryKey: ["motion-profiles"],
    queryFn: () =>
      apiFetch<{ id: string; name: string }[]>("/motion-lab/profiles"),
    staleTime: Infinity,
  });
  const upload = useMutation({
    mutationFn: (body: FormData) =>
      apiFetch<Analysis>("/motion-lab/analyses", { method: "POST", body }),
    onSuccess: (a) => onCreated(a.id),
  });
  return (
    <form
      className="ml-form"
      onSubmit={(event) => {
        event.preventDefault();
        const data = new FormData(event.currentTarget);
        const start = Number(data.get("trim_start_s") || 0),
          end = Number(data.get("trim_end_s") || limit);
        if (!file || (Number.isFinite(end) && end <= start)) {
          setError("Проверьте границы рабочего участка.");
          return;
        }

        data.set("ai_enabled", String(ai));
        data.set("allow_ai_frames", String(ai && data.has("allow_ai_frames")));
        for (const [k, v] of [...data.entries()]) if (v === "") data.delete(k);
        if (subject) {
          data.set("athlete_x", String(subject[0]));
          data.set("athlete_y", String(subject[1]));
        }
        setError("");
        upload.mutate(data);
      }}
    >
      <h2>Новый разбор</h2>

      {params.get("set") && (
        <p>
          Подход №{params.get("set")} · {params.get("date")?.slice(0, 10)}
        </p>
      )}
      <fieldset disabled={upload.isPending || !profiles.data?.length}>
        <label>
          Упражнение
          <select required name="exercise_id">
            {profiles.data?.map((p) => (
              <option key={p.id} value={p.id}>
                {p.name}
              </option>
            ))}
          </select>
        </label>
        <input type="hidden" name="workout_set_id" value={linked} />
        {!params.get("set") && (
          <details>
            <summary>Привязать к тренировке</summary>
            <SetPicker value={linked} onChange={setLinked} />
          </details>
        )}
        <label>
          Видео подхода
          <input
            type="file"
            name="video"
            accept="video/mp4,video/quicktime,.mov,.mp4"
            required
            onChange={(e) => {
              setSubject(null);
              setLimit(undefined);
              setFile(e.target.files?.[0] ?? null);
            }}
          />
        </label>
        <small>
          MP4 или MOV. Лучше всего подходит запись с неподвижной камеры, на
          которой видны кисти и плечи.
        </small>
        {url && (
          <SubjectPreview
            url={url}
            time={startTime}
            selection={subject}
            onSelect={setSubject}
            onDuration={setLimit}
          />
        )}
        <div className="ml-fields">
          <label>
            Ракурс
            <select name="camera_view" defaultValue="unknown">
              {[
                ["unknown", "Неизвестный"],
                ["side", "Боковой"],
                ["front", "Фронтальный"],
                ["back", "Сзади"],
                ["oblique", "Диагональный"],
              ].map(([key, title]) => (
                <option key={key} value={key}>
                  {title}
                </option>
              ))}
            </select>
          </label>
          <label>
            Начало, с
            <input
              type="number"
              step="0.01"
              min="0"
              max={limit}
              name="trim_start_s"
              placeholder="0"
              onChange={(e) => {
                setStartTime(Number(e.target.value) || 0);
                setSubject(null);
              }}
            />
          </label>
          <label>
            Конец, с
            <input
              type="number"
              step="0.01"
              min="0"
              max={limit}
              name="trim_end_s"
              placeholder={value(limit)}
            />
          </label>
          <label>
            Вес, кг
            <input
              type="number"
              step="0.1"
              min="0"
              name="weight_kg"
              defaultValue={params.get("weight") ?? ""}
            />
          </label>
          <label>
            Заявленные повторы
            <input
              type="number"
              min="1"
              name="declared_reps"
              defaultValue={params.get("reps") ?? ""}
            />
          </label>
          <label>
            RIR
            <input
              type="number"
              min="0"
              max="10"
              name="rir"
              defaultValue={params.get("rir") ?? ""}
            />
          </label>
        </div>
        <label className="ml-check">
          <input type="checkbox" required />
          На видео тяга к груди широким хватом
        </label>
        <label className="ml-check">
          <input
            type="checkbox"
            checked={ai}
            onChange={(e) => setAI(e.target.checked)}
          />
          Отправить метрики в ChatGPT и использовать лимит моего плана для отчёта
        </label>
        {ai && (
          <label className="ml-check">
            <input type="checkbox" name="allow_ai_frames" />
            Разрешить также отправить выбранные кадры атлета
          </label>
        )}
        <Button type="submit" variant="primary" loading={upload.isPending}>
          Начать анализ
        </Button>
      </fieldset>
      {error && <p role="alert">{error}</p>}
      <InlineError error={upload.error ?? profiles.error} />
    </form>
  );
}

"use client";
import dynamic from "next/dynamic";
import { memo, useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  Play,
  Pause,
  SkipBack,
  SkipForward,
  RotateCcw,
  Repeat,
} from "lucide-react";
import { useQuery } from "@tanstack/react-query";
import { adjacentFrame, findFrame, readArtifact, value } from "./timeline";
import type { Frame, MotionResult } from "./timeline";
import type { Report } from "./types";
import { labels } from "./types";

const Scene = dynamic(() => import("./scene"), {
  ssr: false,
  loading: () => <p>Загрузка 3D…</p>,
});
type Mode = "athlete" | "anatomy" | "skeleton";
type Camera = "front" | "side" | "back" | "oblique";
const speedOptions = [0.25, 0.5, 0.75, 1, 1.5, 2];
const modeOptions: [Mode, string][] = [
  ["athlete", "Атлет"],
  ["anatomy", "Анатомия"],
  ["skeleton", "Скелет"],
];
const cameraOptions: [Camera, string][] = [
  ["oblique", "45°"],
  ["side", "Сбоку"],
  ["front", "Спереди"],
  ["back", "Сзади"],
];

function Landmarks({
  data,
  frame,
  trail,
}: {
  data: MotionResult;
  frame: Frame;
  trail: Frame[];
}) {
  if (frame.quality === "low") return null;
  const point = (f: Frame, key: string) =>
    f.quality !== "low" && (f.visibility?.[key] ?? 1) >= 0.5
      ? f.landmarks?.[key]
      : null;
  return (
    <svg
      className="ml-overlay"
      viewBox={`0 0 ${data.width} ${data.height}`}
      aria-label="Наблюдаемые суставы"
      preserveAspectRatio="xMidYMid meet"
    >
      {["L", "R"].map((side) => (
        <g key={side} fill="#97f4d0" stroke="#97f4d0">
          {trail.map((f, i) => {
            const a = i && point(trail[i - 1], "wrist_" + side),
              b = point(f, "wrist_" + side);
            return a && b ? (
              <line
                key={i}
                x1={a[0]}
                y1={a[1]}
                x2={b[0]}
                y2={b[1]}
                opacity={i / trail.length}
                strokeWidth="2"
              />
            ) : null;
          })}
          {[
            ["hip", "shoulder"],
            ["shoulder", "elbow"],
            ["elbow", "wrist"],
          ].map(([u, v]) => {
            const a = point(frame, u + "_" + side),
              b = point(frame, v + "_" + side);
            return (
              a &&
              b && (
                <line
                  key={u}
                  x1={a[0]}
                  y1={a[1]}
                  x2={b[0]}
                  y2={b[1]}
                  strokeWidth="2.5"
                />
              )
            );
          })}
          {["hip", "shoulder", "elbow", "wrist"].map((j) => {
            const p = point(frame, j + "_" + side);
            return p && <circle key={j} cx={p[0]} cy={p[1]} r="4" />;
          })}
        </g>
      ))}
    </svg>
  );
}

const PlotLines = memo(function PlotLines({ data }: { data: MotionResult }) {
  function path(
    key: "progress" | "projected_elbow_deg" | "model_elbow_deg",
    scale: number,
  ) {
    let path = "",
      pen = false;
    for (const f of data.frames) {
      const v = f[key];
      if (
        v == null ||
        !Number.isFinite(v) ||
        (key === "projected_elbow_deg" && f.quality === "low")
      ) {
        pen = false;
        continue;
      }
      path +=
        (pen ? "L" : "M") +
        ((1000 * f.t) / data.duration_s).toFixed(2) +
        " " +
        (86 - (80 * v) / scale).toFixed(2);
      pen = true;
    }
    return path;
  }
  return (
    <>
      {data.frames.map((f, i) =>
        f.quality === "low" ? (
          <rect
            key={i}
            x={(1000 * f.t) / data.duration_s}
            width={
              (1000 * ((data.frames[i + 1]?.t ?? data.duration_s) - f.t)) /
                data.duration_s +
              0.1
            }
            height="90"
            fill="#ffffff0c"
          />
        ) : null,
      )}
      {(
        [
          ["progress", 1, "#86edd1"],
          ["projected_elbow_deg", 180, "#79b9ff"],
          ["model_elbow_deg", 180, "#bca7fe"],
        ] as const
      ).map(([k, max, color]) => (
        <path
          key={k}
          d={path(k, max)}
          fill="none"
          stroke={color}
          strokeWidth="1.5"
          vectorEffect="non-scaling-stroke"
        />
      ))}
    </>
  );
});

export function Player({
  data,
  base,
  hasMotion,
  report,
  reference,
  version,
}: {
  data: MotionResult;
  base: string;
  hasMotion: boolean;
  report?: Report;
  reference: boolean;
  version: number;
}) {
  const video = useRef<HTMLVideoElement>(null);
  const [time, setTime] = useState(0),
    [playing, setPlaying] = useState(false),
    [rate, setRate] = useState(1);
  const [mode, setMode] = useState<Mode>("athlete"),
    [camera, setCamera] = useState<Camera>("oblique");
  const [equipment, setEquipment] = useState(true),
    [overlay, setOverlay] = useState(true),
    [trail, setTrail] = useState(false),
    [reset, setReset] = useState(0);
  const [loop, setLoop] = useState(false),
    [selected, setSelected] = useState(0),
    [mediaError, setMediaError] = useState("");
  const frameIndex = findFrame(data.frames, time),
    frame = data.frames[frameIndex];
  const rep = data.repetitions.find((r) => r.index === frame?.rep);
  const loopRep = data.repetitions[selected];
  const timeline = useQuery({
    queryKey: ["motion-clock", base, version],
    queryFn: ({ signal }) =>
      readArtifact<{ fps: number; source_pts_s: number[] }>(
        base + "/timeline.json",
        signal,
      ),
    enabled: !reference,
    staleTime: Infinity,
    retry: false,
  });
  const proxyFrames = useMemo(
    () =>
      timeline.data?.source_pts_s.map((_, i) => ({
        t: i / timeline.data!.fps,
      })) ?? data.frames,
    [timeline.data, data.frames],
  );
  const seek = useCallback(
    (t: number) => {
      const v = video.current;
      if (!v) return;
      const target = Math.max(
        0,
        Math.min(t, Number.isFinite(v.duration) ? v.duration : data.duration_s),
      );
      v.currentTime = target;
      setTime(target);
    },
    [data.duration_s],
  );
  useEffect(() => {
    const v = video.current;
    if (!v) return;
    let callback = 0,
      raf = 0,
      alive = true;
    const tick = (t: number) => {
      if (loop && loopRep && t + 0.00001 >= loopRep.end_s && !v.paused) {
        seek(loopRep.start_s);
        return;
      }
      setTime(t);
    };
    const next = () => {
      if (!alive || v.paused || document.hidden) return;
      if (typeof v.requestVideoFrameCallback === "function")
        callback = v.requestVideoFrameCallback((_, frame) => {
          if (alive) {
            tick(frame.mediaTime);
            next();
          }
        });
      else
        raf = requestAnimationFrame(() => {
          tick(v.currentTime);
          next();
        });
    };
    const stop = () => {
      if (callback) v.cancelVideoFrameCallback?.(callback);
      cancelAnimationFrame(raf);
    };
    const restart = () => {
      stop();
      next();
    };
    const sync = () => tick(v.currentTime);
    const ended = () => {
      if (loop && loopRep) {
        seek(loopRep.start_s);
        void v.play().catch(() => setPlaying(false));
      }
    };
    v.addEventListener("play", restart);
    v.addEventListener("pause", sync);
    v.addEventListener("seeked", sync);
    v.addEventListener("ended", ended);
    document.addEventListener("visibilitychange", restart);
    next();
    return () => {
      alive = false;
      stop();
      v.removeEventListener("play", restart);
      v.removeEventListener("pause", sync);
      v.removeEventListener("seeked", sync);
      v.removeEventListener("ended", ended);
      document.removeEventListener("visibilitychange", restart);
    };
  }, [loop, loopRep, seek]);
  const skip = (n: 1 | -1) => {
    video.current?.pause();
    seek(adjacentFrame(proxyFrames, time, n));
  };
  return (
    <section className="ml-player">
      <div className="ml-stage">
        <figure className="ml-source">
          <figcaption>Видео подхода</figcaption>
          <div>
            <video
              ref={video}
              src={base + "/proxy.mp4"}
              playsInline
              preload="auto"
              muted
              onPlay={() => setPlaying(true)}
              onPause={() => setPlaying(false)}
              onError={() => setMediaError("Браузер не смог открыть видео.")}
            />
            {overlay && frame && (
              <Landmarks
                data={data}
                frame={frame}
                trail={
                  trail
                    ? data.frames.slice(
                        Math.max(0, frameIndex - 14),
                        frameIndex + 1,
                      )
                    : []
                }
              />
            )}
          </div>
        </figure>
        <figure className="ml-scene">
          <figcaption>3D-реконструкция</figcaption>
          <div>
            {hasMotion ? (
              <Scene
                baseURL={base}
                time={time}
                mode={mode}
                camera={camera}
                equipment={equipment}
                trajectory={trail}
                resetKey={reset}
              />
            ) : (
              <p>Реконструкция пока недоступна.</p>
            )}
          </div>
        </figure>
        <aside className="ml-readings">
          <h3>Повтор</h3>
          <b>
            {frame?.rep ?? "—"}
            <small> / {data.repetitions.length}</small>
          </b>
          <p>
            {labels[frame?.phase ?? ""] ?? frame?.phase ?? "Между повторами"}
          </p>
          <dl>
            {[
              ["Тяга", value(rep?.pull_s) + " с"],
              ["Возврат", value(rep?.return_s) + " с"],
              ["Локоть · проекция", value(frame?.projected_elbow_deg, 1) + "°"],
              ["Локоть · модель", value(frame?.model_elbow_deg, 1) + "°"],
              [
                "Качество кадра",
                labels[frame?.quality ?? ""] ?? frame?.quality ?? "—",
              ],
            ].map(([k, v]) => (
              <div key={k}>
                <dt>{k}</dt>
                <dd>{v}</dd>
              </div>
            ))}
          </dl>
        </aside>
      </div>
      {mediaError && <p role="alert">{mediaError}</p>}
      <div className="ml-controls">
        <button aria-label="Предыдущий кадр" onClick={() => skip(-1)}>
          <SkipBack />
        </button>
        <button
          className="ml-play"
          aria-label={playing ? "Пауза" : "Воспроизвести"}
          onClick={() => {
            const v = video.current;
            if (v?.paused)
              void v
                .play()
                .catch(() =>
                  setMediaError("Не удалось начать воспроизведение."),
                );
            else v?.pause();
          }}
        >
          {playing ? <Pause /> : <Play />}
        </button>
        <button aria-label="Следующий кадр" onClick={() => skip(1)}>
          <SkipForward />
        </button>
        <span className="ml-time">
          {value(time)} / {value(data.duration_s)} с
        </span>
        <select
          aria-label="Скорость воспроизведения"
          value={rate}
          onChange={(e) => {
            const n = Number(e.target.value);
            setRate(n);
            if (video.current) video.current.playbackRate = n;
          }}
        >
          {speedOptions.map((s) => (
            <option key={s} value={s}>
              {value(s)}×
            </option>
          ))}
        </select>
        <select
          aria-label="Выбрать повтор"
          disabled={!data.repetitions.length}
          value={selected}
          onChange={(e) => {
            const i = Number(e.target.value);
            setSelected(i);
            seek(data.repetitions[i].start_s);
          }}
        >
          {data.repetitions.map((r, i) => (
            <option key={r.index} value={i}>
              Повтор {r.index}
            </option>
          ))}
        </select>
        <button
          aria-label="Зациклить повтор"
          aria-pressed={loop}
          disabled={!loopRep}
          onClick={() => {
            if (!loop && loopRep) seek(loopRep.start_s);
            setLoop(!loop);
          }}
        >
          <Repeat />
        </button>
      </div>
      <div className="ml-scrub">
        <div className="ml-phases">
          {data.repetitions.map((r) => (
            <button
              key={r.index}
              aria-label={`Перейти к повтору ${r.index}`}
              onClick={() => {
                setSelected(data.repetitions.indexOf(r));
                seek(r.start_s);
              }}
              style={{
                left: (r.start_s / data.duration_s) * 100 + "%",
                width: ((r.end_s - r.start_s) / data.duration_s) * 100 + "%",
                background: `linear-gradient(90deg,#316b60 ${(100 * r.pull_s) / r.duration_s}%,#354d65 0)`,
              }}
            >
              {r.index}
            </button>
          ))}
        </div>
        <input
          type="range"
          min="0"
          max={data.duration_s}
          step="any"
          value={Math.min(time, data.duration_s)}
          aria-label="Время видео"
          onChange={(e) => seek(Number(e.target.value))}
        />
        <svg
          viewBox="0 0 1000 90"
          preserveAspectRatio="none"
          role="img"
          aria-label="График хода и углов во времени"
          onClick={(e) => {
            const box = e.currentTarget.getBoundingClientRect();
            seek(((e.clientX - box.left) / box.width) * data.duration_s);
          }}
        >
          <PlotLines data={data} />
          <line
            x1={(1000 * time) / data.duration_s}
            x2={(1000 * time) / data.duration_s}
            y1="0"
            y2="90"
            stroke="white"
            vectorEffect="non-scaling-stroke"
          />
        </svg>
        <div className="ml-legend">
          <span>Ход кисти{reference ? " с ручной правкой" : ""}, 0–1</span>
          <span>Локоть в кадре, 0–180°</span>
          {reference && <span>Локоть модели, 0–180°</span>}
          <small>Затенение — низкая уверенность</small>
        </div>
      </div>
      <div className="ml-controls ml-tools">
        <div>
          {modeOptions.map(([v, title]) => (
            <button
              key={v}
              disabled={!hasMotion}
              aria-pressed={v === mode}
              onClick={() => setMode(v)}
            >
              {title}
            </button>
          ))}
        </div>
        <select
          aria-label="Ракурс реконструкции"
          value={camera}
          onChange={(e) => setCamera(e.target.value as Camera)}
        >
          {cameraOptions.map(([k, t]) => (
            <option key={k} value={k}>
              {t}
            </option>
          ))}
        </select>
        <button
          aria-label="Сбросить камеру"
          onClick={() => setReset((r) => r + 1)}
        >
          <RotateCcw />
        </button>
        {[
          ["Разметка", overlay, setOverlay],
          ["Траектории", trail, setTrail],
          ["Тренажёр", equipment, setEquipment],
        ].map((arr) => {
          const [label, checked, set] = arr as [
            string,
            boolean,
            (b: boolean) => void,
          ];
          return (
            <label key={label}>
              <input
                type="checkbox"
                checked={checked}
                onChange={(e) => set(e.target.checked)}
              />
              {label}
            </label>
          );
        })}
      </div>
      {trail && (
        <p className="ml-note">
          Видео · траектории кистей. Реконструкция · ход грифа (оценка).
        </p>
      )}
      {mode === "anatomy" && (
        <p className="ml-note">
          Голубой — широчайшие, мятный — трапециевидные, оранжевый — сгибатели
          локтя. Подсветка иллюстрирует роль мышц в упражнении. Активность мышц
          по видео не измеряется.
        </p>
      )}
      <div className="ml-summary">
        {[
          ["Выделено повторов", data.repetitions.length, ""],
          ...(data.summary.coverage != null
            ? [
                [
                  "Кадры с наблюдением",
                  Math.round(data.summary.coverage * 100),
                  "%",
                ],
              ]
            : []),
          ["Медиана тяги", data.summary.median_pull_s, " с"],
          ["Медиана возврата", data.summary.median_return_s, " с"],
          ["Медиана цикла", data.summary.median_cycle_s, " с"],
        ].map(([label, v, u]) => (
          <div key={label}>
            <span>{label}</span>
            <strong>
              {value(v as number | null)}
              {u}
            </strong>
          </div>
        ))}
      </div>
      {report && (
        <article className="ml-report">
          <h2>Отчёт ChatGPT</h2>
          <p>{report.summary}</p>
          {report.observations.map((o, i) => (
            <div key={i}>
              <p>{o.text}</p>
              <small>
                {o.metric_ids
                  .map((k) => {
                    const m = report.evidence.metrics[k];
                    return m ? k + " · " + value(m.value) + " " + m.unit : k;
                  })
                  .join(" / ")}
              </small>{" "}
              {o.start_s != null && (
                <button onClick={() => seek(o.start_s!)}>
                  К моменту {value(o.start_s)} с
                </button>
              )}
              {o.frame_ids.map((id) => (
                <button
                  key={id}
                  onClick={() => seek(report.evidence.frame_times_s[id])}
                >
                  {id}
                </button>
              ))}
            </div>
          ))}
          {report.recommendations.length > 0 && (
            <>
              <h3>Рекомендации</h3>
              <ul>
                {report.recommendations.map((r, i) => (
                  <li key={i}>{r}</li>
                ))}
              </ul>
            </>
          )}
          {report.limitations.map((r, i) => (
            <p key={i}>{r}</p>
          ))}
        </article>
      )}
      <details className="ml-method">
        <summary>Методика и ограничения</summary>
        <p>
          Видео задаёт время для всех панелей. Угол локтя в кадре рассчитан по
          видимым суставам. Модель восстанавливает вторую руку симметрично.
          Положение таза, ног и тренажёра задано ригом, положение грифа
          оценочное. Поворот камеры показывает реконструкцию с выбранной
          стороны.
        </p>
        {data.limitations.map((s, i) => (
          <p key={i}>{s}</p>
        ))}
        {frame && (
          <small>
            Время исходника {value(frame.source_time_s, 3)} с · кадр{" "}
            {frame.source_frame ?? "—"}
          </small>
        )}
      </details>
    </section>
  );
}

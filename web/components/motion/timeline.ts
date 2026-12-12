export type Frame = {
  t: number;
  source_time_s: number;
  source_frame?: number;
  side: string | null;
  quality: string;
  landmarks: Record<string, [number, number] | null>;
  visibility?: Record<string, number>;
  projected_elbow_deg: number | null;
  model_elbow_deg?: number | null;
  progress: number | null;
  rep: number | null;
  phase: string | null;
};
export type Repetition = {
  index: number;
  start_s: number;
  turn_s: number;
  end_s: number;
  pull_s: number;
  return_s: number;
  duration_s: number;
  provenance?: string;
};
export type MotionResult = {
  schema_version: number;
  width: number;
  height: number;
  duration_s: number;
  frames: Frame[];
  repetitions: Repetition[];
  limitations: string[];
  summary: Record<string, number | null>;
};

export const profileName = "Тяга верхнего блока к груди широким хватом";
export function isPulldown(name: string) {
  return (
    /тяга (?:верхнего|вертикального) блока|вертикальная тяга|(?:lat |wide.grip )?pull[ _-]?down/i.test(
      name,
    ) &&
    !/узк|обратн|параллельн|за голов|одной рукой|нейтральн|narrow|reverse|neutral|behind|close.grip/i.test(
      name,
    )
  );
}
export function findFrame(frames: { t: number }[], time: number) {
  let lo = 0,
    hi = frames.length;
  while (lo < hi) {
    const mid = (lo + hi) >>> 1;
    if (frames[mid].t <= time + 0.00001) lo = mid + 1;
    else hi = mid;
  }
  return Math.max(0, lo - 1);
}
export function adjacentFrame(
  frames: { t: number }[],
  time: number,
  direction: -1 | 1,
) {
  if (!frames.length) return 0;
  const i = findFrame(frames, time);
  const next =
    direction === -1 && time - frames[i].t > 0.001 ? i : i + direction;
  return frames[Math.max(0, Math.min(next, frames.length - 1))].t;
}
export function value(n: number | null | undefined, digits = 2) {
  return n == null || !Number.isFinite(n)
    ? "—"
    : n.toLocaleString("ru-RU", { maximumFractionDigits: digits });
}
export async function readArtifact<T>(
  url: string,
  signal?: AbortSignal,
): Promise<T> {
  const response = await fetch(url, {
    credentials: "same-origin",
    cache: "no-store",
    signal,
  });
  if (!response.ok)
    throw new Error(
      response.status === 404
        ? "Файл пока недоступен."
        : "Не удалось получить файл.",
    );
  return response.json();
}

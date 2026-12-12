export type Stage = { status: string; progress?: number; error_code?: string };
export type Analysis = {
  id: string;
  status: string;
  revision: number;
  created_at: string;
  exercise_id: string;
  trim_start_s?: number;
  trim_end_s?: number;
  athlete_x?: number;
  athlete_y?: number;
  clip_end_s?: number;
  camera_view: string;
  workout_set_id: number | null;
  ai_enabled: boolean;
  declared_reps?: number;
  weight_kg?: number;
  rir?: number;
  files: string[];
  stages: Record<string, Stage>;
  error_code?: string;
  rep_count?: number;
};
export type Report = {
  summary: string;
  observations: {
    text: string;
    kind: string;
    metric_ids: string[];
    frame_ids: string[];
    start_s: number | null;
    end_s: number | null;
  }[];
  recommendations: string[];
  limitations: string[];
  insufficient_evidence: boolean;
  evidence: {
    metrics: Record<
      string,
      { value: number; unit: string; provenance: string }
    >;
    frame_times_s: Record<string, number>;
  };
};
export const labels: Record<string, string> = {
  tracking_needs_review:
    "Часть движения не удалось проследить. Проверьте выбор атлета и границы повторов.",
  insufficient_3d_observations:
    "Недостаточно наблюдений для реконструкции. Проверьте выбор атлета.",
  chatgpt_reconnect: "Для отчёта подключите аккаунт ChatGPT к FitLog.",
  chatgpt_plan_limit: "Лимит плана ChatGPT исчерпан. Отчёт можно повторить после обновления лимита.",
  report_unavailable:
    "AI-отчёт пока недоступен. Остальные результаты можно открыть.",
  rig_assets_unavailable: "Для 3D требуется импортировать модели Kinetic.",
  invalid_video: "Не удалось прочитать видеозапись.",
  unsupported_video_codec: "Поддерживаются видео H.264 и HEVC.",
  video_duration_limit:
    "Длительность видео превышает лимит. Обрежьте запись перед загрузкой.",
  normalize: "Видео",
  pose: "Суставы",
  metrics: "Повторы",
  motion: "3D",
  report: "AI-отчёт",
  pending: "Ожидает",
  running: "В работе",
  succeeded: "Готово",
  failed: "Ошибка",
  skipped: "Пропущено",
  cancelled: "Отменено",
  queued: "В очереди",
  processing: "Обработка",
  partial: "Частичный результат",
  completed: "Готово",
  pull: "Тяга",
  down: "Тяга",
  return: "Возврат",
  up: "Возврат",
  medium: "Средняя",
  high: "Высокая",
  low: "Низкая",
  reviewed_projection: "Проверенная проекция",
  unknown: "Неизвестно",
};

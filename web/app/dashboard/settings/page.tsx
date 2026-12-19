"use client";

import Link from "next/link";
import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Download, FileUp, Trash2 } from "lucide-react";
import { apiFetch, downloadFromAPI, listItems, type ListResponse } from "@/lib/api";
import type { Settings, SourceStatus } from "@/lib/types";
import { PageHeader, SectionHeader } from "@/components/ui/page";
import { Button } from "@/components/ui/button";
import { Badge } from "@/components/ui/badge";
import { Card } from "@/components/ui/card";
import { ErrorState, InlineError, PageSkeleton } from "@/components/ui/states";
import { SettingsForm } from "@/components/forms/settings-form";
import { ConfirmDialog } from "@/components/ui/confirm-dialog";
import { formatDate } from "@/lib/format";
import { CoachLinks } from "./coach-links";

export default function SettingsPage() {
  const client = useQueryClient(); const [deleteAll, setDeleteAll] = useState(false);
  const settings = useQuery({ queryKey: ["settings"], queryFn: () => apiFetch<Settings>("/settings") });
  const sources = useQuery({ queryKey: ["sources"], queryFn: () => apiFetch<ListResponse<SourceStatus> | SourceStatus[]>("/sources") });
  const deleteMutation = useMutation({
    mutationFn: async () => {
      await apiFetch("/settings/data", { method: "DELETE", body: { confirmation: "DELETE MY DATA" } });
    },
    onSuccess: () => { client.clear(); location.assign("/dashboard/login"); },
  });
  const exportMutation = useMutation({
    mutationFn: () => downloadFromAPI("/api/v1/export?type=all", `fitlog-export-${new Date().toISOString().slice(0, 10)}.json`),
  });
  const appleHealth = useMutation({
    mutationFn: async () => {
      const { path } = await apiFetch<{ path: string }>("/settings/apple-health/link", { method: "POST" });
      if (!path.startsWith("/apple-health#")) throw new Error("Не удалось открыть ссылку Apple Health.");
      location.assign(path);
    },
  });
  if (settings.isError) return <ErrorState error={settings.error} retry={() => { void settings.refetch(); }} />;
  if (settings.isPending) return <PageSkeleton />;
  return <><PageHeader eyebrow="Настройки" title="Настройки FitLog" description="Часовой пояс, цели, оформление и ваши данные." />
    <CoachLinks />
    <div className="grid gap-4 xl:grid-cols-[1.4fr_1fr]"><Card className="p-5"><SectionHeader title="Персональные настройки" description="Цели используются в календаре и сводках." className="mb-5" /><SettingsForm settings={settings.data} /></Card><div className="space-y-4"><Card className="p-5"><SectionHeader title="Источники данных" description="Статус подключения и последнее обновление." className="mb-4" /><div className="space-y-3">{sources.isError && <ErrorState title="Не удалось загрузить источники" error={sources.error} retry={() => { void sources.refetch(); }} />}{sources.isPending && <p role="status" className="text-sm text-muted">Загрузка источников…</p>}{!sources.isPending && !sources.isError && !listItems(sources.data).length && <p className="text-sm text-muted">Источников пока нет. Можно добавить записи вручную или импортировать файл.</p>}{listItems(sources.data).map((source) => <div key={source.source} className="rounded-control border border-line bg-canvas/35 p-3"><div className="flex items-center justify-between gap-2"><div><p className="text-sm font-medium">{source.label ?? source.source}</p><p className="mt-1 text-xs text-muted">Последнее обновление: {formatDate(source.last_synced_at, "dd.MM.yyyy HH:mm")}</p></div><Badge tone={source.connected === true ? "good" : source.last_error ? "critical" : "neutral"}>{source.connected === true ? "Подключён" : source.status === "provider_sync" || source.status === "manual_sync" ? "Синхронизация" : source.status === "awaiting_sync" ? "Ожидает данных" : source.status === "file_import_only" ? "Импорт файлов" : "Не подключён"}</Badge></div>{source.last_error && <p className="mt-2 text-xs text-critical">{source.last_error}</p>}</div>)}</div><div className="mt-4 flex flex-wrap items-center gap-2"><Button onClick={() => appleHealth.mutate()} loading={appleHealth.isPending}>{listItems(sources.data).some((source) => source.source === "apple_health" && (source.connected || source.status === "awaiting_sync")) ? "Настроить Apple Health" : "Подключить Apple Health"}</Button><Link href="/dashboard/imports?action=new" className="inline-flex min-h-11 items-center gap-2 rounded-control border border-line bg-elevated px-3 text-sm font-medium text-ink hover:border-ink/15"><FileUp className="size-4" />Импортировать файл</Link></div><InlineError error={appleHealth.error} /></Card><Card className="p-5"><SectionHeader title="Ваши данные" description="Скачайте архив или удалите записи из FitLog." className="mb-4" /><div className="flex flex-wrap gap-2"><Button onClick={() => exportMutation.mutate()} loading={exportMutation.isPending}><Download className="size-4" />Скачать экспорт</Button><Button variant="danger" onClick={() => setDeleteAll(true)}><Trash2 className="size-4" />Удалить все данные</Button></div><InlineError error={exportMutation.error} /><InlineError error={deleteMutation.error} /></Card></div></div><ConfirmDialog open={deleteAll} onOpenChange={setDeleteAll} title="Удалить все данные FitLog?" description="Это необратимое действие удалит тренировки, питание, восстановление, сон и измерения." confirmText="Удалить навсегда" exactText="DELETE MY DATA" onConfirm={() => deleteMutation.mutate()} busy={deleteMutation.isPending} error={deleteMutation.error} /></>;
}

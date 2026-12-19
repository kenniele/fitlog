"use client";

import { useEffect, useState, type FormEvent } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Copy, ExternalLink, Link2 } from "lucide-react";
import { apiFetch, listItems } from "@/lib/api";
import { formatDate } from "@/lib/format";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { ConfirmDialog } from "@/components/ui/confirm-dialog";
import { Dialog, DialogActions } from "@/components/ui/dialog";
import { Checkbox, Field, Input, Select } from "@/components/ui/field";
import { SectionHeader } from "@/components/ui/page";
import { ErrorState, InlineError } from "@/components/ui/states";

const endpoint = "/settings/coach-links";
const queryKey = ["coach-links"];
const sections = [
  { key: "nutrition", title: "Питание", detail: "Блюда и порции из FatSecret, КБЖУ за день" },
  { key: "training", title: "Тренировки", detail: "Упражнения, подходы, вес и повторения" },
  { key: "recovery", title: "Восстановление", detail: "Сон, восстановление, нагрузка и активности WHOOP" },
] as const;

type Scopes = Record<(typeof sections)[number]["key"], boolean>;
type CoachLink = Scopes & { id: number; label: string; expires_at: string | null } & (
  | { all_history: true }
  | { all_history?: false; history_days: number }
);
type LinkList = { items: CoachLink[] };
type NewLink = { link: CoachLink; path: string };

function linkName(link: CoachLink) {
  return link.label || `Ссылка №${link.id}`;
}

function CreateLink({ onClose, onCreated }: { onClose: () => void; onCreated: (result: NewLink) => void }) {
  const [selected, setSelected] = useState<Scopes>({ nutrition: true, training: true, recovery: true });
  const [history, setHistory] = useState("14");
  const [duration, setDuration] = useState("30");
  const [neverExpires, setNeverExpires] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>(null);
  const anySelected = Object.values(selected).some(Boolean);

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (busy || !anySelected) return;
    const values = new FormData(event.currentTarget);
    setBusy(true);
    setError(null);
    try {
      // The response contains a bearer secret. Keep it out of the mutation cache.
      const result = await apiFetch<NewLink>(endpoint, {
        method: "POST",
        body: {
          label: String(values.get("label") ?? "").trim(),
          ...(history === "all" ? { all_history: true } : { history_days: Number(history) }),
          ...(neverExpires ? { never_expires: true } : { expires_days: Number(duration) }),
          ...selected,
        },
      });
      if (!/^\/coach#[A-Za-z0-9_-]+$/.test(result.path)) throw new Error("FitLog вернул некорректную ссылку.");
      onCreated(result);
    } catch (reason) {
      setError(reason);
      setBusy(false);
    }
  }

  return (
    <Dialog open onOpenChange={() => { if (!busy) onClose(); }} title="Новая ссылка для тренера"
      description="Любой, у кого есть ссылка, сможет просматривать выбранные разделы без входа в FitLog. Редактировать записи нельзя.">
      <form onSubmit={submit}>
        <fieldset className="min-w-0 space-y-4" disabled={busy}>
          <div className="divide-y divide-line">
            {sections.map(({ key, title, detail }) => (
              <div key={key} className="py-2 first:pt-0">
                <Checkbox label={title} className="min-h-7 font-medium text-ink"
                  aria-describedby={`coach-${key}`} checked={selected[key]} onChange={(event) => setSelected({ ...selected, [key]: event.target.checked })} />
                <p id={`coach-${key}`} className="ml-6 text-xs leading-5 text-muted">{detail}</p>
              </div>
            ))}
          </div>
          {!anySelected && <p role="alert" className="text-sm text-critical">Выберите хотя бы один раздел.</p>}
          <p className="text-sm text-muted">Заметки, замеры тела и видео скрыты.</p>
          <div className="grid items-start gap-3 sm:grid-cols-2">
            <Field label="История">
              <Select name="history_days" value={history} onChange={(event) => setHistory(event.target.value)}>
                {[7, 14, 30].map((days) => <option key={days} value={days}>Последние {days} дней</option>)}
                <option value="all">Вся история</option>
              </Select>
            </Field>
            <div className="space-y-1">
              <Field label="Срок действия">
                <Select name="expires_days" disabled={neverExpires} value={neverExpires ? "never" : duration}
                  onChange={(event) => setDuration(event.target.value)}>
                  {neverExpires && <option value="never">До отзыва</option>}
                  {[7, 30, 90].map((days) => <option key={days} value={days}>{days} дней</option>)}
                </Select>
              </Field>
              <Checkbox label="Без срока действия" className="min-h-9" checked={neverExpires}
                onChange={(event) => setNeverExpires(event.target.checked)} />
            </div>
          </div>
          <p aria-live="polite" className="text-sm leading-5 text-muted">
            {history === "all"
              ? "Любой, у кого есть ссылка, увидит все прошлые и новые записи выбранных разделов."
              : "Период обновляется ежедневно и включает сегодняшний день."}{" "}
            {neverExpires
              ? "Доступ сохранится, пока вы не отзовёте ссылку."
              : "Ссылку можно отозвать в любой момент."}
          </p>
          <Field label="Подпись для себя" hint="Необязательно. Видна только вам, до 60 символов.">
            <Input name="label" maxLength={60} autoComplete="off" placeholder="Например, тренер по питанию" />
          </Field>
          <InlineError error={error} />
        </fieldset>
        <DialogActions>
          <Button type="button" variant="ghost" onClick={onClose} disabled={busy}>Отмена</Button>
          <Button type="submit" variant="primary" disabled={!anySelected} loading={busy}>Создать ссылку</Button>
        </DialogActions>
      </form>
    </Dialog>
  );
}

function CopyLink({ url }: { url: string }) {
  const [copied, setCopied] = useState(false);
  const [failed, setFailed] = useState(false);

  useEffect(() => {
    if (copied) return;
    const warn = (event: BeforeUnloadEvent) => {
      event.preventDefault();
      event.returnValue = true;
    };
    window.addEventListener("beforeunload", warn);
    return () => window.removeEventListener("beforeunload", warn);
  }, [copied]);

  async function copy() {
    try {
      await navigator.clipboard.writeText(url);
      setCopied(true);
      setFailed(false);
    } catch {
      setFailed(true);
    }
  }

  return (
    <div className="space-y-2 rounded-control bg-accent/5 p-3">
      <p className="text-sm">Сохраните ссылку перед выходом. Повторно открыть её адрес в настройках нельзя.</p>
      <div className="flex flex-wrap items-center gap-2">
        <Input aria-label="Ссылка для тренера" className="min-w-0 sm:flex-1" value={url} readOnly autoComplete="off" spellCheck={false}
          onFocus={(event) => event.target.select()} onCopy={({ currentTarget }) => {
            if (currentTarget.selectionStart === 0 && currentTarget.selectionEnd === url.length) {
              setCopied(true);
              setFailed(false);
            }
          }} />
        <Button onClick={copy} variant="primary"><Copy className="size-4" />Скопировать</Button>
        <a href={url} target="_blank" rel="noopener noreferrer" className="inline-flex min-h-11 items-center gap-2 px-2 text-sm text-accent hover:underline">
          Посмотреть как тренер<ExternalLink className="size-4" />
        </a>
      </div>
      {failed ? <p role="alert" className="text-sm text-critical">Выделите адрес и скопируйте вручную.</p>
        : copied && <p role="status" className="text-sm text-accent">Ссылка скопирована.</p>}
    </div>
  );
}

export function CoachLinks() {
  const client = useQueryClient();
  const links = useQuery({ queryKey, queryFn: ({ signal }) => apiFetch<LinkList>(endpoint, { signal }) });
  const [creating, setCreating] = useState(false);
  const [pending, setPending] = useState<CoachLink | null>(null);
  const [urls, setURLs] = useState<Record<number, string>>({});

  function updateList(update: (links: CoachLink[]) => CoachLink[]) {
    void client.cancelQueries({ queryKey });
    client.setQueryData<LinkList>(queryKey, (current) => ({ items: update(listItems(current)) }));
  }

  const revoke = useMutation({
    mutationFn: (id: number) => apiFetch<void>(endpoint + "/" + id, { method: "DELETE" }),
    onSuccess: (_, id) => {
      updateList((items) => items.filter((item) => item.id !== id));
      setURLs((current) => {
        const next = { ...current };
        delete next[id];
        return next;
      });
      setPending(null);
    },
  });

  function created({ link, path }: NewLink) {
    updateList((items) => [link, ...items.filter((item) => item.id !== link.id)]);
    setURLs((current) => ({ ...current, [link.id]: window.location.origin + path }));
    setCreating(false);
  }

  const items = listItems(links.data);
  return (
    <Card id="coach" className="scroll-mt-24 space-y-4 p-5">
      <SectionHeader title="Доступ для тренера"
        description="Делитесь питанием, тренировками и восстановлением. Для каждого тренера можно выбрать свои разделы и срок доступа."
        actions={<Button variant="primary" onClick={() => setCreating(true)} disabled={!links.data}>
          <Link2 className="size-4" />Новая ссылка
        </Button>} />
      {links.isError && <ErrorState title="Не удалось загрузить ссылки" error={links.error} retry={() => void links.refetch()} />}
      {links.isPending && <p role="status" className="text-sm text-muted">Загрузка ссылок…</p>}
      {links.isSuccess && !items.length && <p className="text-sm text-muted">Активных ссылок нет.</p>}
      {items.length > 0 && (
        <ul className="divide-y divide-line border-t border-line">
          {items.map((link) => (
            <li key={link.id} className="space-y-3 py-4 last:pb-0">
              <div className="flex flex-wrap items-center justify-between gap-3">
                <div className="min-w-0 text-sm">
                  <p className="break-words font-medium">{linkName(link)}</p>
                  <p className="mt-1 text-muted">{sections.filter(({ key }) => link[key]).map(({ title }) => title).join(" · ")}</p>
                  <p className="mt-1 text-xs leading-5 text-muted">
                    {link.all_history ? "Вся история" : `Последние ${link.history_days} дней`} ·{" "}
                    {link.expires_at === null ? "Без срока действия" : `Доступ до ${formatDate(link.expires_at, "dd.MM.yyyy HH:mm")}`}
                  </p>
                </div>
                <Button variant="danger" size="sm" aria-label={`Отозвать доступ — ${linkName(link)}`} onClick={() => { revoke.reset(); setPending(link); }}>Отозвать</Button>
              </div>
              {urls[link.id] && <CopyLink url={urls[link.id]} />}
            </li>
          ))}
        </ul>
      )}
      {creating && <CreateLink onClose={() => setCreating(false)} onCreated={created} />}
      {pending && <ConfirmDialog open onOpenChange={() => { if (!revoke.isPending) setPending(null); }}
        title="Отозвать доступ?" description={`Ссылка «${linkName(pending)}» перестанет работать для всех, кто её получил.`}
        confirmText="Отозвать" busy={revoke.isPending} error={revoke.error} onConfirm={() => revoke.mutate(pending.id)} />}
    </Card>
  );
}

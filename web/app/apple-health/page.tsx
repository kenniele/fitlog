"use client";

import { useEffect, useRef, useState } from "react";
import { HeartPulse } from "lucide-react";
import { APIError, apiFetch } from "@/lib/api";
import { formatDate } from "@/lib/format";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { ConfirmDialog } from "@/components/ui/confirm-dialog";
import { Checkbox, Field, Input } from "@/components/ui/field";
import { InlineError } from "@/components/ui/states";

type Connection = { enabled: boolean; last_synced_at: string | null };
type Screen = "loading" | "ready" | "expired" | "error" | "install" | "disconnected";
const newLink = "Откройте новую ссылку Apple Health в личном профиле бота FitLog или в настройках кабинета.";

function setupRequest<T>(path: string, key: string, method = "GET", signal?: AbortSignal) {
  return apiFetch<T>("/apple-health/" + path, {
    method, signal, credentials: "omit", redirect: "error", referrerPolicy: "no-referrer",
    headers: { Authorization: "Bearer " + key },
  });
}

function expired(error: unknown) {
  return error instanceof APIError && [401, 403, 410].includes(error.status);
}

function CopyField({ label, value }: { label: string; value: string }) {
  const ref = useRef<HTMLInputElement>(null);
  const [notice, setNotice] = useState("");
  async function copy() {
    try {
      await navigator.clipboard.writeText(value);
      setNotice("Скопировано");
    } catch {
      ref.current?.focus();
      ref.current?.select();
      setNotice("Удерживайте выделенный текст и выберите «Скопировать».");
    }
  }
  return <div className="space-y-1">
    <div className="flex items-end gap-2">
      <Field label={label} className="min-w-0 flex-1">
        <Input ref={ref} readOnly value={value} autoComplete="off" spellCheck={false} onFocus={(event) => event.target.select()} />
      </Field>
      <Button type="button" onClick={copy} aria-label={"Скопировать " + label.toLowerCase()}>Скопировать</Button>
    </div>
    <p role="status" className="text-xs text-muted">{notice}</p>
  </div>;
}

function InstallShortcut({ token }: { token: string }) {
  return <div className="space-y-5">
    <div>
      <h2 className="text-lg font-medium">Настройка на iPhone</h2>
      <p className="mt-1 text-sm text-muted">Ключ готов. Держите эту страницу открытой, пока добавляете команду.</p>
    </div>
    <ol className="list-decimal space-y-4 pl-5 text-sm leading-6">
      <li><a href="/shortcuts/FitLog-Health.shortcut" download="FitLog-Health.shortcut" className="font-medium text-accent underline underline-offset-4">Скачать команду FitLog Health</a>. Откройте файл в приложении «Команды».</li>
      <li><p className="mb-2">При добавлении команды укажите ключ и проверьте адрес FitLog.</p>
        <div className="space-y-2"><CopyField label="Ключ синхронизации" value={token} />
          <CopyField label="Адрес FitLog" value={window.location.origin + "/api/v1/apple-health/sync"} /></div>
      </li>
      <li>Запустите команду. Разрешите чтение нужных показателей в «Здоровье» и отправку в FitLog. После первой передачи измерения появятся в вашем профиле бота. Если профиль ожидает данных, проверьте, есть ли в «Здоровье» записи за последние 30 дней и разрешён ли доступ к ним.</li>
      <li>Для ежедневной отправки откройте «Команды» → «Автоматизация» → «+» → «Время суток». Выберите время, повтор «Ежедневно» и «Немедленный запуск», затем укажите установленную команду.</li>
    </ol>
    <p className="border-t border-line pt-4 text-xs leading-5 text-muted">Чтобы сменить ключ или отключить синхронизацию, откройте ссылку из профиля ещё раз.</p>
  </div>;
}

export default function AppleHealthPage() {
  const key = useRef("");
  const [screen, setScreen] = useState<Screen>("loading");
  const [connection, setConnection] = useState<Connection | null>(null);
  const [consent, setConsent] = useState(false);
  const [token, setToken] = useState("");
  const [confirmDisconnect, setConfirmDisconnect] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>(null);
  const [attempt, setAttempt] = useState(0);

  useEffect(() => {
    if (location.hash) {
      key.current = location.hash.slice(1);
      history.replaceState(history.state, "", location.pathname + location.search);
    }
    if (!key.current) {
      setScreen("expired");
      return;
    }
    const controller = new AbortController();
    setScreen("loading");
    setError(null);
    setupRequest<Connection>("status", key.current, "GET", controller.signal)
      .then((status) => {
        if (controller.signal.aborted) return;
        setConnection(status);
        setScreen("ready");
      })
      .catch((cause) => {
        if (controller.signal.aborted) return;
        setScreen(expired(cause) ? "expired" : "error");
        setError(cause);
      });
    return () => controller.abort();
  }, [attempt]);

  async function changeConnection(disconnect: boolean) {
    if (!key.current || busy || (!disconnect && !consent)) return;
    setBusy(true);
    setError(null);
    try {
      if (disconnect) {
        await setupRequest("connection", key.current, "DELETE");
        setScreen("disconnected");
      } else {
        const result = await setupRequest<{ token: string }>("connect", key.current, "POST");
        setToken(result.token);
        setScreen("install");
      }
      key.current = "";
    } catch (cause) {
      if (expired(cause)) setScreen("expired");
      else setError(cause);
    } finally {
      setConfirmDisconnect(false);
      setBusy(false);
    }
  }

  return <main className="mx-auto flex min-h-screen max-w-xl flex-col justify-center gap-5 px-4 py-8">
    <header className="flex items-center gap-3">
      <span className="grid size-12 place-items-center rounded-control bg-accent/10"><HeartPulse aria-hidden className="size-6 text-accent" /></span>
      <div><p className="text-sm text-muted">FitLog</p><h1 className="text-2xl font-medium tracking-tight">Apple Health</h1></div>
    </header>
    <Card className="space-y-4 p-5 sm:p-7">
      {screen === "loading" && <p role="status">Проверяем подключение…</p>}
      {screen === "expired" && <p role="alert">{newLink} Ссылка действует 15 минут.</p>}
      {screen === "error" && <><InlineError error={error} /><Button onClick={() => setAttempt((n) => n + 1)}>Повторить</Button></>}
      {screen === "ready" && connection && <>
        <h2 className="text-lg font-medium">{connection.enabled ? "Настройки подключения" : "Подключение на iPhone"}</h2>
        <p className="text-sm leading-6 text-muted">Команда iPhone отправляет в ваш профиль FitLog последние доступные измерения пульса в покое и частоты дыхания за 30 дней. У каждого показателя сохраняется дата записи. Доступ к каждому показателю вы выбираете на iPhone.</p>
        {connection.enabled && <div className="space-y-1 border-l-2 border-accent pl-3 text-sm text-muted">
          <p>{connection.last_synced_at ? "Последняя передача: " + formatDate(connection.last_synced_at, "dd.MM.yyyy HH:mm") : "Ключ выдан. Ожидаем первую передачу."}</p>
          <p>При замене ключа потребуется обновить его на iPhone.</p>
        </div>}
        <Checkbox checked={consent} onChange={(event) => setConsent(event.target.checked)} label="Разрешаю сохранять переданные измерения в моём профиле FitLog." />
        <InlineError error={error} />
        <div className="flex flex-wrap gap-2">
          <Button variant="primary" disabled={!consent || busy} loading={busy && !confirmDisconnect} onClick={() => changeConnection(false)}>{connection.enabled ? "Заменить ключ" : "Подключить Apple Health"}</Button>
          {connection.enabled && <Button disabled={busy} onClick={() => setConfirmDisconnect(true)}>Отключить</Button>}
        </div>
        <ConfirmDialog open={confirmDisconnect} onOpenChange={setConfirmDisconnect} title="Отключить Apple Health?" description="FitLog прекратит принимать данные с этим ключом. Ранее полученные измерения останутся в вашем профиле." confirmText="Подтвердить отключение" onConfirm={() => changeConnection(true)} busy={busy} />
      </>}
      {screen === "install" && <InstallShortcut token={token} />}
      {screen === "disconnected" && <p role="status">Apple Health отключён. История измерений сохранена. {newLink}</p>}
    </Card>
  </main>;
}

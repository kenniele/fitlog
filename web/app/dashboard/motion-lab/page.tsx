"use client";
import { Suspense, useEffect, useState } from "react";
import Link from "next/link";
import Image from "next/image";
import { useRouter, useSearchParams } from "next/navigation";
import { useQuery, useQueryClient, useMutation } from "@tanstack/react-query";
import { ArrowLeft, Plus, Clapperboard } from "lucide-react";
import { apiFetch, type ListResponse, listItems } from "@/lib/api";
import { formatDate } from "@/lib/format";
import { PageHeader } from "@/components/ui/page";
import { Button } from "@/components/ui/button";
import { InlineError, ErrorState } from "@/components/ui/states";
import { ConfirmDialog } from "@/components/ui/confirm-dialog";
import { Upload } from "@/components/motion/upload";
import { Player } from "@/components/motion/player";
import {
  Diagnostics,
  EditLink,
  EditTracking,
  Segmentation,
} from "@/components/motion/edits";
import {
  profileName,
  readArtifact,
  value,
  type MotionResult,
} from "@/components/motion/timeline";
import { labels, type Analysis, type Report } from "@/components/motion/types";
import "./studio.css";

const path = "/dashboard/motion-lab";
const api = "/motion-lab/analyses";
function busy(a?: Analysis) {
  return (
    !!a &&
    Object.values(a.stages).some(
      (s) => s.status === "pending" || s.status === "running",
    ) &&
    ["partial", "queued", "processing"].includes(a.status)
  );
}

function Detail({ id, reference }: { id: string; reference: boolean }) {
  const router = useRouter(),
    client = useQueryClient();
  const [confirm, setConfirm] = useState(false);
  const [streaming, setStreaming] = useState(false);
  const query = useQuery({
    queryKey: ["motion-analysis", id],
    queryFn: () => apiFetch<Analysis>(api + "/" + id),
    enabled: !reference,
    refetchInterval: (q) => (!streaming && busy(q.state.data) ? 1500 : false),
  });
  const a = query.data,
    version = a?.revision ?? 1;
  const active = busy(a);
  useEffect(() => {
    if (reference || !active || typeof EventSource === "undefined") return;
    const source = new EventSource("/api/v1" + api + "/" + id + "/events");
    source.onmessage = (event) => {
      try {
        const item: Analysis = JSON.parse(event.data);
        if (item.id === id && item.stages) {
          client.setQueryData(["motion-analysis", id], item);
          setStreaming(true);
        }
      } catch {
        source.close();
        setStreaming(false);
      }
    };
    source.onerror = () => {
      source.close();
      setStreaming(false);
    };
    return () => {
      source.close();
      setStreaming(false);
    };
  }, [active, reference, id, client]);
  const base =
    "/api/v1/" +
    (reference ? "motion-lab/reference" : "motion-lab/analyses/" + id) +
    "/files";
  const result = useQuery({
    queryKey: ["motion-result", base, version],
    queryFn: ({ signal }) =>
      readArtifact<MotionResult>(base + "/result.json", signal),
    enabled: reference || !!a?.files.includes("result.json"),
    retry: false,
  });
  const report = useQuery({
    queryKey: ["motion-report", base, version],
    queryFn: ({ signal }) =>
      readArtifact<Report>(base + "/report.json", signal),
    enabled: !!a?.files.includes("report.json"),
    retry: false,
  });
  const refresh = async () => {
    await Promise.all([
      client.invalidateQueries({ queryKey: ["motion-analysis", id] }),
      client.invalidateQueries({ queryKey: ["motion-history"] }),
    ]);
  };
  const action = useMutation({
    mutationFn: (which: string) =>
      apiFetch(
        api +
          "/" +
          id +
          (which === "delete" ? "" : which === "cancel" ? "/cancel" : "/retry"),
        {
          method: which === "delete" ? "DELETE" : "POST",
          body: ["delete", "cancel"].includes(which)
            ? undefined
            : { stage: which, revision: version },
        },
      ),
    onSuccess: async (_, which) => {
      if (which === "delete") {
        await client.invalidateQueries({ queryKey: ["motion-history"] });
        router.push(path);
      } else await refresh();
    },
  });
  if (query.isError && !reference)
    return <ErrorState error={query.error} retry={() => query.refetch()} />;
  return (
    <>
      <Link className="ml-back" href={path}>
        <ArrowLeft size={16} />К журналу
      </Link>
      <PageHeader
        title={reference ? "Архив Kinetic" : profileName}
        description={
          reference
            ? profileName
            : a
              ? formatDate(a.created_at) +
                " · " +
                (labels[a.status] ?? a.status)
              : "Загрузка анализа…"
        }
      />
      {a && (
        <div className="ml-jobs">
          {Object.entries(a.stages)
            .sort(
              ([l], [r]) =>
                ["normalize", "pose", "metrics", "motion", "report"].indexOf(
                  l,
                ) -
                ["normalize", "pose", "metrics", "motion", "report"].indexOf(r),
            )
            .map(([k, s]) => (
              <div key={k}>
                <strong>{labels[k] ?? k}</strong>
                <span>
                  {labels[s.status] ?? s.status}
                  {s.status === "running" && s.progress != null
                    ? " · " + s.progress + "%"
                    : ""}
                </span>
                {s.error_code && !labels[s.error_code] && (
                  <small>{s.error_code}</small>
                )}
              </div>
            ))}
        </div>
      )}
      {a?.error_code && (
        <p role="status">{labels[a.error_code] ?? a.error_code}</p>
      )}
      {result.isError && (
        <ErrorState
          title={
            reference
              ? "Архив Kinetic пока не импортирован"
              : "Не удалось открыть метрики"
          }
          error={result.error}
          retry={() => result.refetch()}
        />
      )}
      {result.isFetching && !result.data && <p>Загрузка временной шкалы…</p>}
      {!result.data && a?.files.includes("proxy.mp4") && (
        <video
          className="ml-proxy"
          controls
          playsInline
          src={base + "/proxy.mp4"}
        />
      )}
      {result.data && (
        <Player
          key={id + "/" + version}
          data={result.data}
          base={base}
          reference={reference}
          version={version}
          hasMotion={reference || !!a?.files.includes("motion.json")}
          report={report.data}
        />
      )}
      <InlineError error={report.error} />
      {a && (
        <>
          <div className="ml-actions">
            {busy(a) ? (
              <Button
                disabled={action.isPending}
                onClick={() => action.mutate("cancel")}
              >
                Отменить обработку
              </Button>
            ) : (
              <>
                {[
                  ...(a.files.includes("proxy.mp4") ? ["pose"] : ["normalize"]),
                  ...(a.files.includes("raw.json") ? ["metrics"] : []),
                  ...(a.files.includes("result.json") ? ["motion"] : []),
                  ...(a.ai_enabled && a.files.includes("result.json")
                    ? ["report"]
                    : []),
                ].map((s) => (
                  <Button
                    size="sm"
                    key={s}
                    disabled={action.isPending}
                    onClick={() => action.mutate(s)}
                  >
                    Повторить · {labels[s]}
                  </Button>
                ))}
              </>
            )}
            <Button size="sm" variant="danger" onClick={() => setConfirm(true)}>
              Удалить анализ
            </Button>
          </div>
          <InlineError error={action.error} />
          <EditLink analysis={a} onDone={refresh} />
          {a.files.includes("timeline.json") && (
            <EditTracking
              key={"tracking" + version}
              analysis={a}
              base={base}
              onDone={refresh}
            />
          )}
          {result.data && !busy(a) && (
            <Segmentation
              key={version}
              data={result.data}
              analysis={a}
              onDone={refresh}
            />
          )}
          <ConfirmDialog
            open={confirm}
            onOpenChange={setConfirm}
            title="Удалить разбор техники?"
            description="Видео и результаты этого анализа будут удалены из Motion Lab."
            busy={action.isPending}
            error={action.error}
            onConfirm={() => action.mutate("delete")}
          />
        </>
      )}
    </>
  );
}

function Studio() {
  const router = useRouter(),
    params = useSearchParams(),
    client = useQueryClient(),
    [page, setPage] = useState(1);
  const id = params.get("id"),
    creating = params.has("new"),
    ref = id === "reference";
  const history = useQuery({
    queryKey: ["motion-history", page],
    queryFn: () =>
      apiFetch<ListResponse<Analysis>>(api + "?page_size=20&page=" + page),
    enabled: !id && !creating,
    refetchInterval: (q) => (listItems(q.state.data).some(busy) ? 3000 : false),
  });
  return (
    <div className="ml-page">
      {id ? (
        <Detail key={id} id={id} reference={ref} />
      ) : creating ? (
        <>
          <Link className="ml-back" href={path}>
            <ArrowLeft size={16} />К журналу
          </Link>
          <Upload
            params={new URLSearchParams(params.toString())}
            onCreated={(id) => {
              void client.invalidateQueries({ queryKey: ["motion-history"] });
              router.push(path + "?id=" + encodeURIComponent(id));
            }}
          />
        </>
      ) : (
        <>
          <PageHeader
            title="Техника / Motion Lab"
            description="Видео подходов, повторы и реконструкция движения."
            actions={
              <Button
                variant="primary"
                onClick={() => router.push(path + "?new=1")}
              >
                <Plus size={16} />
                Новый разбор
              </Button>
            }
          />
          <section className="ml-history">
            <h2>Журнал анализов</h2>
            {history.isPending ? (
              <p>Загрузка журнала…</p>
            ) : history.isError ? (
              <ErrorState
                error={history.error}
                retry={() => history.refetch()}
              />
            ) : listItems(history.data).length === 0 ? (
              <p>
                Загрузите видео первого подхода. Здесь появятся его результат и
                последующие разборы.
              </p>
            ) : (
              listItems(history.data).map((a) => (
                <Link
                  className="ml-history-row"
                  href={path + "?id=" + a.id}
                  key={a.id}
                >
                  {a.files.includes("preview.jpg") && (
                    <Image
                      unoptimized
                      width={48}
                      height={64}
                      alt=""
                      loading="lazy"
                      src={
                        "/api/v1/motion-lab/analyses/" +
                        a.id +
                        "/files/preview.jpg?rev=" +
                        a.revision
                      }
                    />
                  )}
                  <div>
                    <strong>{profileName}</strong>
                    <small>
                      {formatDate(a.created_at)}
                      {a.weight_kg != null
                        ? " · " + value(a.weight_kg) + " кг"
                        : ""}
                      {a.rep_count != null ? " · повторы " + a.rep_count : ""}
                    </small>
                  </div>
                  <span>{labels[a.status] ?? a.status}</span>
                </Link>
              ))
            )}
            {(page > 1 || listItems(history.data).length === 20) && (
              <div>
                <Button
                  size="sm"
                  disabled={page <= 1}
                  onClick={() => setPage(page - 1)}
                >
                  Назад
                </Button>{" "}
                <Button
                  size="sm"
                  disabled={listItems(history.data).length < 20}
                  onClick={() => setPage(page + 1)}
                >
                  Дальше
                </Button>
              </div>
            )}
          </section>
          <Link href={path + "?id=reference"} className="ml-reference">
            <Clapperboard />
            <div>
              <strong>Архив Kinetic</strong>
              <small>Исходный разбор тяги верхнего блока</small>
            </div>
            <span>Открыть</span>
          </Link>
        </>
      )}
      {!id && !creating && <Diagnostics />}
      <details className="ml-method">
        <summary>Источники и лицензии</summary>
        <p>
          Поверхность атлета — MakeHuman. Анатомия — Écorché, BodyParts3D и
          Z-Anatomy, CC BY-SA 4.0. Просмотрщик использует Three.js.
        </p>
        <div className="ml-actions">
          {[
            ["ATTRIBUTION.md", "Авторы и источники"],
            ["LICENSE.md", "Лицензия анатомии"],
            ["CHANGES.txt", "Изменения моделей"],
            ["three.license", "Лицензия Three.js"],
            ["rig-manifest.json", "Манифест геометрии"],
            ["bones.bin", "Кости"],
            ["muscles.bin", "Мышцы"],
          ].map(([f, text]) => (
            <a href={"/api/v1/motion-lab/assets/" + f} key={f} download>
              {text}
            </a>
          ))}
        </div>
      </details>
    </div>
  );
}
export default function MotionLabPage() {
  return (
    <Suspense fallback={<p>Загрузка Motion Lab…</p>}>
      <Studio />
    </Suspense>
  );
}

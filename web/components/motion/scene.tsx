"use client";

import { useEffect, useRef, useState } from "react";
import type { createScene, SceneParams } from "./scene-runtime";

export type MotionSceneProps = SceneParams & { baseURL: string };
export default function MotionScene({ baseURL, ...params }: MotionSceneProps) {
  const canvas = useRef<HTMLCanvasElement>(null);
  const runtime = useRef<Awaited<ReturnType<typeof createScene>> | null>(null);
  const latest = useRef(params);
  const [message, setMessage] = useState("Загрузка модели…");
  const { time, mode, camera, equipment, trajectory, resetKey } = params;

  useEffect(() => {
    latest.current = { time, mode, camera, equipment, trajectory, resetKey };
    runtime.current?.set(latest.current);
  }, [time, mode, camera, equipment, trajectory, resetKey]);
  useEffect(() => {
    const controller = new AbortController();
    const element = canvas.current;
    if (!element) return;
    setMessage("Загрузка модели…");
    import("./scene-runtime")
      .then(({ createScene }) => createScene(element, baseURL, controller.signal, setMessage))
      .then((scene) => {
        if (controller.signal.aborted) {
          scene.dispose();
          return;
        }
        runtime.current = scene;
        scene.set(latest.current);
      })
      .catch((error) => {
        if (!controller.signal.aborted)
          setMessage(
            error instanceof Error && /[А-Яа-я]/.test(error.message)
              ? error.message
              : "3D недоступно. Для просмотра модели требуется WebGL 2.",
          );
      });
    return () => {
      controller.abort();
      runtime.current?.dispose();
      runtime.current = null;
    };
  }, [baseURL]);
  return (
    <div style={{ position: "relative", height: "100%", minHeight: 280, background: "#101923" }}>
      <canvas
        ref={canvas}
        aria-label="Интерактивная 3D-реконструкция"
        style={{ display: "block", width: "100%", height: "100%", minHeight: 280, touchAction: "none" }}
      />
      {message && (
        <div
          role="status"
          style={{
            position: "absolute",
            inset: 0,
            display: "grid",
            placeItems: "center",
            textAlign: "center",
            padding: 16,
            color: "#b9ceda",
            pointerEvents: "none",
          }}
        >
          {message}
        </div>
      )}
    </div>
  );
}

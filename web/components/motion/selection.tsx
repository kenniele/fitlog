"use client";
import { useEffect, useRef, useState } from "react";

export type Selection = [number, number] | null;
export function SubjectPreview({
  url,
  time = 0,
  selection,
  onSelect,
  onDuration,
}: {
  url: string;
  time?: number;
  selection: Selection;
  onSelect: (p: Selection) => void;
  onDuration?: (n: number) => void;
}) {
  const element = useRef<HTMLVideoElement>(null);
  const [dimensions, setDimensions] = useState<[number, number] | null>(null);
  useEffect(() => {
    const v = element.current;
    if (v && v.readyState >= 1)
      v.currentTime = Math.max(0, Math.min(time, v.duration));
  }, [time, url]);
  return (
    <div className="ml-preview">
      <div
        style={
          dimensions
            ? { aspectRatio: dimensions[0] + "/" + dimensions[1] }
            : undefined
        }
      >
        <video
          ref={element}
          src={url}
          playsInline
          muted
          preload="auto"
          onLoadedMetadata={() => {
            const v = element.current;
            if (!v) return;
            setDimensions([v.videoWidth, v.videoHeight]);
            if (Number.isFinite(v.duration)) onDuration?.(v.duration);
            v.currentTime = Math.min(time, v.duration);
          }}
        />
        <button
          type="button"
          className="ml-select-person"
          aria-label="Выбрать атлета на кадре"
          onClick={(e) => {
            const box = e.currentTarget.getBoundingClientRect();
            const clamp = (v: number) => Math.max(0, Math.min(1, v));
            onSelect([
              clamp((e.clientX - box.left) / box.width),
              clamp((e.clientY - box.top) / box.height),
            ]);
          }}
        >
          {selection && (
            <span
              style={{
                left: selection[0] * 100 + "%",
                top: selection[1] * 100 + "%",
              }}
            />
          )}
        </button>
      </div>
      <small>
        Отметьте центр корпуса атлета в начале участка.
        {selection && (
          <button type="button" onClick={() => onSelect(null)}>
            Сбросить выбор
          </button>
        )}
      </small>
    </div>
  );
}

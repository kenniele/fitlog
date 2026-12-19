import type { Metadata, Viewport } from "next";

export const metadata: Metadata = {
  title: "Отчёт для тренера",
  robots: { index: false, follow: false, nocache: true },
  referrer: "no-referrer",
};

export const viewport: Viewport = { colorScheme: "light", themeColor: "#FFFFFF" };

export default function CoachLayout({ children }: { children: React.ReactNode }) {
  return children;
}

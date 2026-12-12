import { useId } from "react";
import { cn } from "@/lib/cn";

const PATHS = [
  "M10 59V31Q10 10 35 6V37L51 35Q62 34 66 23Q72 9 90 6Q88 43 55 46L38 48Q20 50 10 59Z",
  "M90 41V69Q90 90 65 94V63L49 65Q38 66 34 77Q28 91 10 94Q12 57 45 54L62 52Q80 50 90 41Z",
];

export function HaloMark({ tone = "color", className }: { tone?: "color" | "mono"; className?: string }) {
  const id = useId();
  return (
    <svg viewBox="0 0 100 100" aria-hidden="true" className={cn("shrink-0", className)}>
      {tone === "color" ? (
        <defs>
          <linearGradient id={id} gradientUnits="userSpaceOnUse" x1="35" y1="2" x2="65" y2="96">
            <stop offset="0" stopColor="#ECB1FF" />
            <stop offset="0.32" stopColor="#A659FF" />
            <stop offset="0.63" stopColor="#7132EF" />
            <stop offset="1" stopColor="#3A17BA" />
          </linearGradient>
        </defs>
      ) : null}
      <g fill={tone === "color" ? `url(#${id})` : "currentColor"}>
        {PATHS.map((path) => (
          <path key={path} d={path} />
        ))}
      </g>
    </svg>
  );
}

export function HaloLogo({ className, size = "md" }: { className?: string; size?: "md" | "lg" }) {
  return (
    <span className={cn("inline-flex items-center", size === "lg" ? "gap-3" : "gap-2", className)}>
      <HaloMark className={size === "lg" ? "size-8" : "size-6"} />
      <span className={cn("font-display font-bold tracking-[-0.01em] text-fg", size === "lg" ? "text-h3" : "text-h4")}>Halo</span>
    </span>
  );
}

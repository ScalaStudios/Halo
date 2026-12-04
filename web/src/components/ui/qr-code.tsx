import { encode } from "uqr";
import { cn } from "@/lib/cn";

export function QrCode({ value, label, className }: { value: string; label: string; className?: string }) {
  const qr = encode(value, { border: 4 });
  const modules = qr.data.flatMap((row, y) => row.map((dark, x) => (dark ? `M${x} ${y}h1v1h-1z` : ""))).join("");
  return (
    <svg viewBox={`0 0 ${qr.size} ${qr.size}`} role="img" aria-label={label} shapeRendering="crispEdges" className={cn("shrink-0 rounded-md bg-white text-ink", className)}>
      <path fill="currentColor" d={modules} />
    </svg>
  );
}

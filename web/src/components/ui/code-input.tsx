"use client";

import { useEffect, useState } from "react";
import CodeSlots, { type CodeSlotsStatus } from "@/components/reactbits/CodeSlots";
import { useMessages } from "@/lib/i18n/client";
import { uiMessages } from "@/lib/i18n/ui";

export function CodeInput({
  value,
  onChange,
  onComplete,
  status = "idle",
  disabled,
  autoFocus,
  label,
}: {
  value: string;
  onChange: (code: string) => void;
  onComplete?: (code: string) => void;
  status?: CodeSlotsStatus;
  disabled?: boolean;
  autoFocus?: boolean;
  label?: string;
}) {
  const copy = useMessages(uiMessages);
  const [compact, setCompact] = useState(false);

  useEffect(() => {
    const query = window.matchMedia("(max-width: 419px)");
    const update = () => setCompact(query.matches);
    update();
    query.addEventListener("change", update);
    return () => query.removeEventListener("change", update);
  }, []);

  return (
    <CodeSlots
      length={6}
      value={value}
      onChange={onChange}
      onComplete={onComplete}
      status={status}
      disabled={disabled}
      autoFocus={autoFocus}
      ariaLabel={label ?? copy.code}
      slotSize={compact ? 36 : 48}
      gap={8}
      radius={8}
      bounce={0}
      settle={0.22}
      rise={4}
      cascade={24}
      slotColor="var(--color-sunken)"
      accentColor="var(--color-n800)"
      digitColor="var(--color-fg)"
      inkColor="var(--color-ember-tint)"
      dangerColor="var(--color-danger)"
      className="font-mono"
    />
  );
}

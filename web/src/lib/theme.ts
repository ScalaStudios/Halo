import type { Theme } from "./settings-types";

export const HALO_THEME: Theme = { accent: "#7132ef", background: "#101015", surface: "#1b1b24", border: "#363543", text: "#ffffff", link: "#cfb5ff" };

type Token = [name: string, inputs: (keyof Theme)[], derive: (colours: Theme) => string, fallback?: string];

const channels = (hex: string) => [1, 3, 5].map((i) => parseInt(hex.slice(i, i + 2), 16));

function mix(from: string, to: string, amount: number) {
  const target = channels(to);
  return `#${channels(from)
    .map((value, i) => Math.round(Math.min(255, Math.max(0, value + (target[i] - value) * amount))).toString(16).padStart(2, "0"))
    .join("")}`;
}

const alpha = (hex: string, amount: number) => `rgb(${channels(hex).join(" ")} / ${amount})`;

function luminance(hex: string) {
  const [r, g, b] = channels(hex)
    .map((value) => value / 255)
    .map((c) => (c <= 0.04045 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4));
  return 0.2126 * r + 0.7152 * g + 0.0722 * b;
}

export function contrast(a: string, b: string) {
  const [light, dark] = [luminance(a), luminance(b)].sort((x, y) => y - x);
  return (light + 0.05) / (dark + 0.05);
}

const NEUTRALS: [string, number, string][] = [
  ["sunken", -0.02, "#0b0b10"],
  ["n800", 0.1, "#363543"],
  ["n700", 0.2, "#585568"],
  ["n600", 0.29, "#625f72"],
  ["n500", 0.43, "#89869b"],
  ["n400", 0.63, "#bcb9ca"],
  ["fg-3", 0.63, "#bcb9ca"],
  ["fg-2", 0.82, "#dfddea"],
];

const lightTheme = (c: Theme) => luminance(c.background) > luminance(c.text);

const TOKENS: Token[] = [
  ["ember", ["accent"], (c) => c.accent],
  ["ember-hover", ["accent"], (c) => mix(c.accent, "#ffffff", 0.12)],
  ["ember-active", ["accent"], (c) => mix(c.accent, "#000000", 0.15), "#6025d3"],
  ["ember-tint", ["accent", "text"], (c) => mix(c.accent, c.text, 0.56), "#c29fff"],
  ["on-ember", ["accent"], (c) => (contrast(c.accent, HALO_THEME.background) >= contrast(c.accent, "#ffffff") ? HALO_THEME.background : "#ffffff")],
  ["ghost", ["accent"], (c) => alpha(c.accent, 0.18)],
  ["ghost-hover", ["accent"], (c) => alpha(c.accent, 0.26)],
  ["ghost-active", ["accent"], (c) => alpha(c.accent, 0.34)],
  ["canvas", ["background"], (c) => c.background],
  ["surface", ["surface"], (c) => c.surface],
  ["border", ["border"], (c) => c.border],
  ["border-strong", ["border", "text"], (c) => mix(c.border, c.text, 0.17), "#585568"],
  ["fg", ["text"], (c) => c.text],
  ["hover", ["text"], (c) => alpha(c.text, 0.04)],
  ["press", ["text"], (c) => alpha(c.text, 0.08)],
  ["link", ["link", "background", "text"], (c) => c.link],
  ...NEUTRALS.map(([name, amount, fallback]): Token => [name, ["background", "text"], (c) => mix(c.background, c.text, amount), fallback]),
];

export function resolveTheme(theme: Theme): Theme {
  const colours = { ...HALO_THEME, ...Object.fromEntries(Object.entries(theme).filter(([, value]) => value)) };
  if (!theme.link && lightTheme(colours)) colours.link = "#5120bc";
  return colours;
}

export function themeVariables(theme: Theme, all = false) {
  const colours = resolveTheme(theme);
  const variables: Record<string, string> = {};
  for (const [name, inputs, derive, fallback] of TOKENS) {
    if (!all && !inputs.some((key) => theme[key])) continue;
    const useDefault = fallback && inputs.every((key) => colours[key] === HALO_THEME[key]);
    variables[`--color-${name}`] = useDefault ? fallback : derive(colours);
  }
  if (lightTheme(colours)) {
    Object.assign(variables, {
      "--color-danger": "#c92438",
      "--color-danger-container": "#fde8ea",
      "--color-success": "#1c7048",
      "--color-success-container": "#e3f5ec",
      "--color-info": "#1b66a6",
      "--color-info-container": "#e4f1fb",
      "--color-warning": "#855600",
      "--color-warning-container": "#fbf0d4",
    });
  }
  return variables;
}

export function themeCss(theme: Theme) {
  const declarations = Object.entries(themeVariables(theme)).map(([name, value]) => `${name}:${value};`);
  if (!declarations.length) return "";
  const colours = resolveTheme(theme);
  return `:root{${declarations.join("")}color-scheme:${lightTheme(colours) ? "light" : "dark"}}`;
}

import { createDarkTheme, createLightTheme, type BrandVariants, type Theme } from "@fluentui/react-components";

// Brand ramp: warm amber/copper, picked to sit against the logo's ink navy
// (#161d2b) instead of Fluent's default blue.
const amber: BrandVariants = {
  10: "#1f1104", 20: "#3a2008", 30: "#532d0b", 40: "#6b3a0d", 50: "#84470f", 60: "#9c5512",
  70: "#b46416", 80: "#c9731c", 90: "#d98328", 100: "#e3923a", 110: "#eaa14f", 120: "#f0b067",
  130: "#f4bf81", 140: "#f7cd9c", 150: "#fadbb8", 160: "#fce9d4",
};

const ink = {
  bg: "#f6f4ef", bg2: "#efece4", bg3: "#e6e2d8", card: "#fffdf9", text: "#161d2b", text2: "#4b5363", stroke: "#d8d3c8",
};
const night = {
  bg: "#12161f", bg2: "#171c27", bg3: "#1e2531", card: "#1a2030", text: "#ece9e1", text2: "#aab1bf", stroke: "#2c3443",
};

export const lightTheme: Theme = {
  ...createLightTheme(amber),
  colorNeutralBackground1: ink.card,
  colorNeutralBackground2: ink.bg,
  colorNeutralBackground3: ink.bg2,
  colorNeutralBackground4: ink.bg3,
  colorNeutralForeground1: ink.text,
  colorNeutralForeground2: ink.text2,
  colorNeutralForeground3: ink.text2,
  colorNeutralStroke1: ink.stroke,
  colorNeutralStroke2: ink.stroke,
  colorBrandForegroundLink: amber[70],
  colorBrandForegroundLinkHover: amber[60],
  colorBrandForeground1: amber[80],
  colorBrandForeground2: amber[70],
  colorBrandBackground: ink.text, // primary buttons are ink, not orange
  colorBrandBackgroundHover: "#232c3d",
  colorBrandBackgroundPressed: "#0f141e",
  colorBrandBackgroundSelected: "#1b2333",
  colorNeutralForegroundOnBrand: "#fbf7ef",
  colorCompoundBrandBackground: amber[80],
  colorCompoundBrandBackgroundHover: amber[70],
  colorCompoundBrandBackgroundPressed: amber[60],
  colorCompoundBrandStroke: amber[80],
  colorCompoundBrandForeground1: amber[70],
  colorBrandStroke1: amber[80],
  colorBrandStroke2: amber[140],
  colorBrandBackground2: amber[160],
  colorBrandForeground2Hover: amber[60],
  colorStrokeFocus2: amber[80],
  colorSubtleBackgroundSelected: ink.bg3,
};

export const darkTheme: Theme = {
  ...createDarkTheme(amber),
  colorNeutralBackground1: night.card,
  colorNeutralBackground2: night.bg,
  colorNeutralBackground3: night.bg2,
  colorNeutralBackground4: night.bg3,
  colorNeutralForeground1: night.text,
  colorNeutralForeground2: night.text2,
  colorNeutralForeground3: night.text2,
  colorNeutralStroke1: night.stroke,
  colorNeutralStroke2: night.stroke,
  colorBrandForegroundLink: amber[110],
  colorBrandForegroundLinkHover: amber[120],
  colorBrandForeground1: amber[110],
  colorBrandForeground2: amber[120],
  colorBrandBackground: amber[90],
  colorBrandBackgroundHover: amber[100],
  colorBrandBackgroundPressed: amber[80],
  colorBrandBackgroundSelected: amber[90],
  colorNeutralForegroundOnBrand: "#1a1206",
  colorCompoundBrandBackground: amber[100],
  colorCompoundBrandBackgroundHover: amber[110],
  colorCompoundBrandBackgroundPressed: amber[90],
  colorCompoundBrandStroke: amber[100],
  colorCompoundBrandForeground1: amber[110],
  colorBrandStroke1: amber[100],
  colorBrandStroke2: amber[40],
  colorBrandBackground2: amber[20],
  colorStrokeFocus2: amber[110],
  colorSubtleBackgroundSelected: night.bg3,
};

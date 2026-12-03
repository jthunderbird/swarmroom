// Color themes. Each is light or dark (which decides the base colors in style.css, the terminal's
// ANSI palette and what promptpad is told) and overrides the CSS color tokens on top of that base.
// The toggle in the top bar switches between the dark and the light theme last picked in Settings.

export type Kind = 'dark' | 'light';
export interface Theme { id: string; name: string; kind: Kind; vars: Record<string, string> }

const tint = (rgb: string, a: number) => `rgba(${rgb},${a})`;
function accent(hex: string, strong: string, rgb: string, kind: Kind): Record<string, string> {
  return { '--accent': hex, '--accent-strong': strong, '--accent-bg': tint(rgb, kind === 'dark' ? 0.14 : 0.1), '--accent-ring': tint(rgb, kind === 'dark' ? 0.45 : 0.35) };
}

export const THEMES: Theme[] = [
  // the base colors in style.css, unchanged
  { id: 'swarmroom-dark', name: 'Swarmroom Dark', kind: 'dark', vars: {} },
  {
    // promptpad's own dark colors: editor #1b1d23 on chrome #23262e, accent #6ea0ff
    id: 'promptpad-dark', name: 'Promptpad Dark', kind: 'dark',
    vars: {
      '--bg': '#16181d', '--side': '#23262e', '--panel': '#1b1d23', '--elev': '#23262e', '--hover': '#2c303a', '--active': '#323744',
      '--border': '#373b47', '--border2': '#444958', '--text': '#e3e6ee', '--muted': '#8e97aa', '--faint': '#646c7e',
      ...accent('#6ea0ff', '#5a8ff5', '110,160,255', 'dark'), '--term': '#14161b', '--term-text': '#e3e6ee',
    },
  },
  {
    // neutral grays, no blue cast
    id: 'graphite', name: 'Graphite', kind: 'dark',
    vars: {
      '--bg': '#141414', '--side': '#1b1b1b', '--panel': '#1f1f1f', '--elev': '#262626', '--hover': '#2a2a2a', '--active': '#333333',
      '--border': '#2e2e2e', '--border2': '#3d3d3d', '--text': '#e6e6e6', '--muted': '#9a9a9a', '--faint': '#6a6a6a',
      ...accent('#4daafc', '#2f97f5', '77,170,252', 'dark'), '--term': '#181818', '--term-text': '#dcdcdc',
    },
  },
  {
    // deep blue-green, teal accent
    id: 'deep-sea', name: 'Deep Sea', kind: 'dark',
    vars: {
      '--bg': '#07141a', '--side': '#0b1c24', '--panel': '#0e222b', '--elev': '#132a35', '--hover': '#16303c', '--active': '#1b3946',
      '--border': '#1a3340', '--border2': '#244452', '--text': '#dbe9ee', '--muted': '#86a3ae', '--faint': '#557480',
      ...accent('#2dd4bf', '#14b8a6', '45,212,191', 'dark'), '--term': '#081820', '--term-text': '#d3e4ea',
    },
  },
  { id: 'swarmroom-light', name: 'Swarmroom Light', kind: 'light', vars: {} },
  {
    // promptpad's own light colors: editor #ffffff on chrome #f3f4f6, accent #2f6fe4
    id: 'promptpad-light', name: 'Promptpad Light', kind: 'light',
    vars: {
      '--bg': '#eceef2', '--side': '#f3f4f6', '--panel': '#ffffff', '--elev': '#ffffff', '--hover': '#e7e9ee', '--active': '#dde0e7',
      '--border': '#d9dce3', '--border2': '#c9cdd6', '--text': '#1d2330', '--muted': '#6b7385', '--faint': '#9aa1ae',
      ...accent('#2f6fe4', '#2560cc', '47,111,228', 'light'), '--term': '#f4f5f8', '--term-text': '#1d2330',
    },
  },
  {
    // warm paper, terracotta accent
    id: 'paper', name: 'Paper', kind: 'light',
    vars: {
      '--bg': '#efebe2', '--side': '#f6f3ec', '--panel': '#fdfbf6', '--elev': '#fffdf8', '--hover': '#efe9dc', '--active': '#e7dfcf',
      '--border': '#e3dccd', '--border2': '#d4cbb8', '--text': '#2b2620', '--muted': '#6e6556', '--faint': '#a79e8e',
      ...accent('#b5562a', '#a14a22', '181,86,42', 'light'), '--term': '#fbf8f1', '--term-text': '#2b2620',
    },
  },
  {
    // cool, crisp, green accent
    id: 'mint', name: 'Mint', kind: 'light',
    vars: {
      '--bg': '#eef3f1', '--side': '#f5f9f7', '--panel': '#ffffff', '--elev': '#ffffff', '--hover': '#e6eeea', '--active': '#dae6e0',
      '--border': '#d7e2dc', '--border2': '#c5d3cc', '--text': '#17231e', '--muted': '#5b6d65', '--faint': '#97a8a0',
      ...accent('#0f9f6e', '#0b8a5f', '15,159,110', 'light'), '--term': '#f7fbf9', '--term-text': '#17231e',
    },
  },
];

export const byId = (id: string | null | undefined) => THEMES.find((t) => t.id === id);
export const defaultFor = (kind: Kind) => THEMES.find((t) => t.kind === kind)!;

const ALL_VARS = [...new Set(THEMES.flatMap((t) => Object.keys(t.vars)))];

/** Put a theme on the page: its kind on data-theme, its colors over the base ones. */
export function applyTheme(t: Theme) {
  const r = document.documentElement;
  r.dataset.theme = t.kind;
  for (const v of ALL_VARS) r.style.removeProperty(v);
  for (const [k, v] of Object.entries(t.vars)) r.style.setProperty(k, v);
}

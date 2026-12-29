// The look chosen on this device. Empty values mean dark and the built-in
// colour. The mode 'auto' follows the device.
export type Theme = { mode: '' | 'light' | 'auto'; accent: string }

const KEY = 'appearance'

export function readTheme(): Theme {
  try {
    const t = JSON.parse(localStorage.getItem(KEY) ?? '{}')
    return {
      mode: t.mode === 'light' || t.mode === 'auto' ? t.mode : '',
      accent: /^#[0-9a-f]{6}$/i.test(t.accent) ? t.accent : '',
    }
  } catch {
    return { mode: '', accent: '' }
  }
}

/** Black or white, whichever is easier to read on the colour. */
export function textOn(hex: string): string {
  const [r, g, b] = [1, 3, 5].map((i) => {
    const c = parseInt(hex.slice(i, i + 2), 16) / 255
    return c <= 0.04045 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4
  })
  return 0.2126 * r + 0.7152 * g + 0.0722 * b > 0.179 ? '#000000' : '#ffffff'
}

export function applyTheme(t: Theme = readTheme()) {
  const root = document.documentElement
  if (t.mode) root.dataset.theme = t.mode
  else delete root.dataset.theme
  if (t.accent) {
    root.style.setProperty('--accent', t.accent)
    root.style.setProperty('--on-accent', textOn(t.accent))
  } else {
    root.style.removeProperty('--accent')
    root.style.removeProperty('--on-accent')
  }
}

export function saveTheme(t: Theme) {
  localStorage.setItem(KEY, JSON.stringify(t))
  applyTheme(t)
}

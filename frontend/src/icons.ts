// Authored SVG icons, one stroke weight (1.6 at 16px). Status glyphs differ
// by shape as well as colour.

const svg = (body: string, size = 16, cls = '') =>
  `<svg class="icon ${cls}" width="${size}" height="${size}" viewBox="0 0 16 16" fill="none" aria-hidden="true">${body}</svg>`

export type State =
  'off' | 'connecting' | 'connected' | 'reconnecting' | 'degraded' | 'needsYou' | 'problem'

export function stateGlyph(state: State, size = 14): string {
  switch (state) {
    case 'connected':
      return svg(`<circle cx="8" cy="8" r="5.5" fill="currentColor"/>`, size, 'st st-connected')
    case 'connecting':
      return svg(
        `<circle cx="8" cy="8" r="5" stroke="currentColor" stroke-width="1.6" stroke-dasharray="2.2 2.2"/><circle cx="8" cy="8" r="1.6" fill="currentColor"/>`,
        size,
        'st st-connecting',
      )
    case 'reconnecting':
    case 'degraded':
      return svg(
        `<circle cx="8" cy="8" r="5" stroke="currentColor" stroke-width="1.6"/><path d="M8 3a5 5 0 0 0 0 10z" fill="currentColor"/>`,
        size,
        `st st-${state}`,
      )
    case 'needsYou':
      return svg(
        `<circle cx="8" cy="8" r="6.2" fill="currentColor"/><rect x="7.2" y="4.2" width="1.6" height="5" rx=".8" fill="var(--on-status)"/><circle cx="8" cy="11.4" r=".95" fill="var(--on-status)"/>`,
        size,
        'st st-needs',
      )
    case 'problem':
      return svg(
        `<circle cx="8" cy="8" r="6.2" fill="currentColor"/><path d="M5.8 5.8l4.4 4.4M10.2 5.8l-4.4 4.4" stroke="var(--on-status)" stroke-width="1.6" stroke-linecap="round"/>`,
        size,
        'st st-problem',
      )
    default:
      return svg(
        `<circle cx="8" cy="8" r="5" stroke="currentColor" stroke-width="1.6"/>`,
        size,
        'st st-off',
      )
  }
}

export const icons = {
  plus: svg(
    `<path d="M8 3.5v9M3.5 8h9" stroke="currentColor" stroke-width="1.6" stroke-linecap="round"/>`,
  ),
  gear: svg(
    `<circle cx="8" cy="8" r="2.2" stroke="currentColor" stroke-width="1.6"/><path d="M8 1.8v1.6M8 12.6v1.6M1.8 8h1.6M12.6 8h1.6M3.6 3.6l1.1 1.1M11.3 11.3l1.1 1.1M3.6 12.4l1.1-1.1M11.3 4.7l1.1-1.1" stroke="currentColor" stroke-width="1.6" stroke-linecap="round"/>`,
  ),
  copy: svg(
    `<rect x="5.3" y="5.3" width="7.4" height="7.4" rx="1.6" stroke="currentColor" stroke-width="1.6"/><path d="M10.4 3.6A1.6 1.6 0 0 0 9 3H4.6A1.6 1.6 0 0 0 3 4.6V9a1.6 1.6 0 0 0 .6 1.4" stroke="currentColor" stroke-width="1.6" stroke-linecap="round"/>`,
    14,
  ),
  warn: svg(
    `<path d="M8 2.6 14 13H2z" stroke="currentColor" stroke-width="1.5" stroke-linejoin="round"/><path d="M8 6.6v3" stroke="currentColor" stroke-width="1.6" stroke-linecap="round"/><circle cx="8" cy="11.3" r=".85" fill="currentColor"/>`,
    13,
    'warn',
  ),
  sparkle: svg(
    `<path d="M8 2.5c.4 2.6 1.9 4.1 4.5 4.5-2.6.4-4.1 1.9-4.5 4.5-.4-2.6-1.9-4.1-4.5-4.5 2.6-.4 4.1-1.9 4.5-4.5z" fill="currentColor"/>`,
    12,
    'sparkle',
  ),
  chevron: svg(
    `<path d="M6 4l4 4-4 4" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round"/>`,
    12,
    'chev',
  ),
  search: svg(
    `<circle cx="7" cy="7" r="4.2" stroke="currentColor" stroke-width="1.6"/><path d="M10.2 10.2 13.5 13.5" stroke="currentColor" stroke-width="1.6" stroke-linecap="round"/>`,
    14,
  ),
  close: svg(
    `<path d="M4.5 4.5l7 7M11.5 4.5l-7 7" stroke="currentColor" stroke-width="1.6" stroke-linecap="round"/>`,
    14,
  ),
  server: svg(
    `<rect x="2.5" y="3" width="11" height="4.2" rx="1.2" stroke="currentColor" stroke-width="1.5"/><rect x="2.5" y="8.8" width="11" height="4.2" rx="1.2" stroke="currentColor" stroke-width="1.5"/><circle cx="5" cy="5.1" r=".8" fill="currentColor"/><circle cx="5" cy="10.9" r=".8" fill="currentColor"/>`,
    13,
    'srv',
  ),
  folder: svg(
    `<path d="M2.5 4.6c0-.6.5-1.1 1.1-1.1h2.6l1.4 1.5h4.8c.6 0 1.1.5 1.1 1.1v5.8c0 .6-.5 1.1-1.1 1.1H3.6c-.6 0-1.1-.5-1.1-1.1z" stroke="currentColor" stroke-width="1.5" stroke-linejoin="round"/>`,
    14,
    'fld',
  ),
  folderPlus: svg(
    `<path d="M2.5 4.6c0-.6.5-1.1 1.1-1.1h2.6l1.4 1.5h4.8c.6 0 1.1.5 1.1 1.1v5.8c0 .6-.5 1.1-1.1 1.1H3.6c-.6 0-1.1-.5-1.1-1.1z" stroke="currentColor" stroke-width="1.5" stroke-linejoin="round"/><path d="M8 7.2v3.6M6.2 9h3.6" stroke="currentColor" stroke-width="1.5" stroke-linecap="round"/>`,
  ),
  check: svg(
    `<path d="M3.8 8.4 6.6 11.2 12.2 5" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round"/>`,
    12,
    'chk',
  ),
  pipe: `<svg class="icon brand" width="44" height="44" viewBox="0 0 44 44" fill="none" aria-hidden="true"><rect x="5" y="12" width="7" height="20" rx="2" fill="currentColor"/><rect x="32" y="12" width="7" height="20" rx="2" fill="currentColor"/><rect x="11" y="17" width="22" height="10" fill="currentColor" opacity=".55"/></svg>`,
}

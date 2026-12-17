// Draws public/favicon.svg and the PWA icons from the logo (the hard hat of
// src/components/brand/Logo.tsx and public/favicon.svg) in the colours of
// src/styles/tokens.css. Run `pnpm run gen:icons`; the PNGs are committed.
import { mkdirSync, readFileSync, writeFileSync } from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import { Resvg } from '@resvg/resvg-js'

const root = path.join(path.dirname(fileURLToPath(import.meta.url)), '..')
const tokens = readFileSync(path.join(root, 'src/styles/tokens.css'), 'utf8')
function token(name) {
  // The dark theme comes first in tokens.css.
  const m = new RegExp(`--${name}:\\s*(#[0-9a-fA-F]{6})`).exec(tokens)
  if (!m) throw new Error(`token --${name} not found in tokens.css`)
  return m[1]
}
const hat = token('accent-primary-fg')
const brim = token('accent-primary')
const bg = token('bg-sidebar')

// The mark in its own coordinates: a 26 × 22 box starting at (3, 5).
const MARK = { x: 3, y: 5, w: 26, h: 22 }
const markBody = [
  `<path d="M7.5 19.5v-1.25a8.5 8.5 0 0 1 17 0v1.25" stroke="${hat}" stroke-width="2.2" stroke-linecap="round" fill="none"/>`,
  `<path d="M13.25 10.4v6.1M18.75 10.4v6.1" stroke="${hat}" stroke-width="2.2" stroke-linecap="round" fill="none"/>`,
  `<path d="M5 23h22" stroke="${brim}" stroke-width="2.6" stroke-linecap="round" fill="none"/>`,
].join('')

/** iconSvg centres the mark on a square of `size` px; scale is the share of the width it takes. */
function iconSvg({ size, scale, radius, background = true }) {
  const k = (size * scale) / MARK.w
  const x = (size - MARK.w * k) / 2 - MARK.x * k
  const y = (size - MARK.h * k) / 2 - MARK.y * k
  const r = size * radius
  return [
    `<svg xmlns="http://www.w3.org/2000/svg" width="${size}" height="${size}" viewBox="0 0 ${size} ${size}">`,
    background ? `<rect width="${size}" height="${size}" rx="${r}" ry="${r}" fill="${bg}"/>` : '',
    `<g transform="translate(${x} ${y}) scale(${k})">${markBody}</g>`,
    `</svg>`,
  ].join('')
}

const outputs = [
  // "any" icons: a rounded square in the sidebar colour.
  { file: 'icons/icon-192.png', size: 192, scale: 0.62, radius: 0.22 },
  { file: 'icons/icon-512.png', size: 512, scale: 0.62, radius: 0.22 },
  // Maskable: full bleed, the mark inside the 80 % safe circle.
  { file: 'icons/maskable-512.png', size: 512, scale: 0.5, radius: 0 },
  // iOS rounds the corners itself and ignores transparency.
  { file: 'icons/apple-touch-icon.png', size: 180, scale: 0.6, radius: 0 },
  { file: 'icons/favicon-32.png', size: 32, scale: 0.8, radius: 0.22 },
]
mkdirSync(path.join(root, 'public/icons'), { recursive: true })
writeFileSync(path.join(root, 'public/favicon.svg'), iconSvg({ size: 32, scale: 0.8, radius: 0.22 }) + '\n')
console.log('wrote public/favicon.svg')
for (const o of outputs) {
  const png = new Resvg(iconSvg(o), { fitTo: { mode: 'width', value: o.size } }).render().asPng()
  writeFileSync(path.join(root, 'public', o.file), png)
  console.log(`wrote public/${o.file}`)
}

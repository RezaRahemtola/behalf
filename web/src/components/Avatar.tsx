import { cn } from '../lib/cn'

// Tinted initials for named things (Mercury), cropped blockies for bare
// addresses (Safe, Zerion). Colours are attributes and classes: the CSP
// forbids inline style attributes.

const tints = [
  'bg-[#e3e9fb] text-[#3654d1]',
  'bg-[#ece6fb] text-[#6741c9]',
  'bg-[#dff3e8] text-[#17784a]',
  'bg-[#fcebdc] text-[#a64f0c]',
  'bg-[#dcf1f2] text-[#0f6f78]',
  'bg-[#eceef1] text-[#5b5f69]',
]

function hash(s: string): number {
  let h = 2166136261
  for (let i = 0; i < s.length; i++) h = Math.imul(h ^ s.charCodeAt(i), 16777619)
  return h >>> 0
}

export function initials(name: string): string {
  const words = name.replace(/[^\p{L}\p{N} ]/gu, ' ').trim().split(/\s+/).filter(Boolean)
  if (words.length === 0) return '?'
  if (words.length === 1) return words[0]!.slice(0, 2).toUpperCase()
  return (words[0]![0]! + words[1]![0]!).toUpperCase()
}

// Avatar shows initials of name, or a blockie of address when there is no name.
export function Avatar({ name, address, size = 24, className }: { name?: string; address?: string; size?: 20 | 22 | 24; className?: string }) {
  const dim = size === 24 ? 'size-6' : size === 22 ? 'size-[22px]' : 'size-5'
  if (name) {
    return (
      <span
        className={cn('inline-flex shrink-0 items-center justify-center rounded-full font-semibold tracking-[0.02em]', dim, size === 20 ? 'text-[9px]' : 'text-[10px]', tints[hash(name) % tints.length], className)}
        aria-hidden
      >
        {initials(name)}
      </span>
    )
  }
  return <Blockie seed={address ?? ''} className={cn(dim, className)} />
}

// Blockie is a 5x5 mirrored pattern of seed, cropped to a circle.
export function Blockie({ seed, className }: { seed: string; className?: string }) {
  let h = hash(seed)
  const hue = h % 360
  const cells: Array<[number, number]> = []
  for (let y = 0; y < 5; y++) {
    for (let x = 0; x < 3; x++) {
      h = Math.imul(h ^ (h >>> 13), 0x5bd1e995) >>> 0
      if (h & 1) {
        cells.push([x, y])
        if (x < 2) cells.push([4 - x, y])
      }
    }
  }
  return (
    <svg viewBox="-0.5 -0.5 6 6" shapeRendering="crispEdges" className={cn('shrink-0 rounded-full', className)} aria-hidden>
      <rect x="-0.5" y="-0.5" width="6" height="6" fill={`hsl(${hue} 70% 93%)`} />
      <g fill={`hsl(${hue} 62% 52%)`}>
        {cells.map(([x, y]) => (
          <rect key={x + '-' + y} x={x} y={y} width="1" height="1" />
        ))}
      </g>
    </svg>
  )
}

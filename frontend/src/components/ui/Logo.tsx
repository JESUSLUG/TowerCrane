import { cn } from '../../lib/utils'

/**
 * TowerCrane crane mark, redrawn from the Canva brand kit.
 * - "color": full palette, for dark backgrounds (brand page 4).
 * - "mono": one color (currentColor) in two strengths, for the purple tile (brand page 5).
 */
type Tone = 'color' | 'mono'

const COLOR = {
  tip: '#C4B5FD',
  jibBack: '#A78BFA',
  jibFront: '#7C3AED',
  weight: '#60A5FA',
  mast: '#6366F1',
  hook: '#A78BFA',
  bucketTop: '#60A5FA',
  bucketBottom: '#2563EB',
}

// Opacity of currentColor for each part in the mono version (matches page 5).
const MONO = {
  tip: 0.87,
  jibBack: 1,
  jibFront: 0.75,
  weight: 0.87,
  mast: 1,
  hook: 0.87,
  bucketTop: 1,
  bucketBottom: 0.75,
}

export function LogoMark({ tone = 'mono', className }: { tone?: Tone; className?: string }) {
  const part = (name: keyof typeof COLOR) =>
    tone === 'color' ? { fill: COLOR[name] } : { fill: 'currentColor', fillOpacity: MONO[name] }
  const hook = tone === 'color' ? { stroke: COLOR.hook } : { stroke: 'currentColor', strokeOpacity: MONO.hook }

  return (
    <svg viewBox="0 0 400 400" className={className} aria-hidden="true" focusable="false">
      <path d="M153 17 L187 71 H119 Z" strokeLinejoin="round" strokeWidth={6} {...part('tip')} stroke={tone === 'color' ? COLOR.tip : 'currentColor'} strokeOpacity={tone === 'color' ? 1 : MONO.tip} />
      <path d="M60 80 H188 V142 H60 A31 31 0 0 1 60 80 Z" {...part('jibBack')} />
      <path d="M188 80 H340 A31 31 0 0 1 340 142 H188 Z" {...part('jibFront')} />
      <path d="M42 152 H102 V197 A10 10 0 0 1 92 207 H52 A10 10 0 0 1 42 197 Z" {...part('weight')} />
      <path d="M118 152 H188 V363 A20 20 0 0 1 168 383 H138 A20 20 0 0 1 118 363 Z" {...part('mast')} />
      <rect x={293} y={152} width={15} height={72} {...part('hook')} />
      <path d="M278 247 A22 22 0 0 1 322 247" fill="none" strokeWidth={14} strokeLinecap="round" {...hook} />
      <path d="M250 302 V273 A16 16 0 0 1 266 257 H331 A16 16 0 0 1 347 273 V302 Z" {...part('bucketTop')} />
      <path d="M250 302 H347 V335 A16 16 0 0 1 331 351 H266 A16 16 0 0 1 250 335 Z" {...part('bucketBottom')} />
    </svg>
  )
}

/** Purple tile with the white mark, as on brand page 5. Used for app icons and the sign-in card. */
export function LogoTile({ className, markClassName }: { className?: string; markClassName?: string }) {
  return (
    <span className={cn('flex items-center justify-center rounded-lg bg-primary text-white', className)}>
      <LogoMark tone="mono" className={cn('h-[78%] w-[78%]', markClassName)} />
    </span>
  )
}

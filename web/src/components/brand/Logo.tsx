import { cn } from '@/lib/utils'

interface LogoProps {
  /** `mark` is the hard hat alone; `full` adds the wordmark. */
  variant?: 'mark' | 'full'
  /** Mark size in px (the wordmark scales with it). */
  size?: number
  className?: string
  /** Accessible name; "" when a visible name sits next to it. */
  title?: string
}

/** Logo is a hard hat in three strokes, optionally with the wordmark. Same geometry as public/favicon.svg. */
export function Logo({ variant = 'mark', size = 24, className, title = 'Foreman' }: LogoProps) {
  return (
    <span className={cn('inline-flex items-center gap-2', className)} role={title ? 'img' : undefined} aria-label={title || undefined}>
      <svg width={size} height={size} viewBox="3 5 26 22" fill="none" aria-hidden="true" className="shrink-0 text-accent-fg" strokeLinecap="round">
        <path d="M7.5 19.5v-1.25a8.5 8.5 0 0 1 17 0v1.25" stroke="currentColor" strokeWidth="2.2" />
        <path d="M13.25 10.4v6.1M18.75 10.4v6.1" stroke="currentColor" strokeWidth="2.2" />
        <path d="M5 23h22" className="text-accent" stroke="currentColor" strokeWidth="2.6" />
      </svg>
      {variant === 'full' && (
        <span aria-hidden="true" className="text-[16px] leading-none font-semibold tracking-[-0.02em] text-primary">
          Foreman
        </span>
      )}
    </span>
  )
}

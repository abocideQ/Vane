import React, { ReactNode, useEffect } from 'react'

export function Card({
  title,
  subtitle,
  right,
  children,
  className = '',
  pad = true,
  eyebrow,
}: {
  title?: ReactNode
  subtitle?: ReactNode
  right?: ReactNode
  children?: ReactNode
  className?: string
  pad?: boolean
  eyebrow?: ReactNode
}) {
  return (
    <section className={`card ${pad ? 'card-pad' : ''} ${className}`}>
      {(title || right || eyebrow) && (
        <div className="mb-4 flex items-start justify-between gap-4">
          <div className="min-w-0">
            {eyebrow && <div className="eyebrow mb-1.5">{eyebrow}</div>}
            {title && <h3 className="card-title">{title}</h3>}
            {subtitle && <p className="mt-1.5 text-xs leading-relaxed text-slate-400">{subtitle}</p>}
          </div>
          {right && <div className="shrink-0">{right}</div>}
        </div>
      )}
      {children}
    </section>
  )
}

export function Segmented<T extends string>({
  value,
  onChange,
  items,
  className = '',
}: {
  value: T
  onChange: (v: T) => void
  items: { key: T; label: ReactNode; icon?: IconName }[]
  className?: string
}) {
  return (
    <div className={`inline-flex flex-wrap gap-1 rounded-full bg-white/[0.06] p-1 ${className}`}>
      {items.map((it) => {
        const active = it.key === value
        return (
          <button
            key={it.key}
            type="button"
            onClick={() => onChange(it.key)}
            className={`flex items-center gap-1.5 rounded-full px-3.5 py-1.5 text-xs font-medium transition-colors ${
              active ? 'bg-white/[0.14] text-white' : 'text-g-muted hover:text-g-text'
            }`}
          >
            {it.icon && <Icon name={it.icon} className="h-3.5 w-3.5" />}
            {it.label}
          </button>
        )
      })}
    </div>
  )
}

export function Toggle({
  checked,
  onChange,
  disabled,
}: {
  checked: boolean
  onChange: (v: boolean) => void
  disabled?: boolean
}) {
  return (
    <button
      type="button"
      role="switch"
      aria-checked={checked}
      disabled={disabled}
      onClick={() => onChange(!checked)}
      className={`relative inline-flex h-6 w-11 shrink-0 items-center rounded-full transition-colors duration-200
        ${checked ? 'bg-g-accent' : 'bg-white/[0.18]'} ${disabled ? 'cursor-not-allowed opacity-50' : 'cursor-pointer'}`}
    >
      <span
        className={`inline-block h-4 w-4 transform rounded-full shadow transition-transform duration-200
          ${checked ? 'translate-x-6 bg-black' : 'translate-x-1 bg-white/80'}`}
      />
    </button>
  )
}

const TONES: Record<string, string> = {
  green: 'bg-g-green/10 text-g-green',
  sky: 'bg-g-accent/15 text-g-accent',
  amber: 'bg-g-amber/10 text-g-amber',
  rose: 'bg-g-red/10 text-g-red',
  slate: 'bg-white/[0.06] text-g-muted',
  violet: 'bg-g-accent/10 text-g-accent',
}

export function Badge({ tone = 'slate', children }: { tone?: keyof typeof TONES | string; children: ReactNode }) {
  return <span className={`badge ${TONES[tone] || TONES.slate}`}>{children}</span>
}

export function Spinner({ className = 'h-4 w-4' }: { className?: string }) {
  return (
    <svg className={`animate-spin ${className}`} viewBox="0 0 24 24" fill="none">
      <circle className="opacity-20" cx="12" cy="12" r="10" stroke="currentColor" strokeWidth="4" />
      <path className="opacity-80" fill="currentColor" d="M4 12a8 8 0 018-8v4a4 4 0 00-4 4H4z" />
    </svg>
  )
}

export function Modal({
  open,
  title,
  onClose,
  children,
  wide,
}: {
  open: boolean
  title: ReactNode
  onClose: () => void
  children: ReactNode
  wide?: boolean
}) {
  useEffect(() => {
    if (!open) return
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') onClose()
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [open, onClose])
  if (!open) return null
  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center p-4">
      <div className="absolute inset-0 bg-black/75 backdrop-blur-sm" onClick={onClose} />
      <div
        className={`relative z-10 flex max-h-[86vh] w-full flex-col overflow-hidden rounded-[24px] border border-white/[0.10] bg-[#0c0c0c] ${wide ? 'max-w-3xl' : 'max-w-lg'}`}
      >
        <div className="flex items-center justify-between px-6 py-4">
          <h3 className="text-base font-medium text-g-text">{title}</h3>
          <button onClick={onClose} className="rounded-full p-2 text-g-muted hover:bg-g-surface2 hover:text-g-text">
            <Icon name="x" className="h-4 w-4" />
          </button>
        </div>
        <div className="overflow-y-auto px-6 pb-6">{children}</div>
      </div>
    </div>
  )
}

export function EmptyState({ icon = 'inbox', title, hint }: { icon?: IconName; title: string; hint?: string }) {
  return (
    <div className="flex flex-col items-center justify-center gap-2 py-10 text-center">
      <div className="rounded-2xl bg-g-surface2 p-3 text-g-muted">
        <Icon name={icon} className="h-6 w-6" />
      </div>
      <div className="text-sm text-g-text">{title}</div>
      {hint && <div className="max-w-sm text-xs leading-relaxed text-g-muted">{hint}</div>}
    </div>
  )
}

export function VaneLogo({ className = 'h-8 w-8' }: { className?: string }) {
  return (
    <svg className={className} viewBox="0 0 256 256" fill="none" aria-hidden="true">
      <defs>
        <linearGradient id="vane-logo-bg" x1="20" y1="16" x2="236" y2="240" gradientUnits="userSpaceOnUse">
          <stop offset="0%" stopColor="#162447" />
          <stop offset="52%" stopColor="#1D4ED8" />
          <stop offset="100%" stopColor="#5B9BFF" />
        </linearGradient>
        <linearGradient id="vane-logo-right" x1="112" y1="192" x2="202" y2="62" gradientUnits="userSpaceOnUse">
          <stop offset="0%" stopColor="#93C5FD" />
          <stop offset="100%" stopColor="#E0F2FE" />
        </linearGradient>
      </defs>
      <rect x="8" y="8" width="240" height="240" rx="56" fill="url(#vane-logo-bg)" />
      <rect x="9.5" y="9.5" width="237" height="237" rx="54.5" stroke="#FFFFFF" strokeOpacity="0.16" strokeWidth="3" />
      <polygon points="109,195 133,164 202,62 162,62" fill="url(#vane-logo-right)" />
      <polygon points="60,68 100,68 133,164 109,195" fill="#FFFFFF" />
    </svg>
  )
}

export type IconName =
  | 'power'
  | 'home'
  | 'nodes'
  | 'shield'
  | 'sparkles'
  | 'settings'
  | 'up'
  | 'down'
  | 'check'
  | 'x'
  | 'plus'
  | 'trash'
  | 'refresh'
  | 'play'
  | 'lock'
  | 'globe'
  | 'zap'
  | 'cpu'
  | 'wifi'
  | 'terminal'
  | 'alert'
  | 'external'
  | 'search'
  | 'inbox'
  | 'save'
  | 'download'
  | 'clock'
  | 'arrowRight'
  | 'chevronDown'
  | 'copy'
  | 'filter'
  | 'info'
  | 'layers'
  | 'qr'

const PATHS: Record<IconName, ReactNode> = {
  power: (
    <>
      <path d="M12 3v8.5" fill="none" stroke="currentColor" strokeWidth="2.1" strokeLinecap="round" />
      <path d="M6.6 6.8a7.8 7.8 0 1010.8 0" fill="none" stroke="currentColor" strokeWidth="2.1" strokeLinecap="round" />
    </>
  ),
  home: (
    <path
      d="M4 10.5L12 4l8 6.5V19a1.5 1.5 0 01-1.5 1.5H14.5V15a2.5 2.5 0 00-5 0v5.5H5.5A1.5 1.5 0 014 19v-8.5z"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.75"
      strokeLinecap="round"
      strokeLinejoin="round"
    />
  ),
  nodes: (
    <>
      <circle cx="6.5" cy="6.5" r="2.25" fill="none" stroke="currentColor" strokeWidth="1.75" />
      <circle cx="17.5" cy="6.5" r="2.25" fill="none" stroke="currentColor" strokeWidth="1.75" />
      <circle cx="12" cy="17.5" r="2.25" fill="none" stroke="currentColor" strokeWidth="1.75" />
      <path d="M8.75 6.5h6.5M7.8 8.5l3 7M16.2 8.5l-3 7" fill="none" stroke="currentColor" strokeWidth="1.65" strokeLinecap="round" />
    </>
  ),
  shield: (
    <path
      d="M12 3l7.5 2.8v5.7c0 4.6-3.1 8.4-7.5 9.8-4.4-1.4-7.5-5.2-7.5-9.8V5.8L12 3z"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.75"
      strokeLinecap="round"
      strokeLinejoin="round"
    />
  ),
  sparkles: (
    <>
      <path
        d="M11.5 3.5l1.6 4.7 4.7 1.6-4.7 1.6-1.6 4.7-1.6-4.7-4.7-1.6 4.7-1.6 1.6-4.7z"
        fill="none"
        stroke="currentColor"
        strokeWidth="1.75"
        strokeLinejoin="round"
      />
      <path d="M18.5 14.5l.8 2.2 2.2.8-2.2.8-.8 2.2-.8-2.2-2.2-.8 2.2-.8.8-2.2z" fill="currentColor" />
    </>
  ),
  settings: (
    <>
      <circle cx="12" cy="12" r="3" fill="none" stroke="currentColor" strokeWidth="1.75" />
      <path
        d="M12 3.2v2.1M12 18.7v2.1M3.2 12h2.1M18.7 12h2.1M5.8 5.8l1.5 1.5M16.7 16.7l1.5 1.5M18.2 5.8l-1.5 1.5M7.3 16.7l-1.5 1.5"
        fill="none"
        stroke="currentColor"
        strokeWidth="1.75"
        strokeLinecap="round"
      />
    </>
  ),
  up: <path d="M12 5v14m0-14l-5 5m5-5l5 5" fill="none" stroke="currentColor" strokeWidth="1.9" strokeLinecap="round" strokeLinejoin="round" />,
  down: <path d="M12 19V5m0 14l-5-5m5 5l5-5" fill="none" stroke="currentColor" strokeWidth="1.9" strokeLinecap="round" strokeLinejoin="round" />,
  check: <path d="M20 6L9 17l-5-5" fill="none" stroke="currentColor" strokeWidth="2.4" strokeLinecap="round" strokeLinejoin="round" />,
  x: <path d="M18 6L6 18M6 6l12 12" fill="none" stroke="currentColor" strokeWidth="2.2" strokeLinecap="round" />,
  plus: <path d="M12 5v14M5 12h14" fill="none" stroke="currentColor" strokeWidth="2.2" strokeLinecap="round" />,
  trash: (
    <path
      d="M4 7h16M9 7V4h6v3M6.5 7l1 13h9l1-13M10 11v6M14 11v6"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.8"
      strokeLinecap="round"
      strokeLinejoin="round"
    />
  ),
  refresh: (
    <path
      d="M20 11a8 8 0 10-2.3 6.3M20 4v7h-7"
      fill="none"
      stroke="currentColor"
      strokeWidth="2"
      strokeLinecap="round"
      strokeLinejoin="round"
    />
  ),
  play: <path d="M7 4l13 8-13 8V4z" />,
  lock: (
    <>
      <rect x="5" y="10.5" width="14" height="10" rx="2.5" />
      <path d="M8 10.5V7.5a4 4 0 018 0v3" fill="none" stroke="currentColor" strokeWidth="2" />
    </>
  ),
  globe: (
    <>
      <circle cx="12" cy="12" r="9" fill="none" stroke="currentColor" strokeWidth="1.8" />
      <path d="M3 12h18M12 3c3 3 4 6 4 9s-1 6-4 9c-3-3-4-6-4-9s1-6 4-9z" fill="none" stroke="currentColor" strokeWidth="1.5" />
    </>
  ),
  zap: (
    <path
      d="M13 3L5.5 13.5h5.5L10.5 21l8-10.5h-5.5L13 3z"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.75"
      strokeLinecap="round"
      strokeLinejoin="round"
    />
  ),
  cpu: (
    <>
      <rect x="6" y="6" width="12" height="12" rx="2" fill="none" stroke="currentColor" strokeWidth="1.8" />
      <rect x="9.5" y="9.5" width="5" height="5" rx="1" />
      <path d="M9 2v3M15 2v3M9 19v3M15 19v3M2 9h3M2 15h3M19 9h3M19 15h3" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" />
    </>
  ),
  wifi: (
    <>
      <path d="M2.5 9a14 14 0 0119 0M6 12.5a9 9 0 0112 0M9.5 16a4 4 0 015 0" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" />
      <circle cx="12" cy="19.5" r="1.4" />
    </>
  ),
  terminal: (
    <path
      d="M4 6h16a1 1 0 011 1v10a1 1 0 01-1 1H4a1 1 0 01-1-1V7a1 1 0 011-1zM7 10l2.5 2L7 14M12.5 14H17"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.8"
      strokeLinecap="round"
      strokeLinejoin="round"
    />
  ),
  alert: <path d="M12 3l10 17H2L12 3zm0 6v5m0 3v.5" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" />,
  external: <path d="M14 4h6v6M20 4l-9 9M11 6H5a1 1 0 00-1 1v12a1 1 0 001 1h12a1 1 0 001-1v-6" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" />,
  search: (
    <>
      <circle cx="11" cy="11" r="6.5" fill="none" stroke="currentColor" strokeWidth="2" />
      <path d="M16 16l4.5 4.5" stroke="currentColor" strokeWidth="2" strokeLinecap="round" />
    </>
  ),
  inbox: <path d="M4 5h16v10h-5l-1.5 3h-3L9 15H4V5z" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinejoin="round" />,
  save: (
    <path
      d="M5 3h11l4 4v13a1 1 0 01-1 1H5a1 1 0 01-1-1V4a1 1 0 011-1zm3 1v5h7V4M8 20v-6h8v6"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.8"
      strokeLinejoin="round"
    />
  ),
  download: <path d="M12 3v12m0 0l4.5-4.5M12 15l-4.5-4.5M4 19h16" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" />,
  clock: (
    <>
      <circle cx="12" cy="12" r="9" fill="none" stroke="currentColor" strokeWidth="1.8" />
      <path d="M12 7v5l3.5 2" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" />
    </>
  ),
  arrowRight: <path d="M5 12h14m-6-6l6 6-6 6" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" />,
  chevronDown: <path d="M6 9l6 6 6-6" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" />,
  copy: (
    <>
      <rect x="9" y="9" width="11" height="11" rx="2" fill="none" stroke="currentColor" strokeWidth="1.8" />
      <path d="M15 9V6a2 2 0 00-2-2H6a2 2 0 00-2 2v7a2 2 0 002 2h3" fill="none" stroke="currentColor" strokeWidth="1.8" />
    </>
  ),
  filter: <path d="M4 5h16l-6 8v5l-4 2v-7L4 5z" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinejoin="round" />,
  info: (
    <>
      <circle cx="12" cy="12" r="9" fill="none" stroke="currentColor" strokeWidth="1.8" />
      <path d="M12 11v5m0-8.5v.5" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" />
    </>
  ),
  layers: (
    <>
      <path d="M12 3l9 5-9 5-9-5 9-5z" />
      <path d="M3 13l9 5 9-5M3 17l9 5 9-5" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" />
    </>
  ),
  qr: (
    <>
      <rect x="3" y="3" width="7" height="7" rx="1" fill="none" stroke="currentColor" strokeWidth="1.8" />
      <rect x="14" y="3" width="7" height="7" rx="1" fill="none" stroke="currentColor" strokeWidth="1.8" />
      <rect x="3" y="14" width="7" height="7" rx="1" fill="none" stroke="currentColor" strokeWidth="1.8" />
      <path d="M14 14h3v3h-3zM20 14v3M14 20h3M17 20h4v1" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" />
    </>
  ),
}

export function Icon({ name, className = 'h-5 w-5' }: { name: IconName; className?: string }) {
  return (
    <svg className={className} viewBox="0 0 24 24" fill="currentColor" aria-hidden="true">
      {PATHS[name]}
    </svg>
  )
}

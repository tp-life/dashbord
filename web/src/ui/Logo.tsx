/** Dashbord mark: a "D" panel with a status dot. Source of truth: web/public/favicon.svg. */
export function Logo({ size = 36, className = '' }: { size?: number; className?: string }) {
  return (
    <svg width={size} height={size} viewBox="0 0 64 64" fill="none" className={className} aria-hidden>
      <rect width="64" height="64" rx="14" fill="#0f1115" />
      <path d="M20 17h10.5a15 15 0 0 1 0 30H20z" stroke="#fff" strokeWidth="6" strokeLinejoin="round" />
      <circle cx="32" cy="32" r="5" fill="#34c77b" />
    </svg>
  )
}

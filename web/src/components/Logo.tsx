export function Logo() {
  return (
    <span className="inline-flex items-center gap-2">
      <svg viewBox="0 0 20 20" className="size-5 text-accent" aria-hidden>
        <circle cx="8" cy="10" r="6.25" fill="none" stroke="currentColor" strokeWidth="2.5" />
        <circle cx="14" cy="10" r="4" fill="currentColor" />
      </svg>
      <span className="text-lg font-[650] tracking-[-0.01em]">behalf</span>
    </span>
  )
}

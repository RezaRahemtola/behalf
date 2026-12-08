export function Logo() {
  return (
    <span className="inline-flex items-center gap-2.5">
      <svg viewBox="0 0 32 32" className="size-7" aria-hidden>
        <rect width="32" height="32" rx="9" className="fill-accent" />
        <path
          d="M10 8h7.2c3 0 5 1.6 5 4.1 0 1.7-.9 2.9-2.4 3.5 1.9.5 3.1 1.9 3.1 3.9 0 2.8-2.2 4.5-5.5 4.5H10V8Zm4 3.1v3.2h2.8c1.1 0 1.8-.6 1.8-1.6s-.7-1.6-1.8-1.6H14Zm0 6.2v3.6h3.1c1.2 0 2-.7 2-1.8s-.8-1.8-2-1.8H14Z"
          className="fill-accent-fg"
        />
      </svg>
      <span className="text-lg font-semibold tracking-tight">Behalf</span>
    </span>
  )
}

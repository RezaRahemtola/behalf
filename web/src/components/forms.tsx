import { useId, type InputHTMLAttributes, type ReactNode } from 'react'
import { cn } from '../lib/cn'
import type { Period } from '../lib/rules'

const fieldBase =
  'min-h-[38px] rounded-md border border-line-3 bg-surface px-3 py-[7px] text-base text-fg shadow-[0_1px_0_rgba(30,34,60,0.03)] placeholder:text-faint ' +
  'focus:border-accent focus:shadow-[0_0_0_3px_var(--brand-ring)] focus:outline-none aria-invalid:border-danger disabled:opacity-60'

export const inputClass = 'w-full ' + fieldBase

// Field labels one control; the control gets id, aria-describedby and
// aria-invalid through the render prop.
export function Field({
  label,
  hint,
  error,
  className,
  children,
}: {
  label: ReactNode
  hint?: ReactNode
  error?: string
  className?: string
  children: (p: { id: string; 'aria-describedby'?: string; 'aria-invalid'?: boolean }) => ReactNode
}) {
  const id = useId()
  const hintId = hint ? id + '-hint' : undefined
  const errId = error ? id + '-err' : undefined
  const describedBy = [errId, hintId].filter(Boolean).join(' ') || undefined
  return (
    <div className={cn('flex flex-col gap-1.5', className)}>
      <label htmlFor={id} className="text-sm font-medium">
        {label}
      </label>
      {children({ id, 'aria-describedby': describedBy, 'aria-invalid': error ? true : undefined })}
      {error ? (
        <p id={errId} className="text-13 text-danger">
          {error}
        </p>
      ) : (
        hint && (
          <p id={hintId} className="text-13 text-muted">
            {hint}
          </p>
        )
      )}
    </div>
  )
}

export function TextInput(props: InputHTMLAttributes<HTMLInputElement>) {
  return <input {...props} className={cn(inputClass, props.className)} />
}

export function GnotInput({ className, ...props }: InputHTMLAttributes<HTMLInputElement>) {
  return (
    <div className="relative">
      <input inputMode="decimal" autoComplete="off" {...props} className={cn(inputClass, 'pr-16', className)} />
      <span className="pointer-events-none absolute inset-y-0 right-3 flex items-center text-sm text-muted">GNOT</span>
    </div>
  )
}

// PeriodInput is an amount and its period in one control: "6 GNOT per | day".
export function PeriodInput({
  period,
  onPeriod,
  className,
  ...props
}: InputHTMLAttributes<HTMLInputElement> & { period: Period; onPeriod: (p: Period) => void }) {
  return (
    <div
      className={cn(
        'flex min-h-[38px] items-center rounded-md border border-line-3 bg-surface shadow-[0_1px_0_rgba(30,34,60,0.03)] focus-within:border-accent focus-within:shadow-[0_0_0_3px_var(--brand-ring)] has-[[aria-invalid=true]]:border-danger',
        className,
      )}
    >
      <input inputMode="decimal" autoComplete="off" {...props} className="w-full min-w-0 bg-transparent py-[7px] pl-3 text-base outline-none placeholder:text-faint" />
      <span className="shrink-0 pr-2 text-sm whitespace-nowrap text-muted">GNOT per</span>
      <span className="relative flex shrink-0 items-center self-stretch border-l border-border">
        <select
          aria-label="Period"
          value={period}
          onChange={(e) => onPeriod(e.target.value as Period)}
          className="h-full cursor-pointer appearance-none bg-transparent py-0 pr-7 pl-2.5 text-base outline-none"
        >
          <option value="hour">hour</option>
          <option value="day">day</option>
          <option value="week">week</option>
        </select>
        <svg viewBox="0 0 24 24" className="pointer-events-none absolute right-2 size-3.5 text-muted" fill="none" stroke="currentColor" strokeWidth="1.8" aria-hidden>
          <path d="M6 9l6 6 6-6" />
        </svg>
      </span>
    </div>
  )
}

import { useId, type InputHTMLAttributes, type ReactNode } from 'react'
import { cn } from '../lib/cn'

const fieldBase =
  'min-h-[38px] rounded-md border border-line-3 bg-surface px-3 py-[7px] text-base text-fg shadow-[0_1px_0_rgba(30,34,60,0.03)] placeholder:text-faint ' +
  'focus:border-accent focus:shadow-[0_0_0_3px_var(--brand-ring)] focus:outline-none aria-invalid:border-danger disabled:opacity-60'

export const inputClass = 'w-full ' + fieldBase
export const selectClass = 'w-28 shrink-0 ' + fieldBase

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

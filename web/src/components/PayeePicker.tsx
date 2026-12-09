import { useState } from 'react'
import { payeeLabel } from '../lib/grantForm'
import type { RealmAgent } from '../lib/api'
import { isPayee } from '../lib/rules'
import { Avatar } from './Avatar'
import { inputClass } from './forms'
import { Box, Button, Icon } from './ui'

// PayeePicker edits the payee list; realm agents are one click, and a realm
// payee can be allowed to charge the grant directly (charge).
export function PayeePicker({
  id,
  value,
  onChange,
  agents,
  error,
  describedBy,
  charge,
  onCharge,
}: {
  id: string
  value: string[]
  onChange: (v: string[]) => void
  agents: RealmAgent[]
  error?: string
  describedBy?: string
  charge?: string[]
  onCharge?: (v: string[]) => void
}) {
  const [text, setText] = useState('')
  const [bad, setBad] = useState('')
  const label = (p: string) => payeeLabel(p, { me: '', agents })

  const add = (p: string) => {
    const v = p.trim()
    if (v === '') return
    if (!isPayee(v)) {
      setBad('Enter a g1 address or a gno.land/r/ realm path.')
      return
    }
    if (!value.includes(v)) onChange([...value, v])
    setText('')
    setBad('')
  }

  const unused = agents.filter((a) => !value.includes(a.realm))
  return (
    <div className="flex flex-col gap-2">
      <Box>
        {value.length > 0 && (
          <ul aria-label="Payees">
            {value.map((p) => {
              const bare = p.startsWith('g1')
              return (
                <li key={p} className="flex items-center gap-2.5 border-b border-line px-3 py-2.5">
                  <Avatar name={bare ? undefined : label(p)} address={p} />
                  <span className="flex min-w-0 flex-col leading-[19px]">
                    <span className="font-medium">{bare ? 'Address' : label(p)}</span>
                    <span className={bare ? 'font-mono text-[12.5px] break-all text-muted' : 'truncate text-13 text-muted'} title={p}>
                      {bare ? p : p.replace(/^gno\.land\//, '')}
                    </span>
                  </span>
                  <span className="ml-auto flex shrink-0 items-center gap-4">
                    {!bare && charge && onCharge && (
                      <label className="flex items-center gap-1.5 text-sm whitespace-nowrap">
                        <input
                          type="checkbox"
                          checked={charge.includes(p)}
                          onChange={(e) => onCharge(e.target.checked ? [...charge, p] : charge.filter((c) => c !== p))}
                        />
                        Can charge directly
                      </label>
                    )}
                    <button
                      type="button"
                      onClick={() => onChange(value.filter((x) => x !== p))}
                      aria-label={'Remove ' + label(p)}
                      className="cursor-pointer rounded-sm p-0.5 text-muted hover:bg-fill hover:text-fg"
                    >
                      <Icon name="x" className="size-3.5" />
                    </button>
                  </span>
                </li>
              )
            })}
          </ul>
        )}
        <div className="flex gap-2 p-2.5">
          <input
            id={id}
            value={text}
            onChange={(e) => setText(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === 'Enter') {
                e.preventDefault()
                add(text)
              }
            }}
            placeholder="g1… or gno.land/r/…"
            autoComplete="off"
            spellCheck={false}
            aria-invalid={bad || error ? true : undefined}
            aria-describedby={describedBy}
            className={inputClass + ' min-h-[34px] py-1'}
          />
          <Button type="button" variant="secondary" onClick={() => add(text)}>
            Add
          </Button>
        </div>
      </Box>
      {bad && <p className="text-13 text-danger">{bad}</p>}
      {unused.length > 0 && (
        <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-sm">
          <span className="text-muted">Services</span>
          {unused.map((a) => (
            <button key={a.realm} type="button" onClick={() => add(a.realm)} title={a.realm} className="link cursor-pointer">
              + {a.name}
              {a.paid && <span className="ml-1 text-muted">paid</span>}
            </button>
          ))}
        </div>
      )}
    </div>
  )
}

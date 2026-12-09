import { useState } from 'react'
import { payeeLabel } from '../lib/grantForm'
import type { RealmAgent } from '../lib/api'
import { isPayee } from '../lib/rules'
import { inputClass } from './forms'
import { Avatar } from './Avatar'
import { Button, Icon } from './ui'

// PayeePicker edits the payee list as chips; realm agents are one click.
export function PayeePicker({
  id,
  value,
  onChange,
  agents,
  error,
  describedBy,
}: {
  id: string
  value: string[]
  onChange: (v: string[]) => void
  agents: RealmAgent[]
  error?: string
  describedBy?: string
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
      {value.length > 0 && (
        <ul className="flex flex-wrap gap-2" aria-label="Payees">
          {value.map((p) => (
            <li key={p} className="inline-flex items-center gap-1.5 rounded-md border border-border bg-surface py-1 pr-1 pl-1.5 text-sm">
              <Avatar name={p.startsWith('g1') ? undefined : label(p)} address={p} size={20} />
              <span title={p}>{label(p)}</span>
              <button
                type="button"
                onClick={() => onChange(value.filter((x) => x !== p))}
                aria-label={'Remove ' + label(p)}
                className="cursor-pointer rounded-sm p-0.5 text-muted hover:bg-fill hover:text-fg"
              >
                <Icon name="close" className="size-3.5" />
              </button>
            </li>
          ))}
        </ul>
      )}
      <div className="flex gap-2">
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
          className={inputClass + ' font-mono'}
        />
        <Button type="button" variant="secondary" onClick={() => add(text)}>
          Add
        </Button>
      </div>
      {bad && <p className="text-13 text-danger">{bad}</p>}
      {unused.length > 0 && (
        <div className="flex flex-wrap items-center gap-2 text-sm">
          <span className="text-muted">Services</span>
          {unused.map((a) => (
            <button
              key={a.realm}
              type="button"
              onClick={() => add(a.realm)}
              title={a.realm}
              className="link cursor-pointer"
            >
              + {a.name}
              {a.paid && <span className="ml-1 text-muted">paid</span>}
            </button>
          ))}
        </div>
      )}
    </div>
  )
}

import { useId, useLayoutEffect, useRef, type KeyboardEvent, type ReactNode } from 'react'
import { CircleAlert } from 'lucide-react'
import { explain } from './managed'

export function Notice({ code, status }: { code?: string; status?: number }) {
  return code ? <div role="alert" className="alert"><CircleAlert aria-hidden />{explain(code, status)}</div> : null
}

// Keep the native cancel path, including any pending-operation guard, on
// hosts where the fallback open attribute does not handle Escape or Tab.
export function dialogFallback(event: KeyboardEvent<HTMLDialogElement>) {
  const dialog = event.currentTarget
  if (typeof dialog.showModal === 'function' || event.nativeEvent.isComposing) return
  if (event.key === 'Escape') {
    event.preventDefault()
    dialog.dispatchEvent(new Event('cancel', { cancelable: true }))
  } else if (event.key === 'Tab') {
    const buttons = dialog.querySelectorAll<HTMLButtonElement>('button:enabled')
    const first = buttons.item(0)
    const last = buttons.item(buttons.length - 1)
    if (document.activeElement === (event.shiftKey ? first : last)) {
      event.preventDefault()
      const target = event.shiftKey ? last : first
      target?.focus()
    }
  }
}

export function Confirm({ title, action, children, cancel, accept, disabled, opener }: {
  title: string; action: string; children: ReactNode; cancel: () => void; accept: () => void; disabled?: boolean
  opener?: Element | null
}) {
  const id = useId()
  const dialog = useRef<HTMLDialogElement>(null)
  const back = useRef<HTMLButtonElement>(null)
  useLayoutEffect(() => {
    const previous = opener ?? document.activeElement
    const el = dialog.current!
    if (el.showModal) el.showModal()
    else el.open = true
    back.current?.focus()
    return () => {
      el.close?.()
      if (previous instanceof HTMLElement && previous.isConnected) previous.focus()
    }
  }, [])
  return <dialog ref={dialog} aria-modal="true" aria-labelledby={id} aria-describedby={id + '-body'} onKeyDown={dialogFallback}
    onCancel={e => { e.preventDefault(); cancel() }}>
    <div className="stack">
      <h2 id={id}>{title}</h2>
      <div className="stack" id={id + '-body'}>{children}</div>
      <div className="row">
        <button ref={back} onClick={cancel}>取消</button>
        <button className="danger" disabled={disabled} onClick={accept}>{action}</button>
      </div>
    </div>
  </dialog>
}

export const yesNo = (value: boolean) => value ? '是' : '否'
export function Facts({ rows }: { rows: [string, ReactNode][] }) {
  return <dl className="facts-grid">{rows.map(([label, value]) =>
    <div key={label}><dt>{label}</dt><dd>{value}</dd></div>)}</dl>
}

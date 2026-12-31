import { useRef, useState } from 'react'
import type { Change, Group, Request, Result } from './business'
import type { Ready } from './useBusiness'

export type Receipt = Result<Change> & { deletedGroup?: Group }
export const updateKey = (id: number) => 'update:' + id
export function useChanges({ session, writable, reconcile }: Ready) {
  const [receipts, setReceipts] = useState<Record<string, Receipt>>({})
  const [retryGroup, setRetryGroup] = useState<Group>()
  const locks = useRef(new Set<string>())
  const [pending, setPending] = useState<string[]>([])
  const busy = (key: string) => {
    const keys = locks.current
    if (keys.has(key) || keys.has('delete') || key === 'delete' && keys.size) return true
    if ((key === 'create' || key === 'ordinary') && (keys.has('create') || keys.has('ordinary'))) return true
    if (key === 'all') return [...keys].some(k => k.startsWith('update:') || k === 'create')
    return (key.startsWith('update:') || key === 'create') && keys.has('all')
  }
  function dismiss(key: string) {
    setReceipts(old => {
      const next = { ...old }
      delete next[key]
      return next
    })
  }
  async function run(key: string, send: Request<Change>, deletedGroup?: Group) {
    if (!writable || busy(key)) return
    locks.current.add(key)
    setPending([...locks.current])
    dismiss(key)
    const result = await session.mutate('change:' + key, send, false)
    locks.current.delete(key)
    setPending([...locks.current])
    if (!result) return
    const { issue, data } = result
    if (issue.code !== 'confirmation_required') {
      setReceipts(old => ({ ...old, [key]: { ...result, deletedGroup } }))
      reconcile(data?.current, result.requestId)
    }
    if (key === 'create' && issue.code === 'first_update_failed' && data?.created && data.group) {
      setRetryGroup(data.group)
    }
    if (retryGroup && (key === updateKey(retryGroup.id) || key === 'all')) {
      const item = data?.updates?.find(u => u.groupId === retryGroup.id)
      if (item && (item.state === 'queued' || ['updated', 'unchanged'].includes(item.state) && !item.issue.code)) {
        setRetryGroup(undefined)
        dismiss('create')
      }
    }
    if (key === 'delete' && data?.current?.groups && retryGroup &&
        !data.current.groups.some(g => g.id === retryGroup.id)) {
      setRetryGroup(undefined)
      dismiss('create')
    }
    return result
  }
  const update = (id: number) => run(updateKey(id), (g, q) => session.api.UpdateGroup(g, q, id))
  return { run, update, busy, pending, receipts, dismiss, retryGroup,
    startAnother: () => { setRetryGroup(undefined); dismiss('create') } }
}
export type Changes = ReturnType<typeof useChanges>

import type { BackupPart } from './business'
import { validParts } from './useRestore'

export function partNames(parts: BackupPart[], ids: string[] | null) {
  return validParts(ids) ? ids.map(id => parts.find(p => p.id === id)?.name ?? id).join('、') : '待核对'
}

export function PartChoices({ label, parts, selected, select, disabled }: {
  label: string; parts: BackupPart[]; selected: string[]; select: (ids: string[]) => void; disabled: boolean
}) {
  if (!parts.length) return null
  return <div className="part-list" role="group" aria-label={label + '部件'}>
    {parts.map(p => {
      const checked = selected.includes(p.id)
      const description = label + '-' + p.id
      return <label key={p.id} className="part-choice" data-selected={checked}>
        <input type="checkbox" aria-label={label + ' ' + p.name} aria-describedby={description} disabled={disabled}
          checked={checked} onChange={() => select(checked ? selected.filter(id => id !== p.id) : [...selected, p.id])} />
        <span id={description}>
          <strong>{p.name}</strong>{p.sensitive && <span className="sensitive">敏感</span>}
          <span className="small">{p.description}</span>
        </span>
      </label>
    })}
  </div>
}

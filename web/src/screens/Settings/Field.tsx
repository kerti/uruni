import type { ReactNode } from 'react'

import { Label } from '@/components/ui/label'

/** A label, its input and an optional hint under it: the shape every Cadangan form field has. */
export default function Field({ id, label, hint, children }: { id: string; label: string; hint?: string; children: ReactNode }) {
  return (
    <div className="flex flex-col gap-1.5">
      <Label htmlFor={id}>{label}</Label>
      {children}
      {hint && <p className="text-sm text-muted-foreground">{hint}</p>}
    </div>
  )
}

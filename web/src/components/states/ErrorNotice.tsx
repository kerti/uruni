import type { ReactNode } from 'react'
import { WarningCircle } from '@phosphor-icons/react'

import { Button } from '@/components/ui/button'

/** Something failed, in words, and the one way forward: what ErrorState and
 * ScreenBoundary both look like. Terracotta --attention, never --destructive (see ErrorState). */
export default function ErrorNotice({ children, action }: { children: ReactNode; action?: { label: string; onClick: () => void } }) {
  return (
    <div role="alert" className="flex flex-col items-start gap-2 text-attention-text">
      <p className="flex items-center gap-2">
        <WarningCircle aria-hidden="true" className="shrink-0" />
        {children}
      </p>
      {/* Forest and full width (#313): this is the only way forward from here
          and harmless to tap, so it is the primary action - the terracotta
          line above carries the error, not the button. */}
      {action && (
        <Button size="lg" className="self-stretch" onClick={action.onClick}>
          {action.label}
        </Button>
      )}
    </div>
  )
}

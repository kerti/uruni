import { Dialog, DialogContent, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { copy } from '@/copy/id'
import type { ErrorMessages } from '@/lib/errorCopy'
import PasswordAsk from '@/screens/Settings/PasswordAsk'

/**
 * A small dialog that asks the current password and does one thing with it: the full export
 * (Unduh cadangan), Kembalikan data sebelumnya and the mail settings' two. It stands on the card, never over another
 * dialog (ADR-032). The form mounts only while the dialog is open, so every opening starts with
 * an empty field and no old error. `onConfirm` resolving closes it; a rejection stays under the field.
 */
export default function PasswordDialog({
  open,
  title,
  body,
  confirmLabel,
  busyLabel,
  messages,
  onConfirm,
  onClose,
}: {
  open: boolean
  title: string
  body: string
  confirmLabel: string
  busyLabel: string
  messages?: ErrorMessages
  onConfirm: (password: string) => Promise<void>
  onClose: () => void
}) {
  return (
    <Dialog open={open} onOpenChange={(next) => !next && onClose()}>
      <DialogContent closeLabel={copy.common.close}>
        <DialogHeader>
          <DialogTitle>{title}</DialogTitle>
        </DialogHeader>
        <PasswordAsk
          id="backup-ask-password"
          hint={body}
          confirmLabel={confirmLabel}
          busyLabel={busyLabel}
          cancelLabel={copy.common.close}
          messages={messages}
          onSubmit={async (password) => {
            await onConfirm(password)
            onClose()
          }}
          onCancel={onClose}
        />
      </DialogContent>
    </Dialog>
  )
}

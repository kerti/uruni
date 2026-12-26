import { copy } from '@/copy/id'
import { apiFetch } from '@/lib/api'
import { formatOffsiteTime } from '@/lib/offsite'

/** How often the newest backup is mailed to the treasurer (ADR-058). */
export type BackupsByMail = 'off' | 'daily' | 'weekly'

/** GET and PUT /api/user/mail (ADR-058, #1012): the signed-in user's own mail settings and
 * the marks beside them. Instants are whole seconds UTC (RFC 3339), read in the fund's zone
 * through formatOffsiteTime. `last_mailed_at` is absent until a backup was mailed; `last_failure`
 * is absent after a success, and its `code` is the sender's word for why (mailFailureText). */
export interface MailSettings {
  backup_alerts: boolean
  backups_by_mail: BackupsByMail
  last_mailed_at?: string
  last_failure?: MailFailure
}

/** The last failed send: the sender's code for why and when. One mark, overwritten by each failure and cleared by the next success. */
export interface MailFailure {
  code: string
  at: string
}

/** PUT /api/user/mail's body. `current_password` is sent only when backups by mail goes
 * from off to daily or weekly: the server asks for it then and never otherwise. */
export interface MailInput {
  backup_alerts: boolean
  backups_by_mail: BackupsByMail
  current_password?: string
}

const json = { 'Content-Type': 'application/json' }

export function getMailSettings(): Promise<MailSettings> {
  return apiFetch<MailSettings>('/api/user/mail')
}

export function saveMailSettings(input: MailInput): Promise<MailSettings> {
  return apiFetch<MailSettings>('/api/user/mail', { method: 'PUT', headers: json, body: JSON.stringify(input) })
}

/** POST /api/user/mail/send-now's answer: the settings as they stand after the send, and whether
 * the backup went with the mail (false: it was too big, and the mail says so). */
export interface SendNowResult extends MailSettings {
  attached: boolean
}

/** As long as the server allows itself for a send (backupTransferTimeout): giving up sooner would
 * call a mail that is still going out a lost connection. */
export const SEND_NOW_TIMEOUT_MS = 15 * 60 * 1000

/** Mails the newest backup to the signed-in user. The server answers once its mail relay has, which
 * for a large file on a slow uplink takes minutes. */
export function sendBackupNow(currentPassword: string): Promise<SendNowResult> {
  return apiFetch<SendNowResult>('/api/user/mail/send-now', {
    method: 'POST',
    headers: json,
    body: JSON.stringify({ current_password: currentPassword }),
    timeoutMs: SEND_NOW_TIMEOUT_MS,
  })
}

type Reason = keyof typeof copy.settings.backup.mail.reasons

/** The sender's codes (internal/email, internal/backupmail) by the sentence each reads as. */
const reasonsByCode: Partial<Record<string, Reason>> = {
  dial: 'cannotConnect',
  timeout: 'cannotConnect',
  greeting: 'cannotConnect',
  starttls: 'serverSettings',
  auth_unsupported: 'serverSettings',
  auth: 'serverSettings',
  mail_from: 'serverSettings',
  rcpt: 'recipient',
  data: 'message',
  no_passphrase: 'noPassphrase',
  settings_unreadable: 'settingsUnreadable',
  backup_unprepared: 'backupUnprepared',
}

/** Why a send failed, in words; a code not known reads as the unexpected. */
export function mailFailureText(code: string | undefined): string {
  const reason = code !== undefined && Object.hasOwn(reasonsByCode, code) ? reasonsByCode[code] : undefined
  return copy.settings.backup.mail.reasons[reason ?? 'other']
}

/** An instant as the fund's day and time of day, as the Cadangan status lines show it. */
export const formatMailTime = formatOffsiteTime

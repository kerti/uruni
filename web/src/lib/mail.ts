import { apiFetch } from '@/lib/api'
import { formatOffsiteTime } from '@/lib/offsite'

/** How often the newest backup is mailed to the treasurer (ADR-058). */
export type BackupsByMail = 'off' | 'daily' | 'weekly'

/** GET and PUT /api/user/mail (ADR-058, #1012): the signed-in user's own mail settings and
 * the marks beside them. Instants are whole seconds UTC (RFC 3339), read in the fund's zone
 * through formatOffsiteTime. `last_mailed_at` is absent until a backup was mailed; `last_failure`
 * is absent after a success, and its `code` is the sender's word for why (#1014). */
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

/** An instant as the fund's day and time of day, as the Cadangan status lines show it. */
export const formatMailTime = formatOffsiteTime

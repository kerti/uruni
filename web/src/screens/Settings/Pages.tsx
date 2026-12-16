import { Navigate, useNavigate, useParams } from 'react-router'

import BackLink from '@/components/BackLink'
import { copy } from '@/copy/id'
import Backup from '@/screens/Settings/Backup'
import DuesTiers from '@/screens/Settings/DuesTiers'
import FundName from '@/screens/Settings/FundName'
import Locations from '@/screens/Settings/Locations'
import Offsite from '@/screens/Settings/Offsite'
import PassThrough from '@/screens/Settings/PassThrough'
import ReportLink from '@/screens/Settings/ReportLink'
import User from '@/screens/Settings/User'
import type { Fund } from '@/lib/fund'

const sections = ['fund', 'locations', 'pass-through', 'dues-tiers', 'report', 'account', 'backup', 'offsite'] as const

/**
 * One section of Pengaturan on its own page, at `/settings/<section>` (ADR-054):
 * a way back to the index above the section, which is rendered as it always was
 * and whose heading is the page's h1. An unknown `<section>` goes back to the
 * index. The fund props are only for the two sections that write the fund.
 *
 * The sections own their `?edit=` dialogs, so the param lives on the page that
 * owns it.
 */
export default function SettingsPage({
  fund,
  onFundChanged,
  refreshFund,
}: {
  fund: Fund
  onFundChanged: (fund: Fund) => void
  refreshFund: () => Promise<void>
}) {
  const { section } = useParams()
  const navigate = useNavigate()
  if (!sections.some((s) => s === section)) return <Navigate to="/settings" replace />

  return (
    <div className="flex flex-col gap-4">
      <BackLink label={copy.settings.index.back} onClick={() => navigate('/settings')} />
      {section === 'fund' && <FundName fund={fund} onChanged={onFundChanged} refresh={refreshFund} />}
      {section === 'locations' && <Locations />}
      {section === 'pass-through' && <PassThrough />}
      {section === 'dues-tiers' && <DuesTiers />}
      {section === 'report' && <ReportLink fund={fund} onChanged={onFundChanged} refresh={refreshFund} />}
      {section === 'account' && <User />}
      {section === 'backup' && <Backup />}
      {section === 'offsite' && <Offsite />}
    </div>
  )
}

import { useCallback, useEffect, useRef } from 'react'
import { BrowserRouter, Navigate, Route, Routes, useLocation, useNavigate, useSearchParams } from 'react-router'

import ScreenBoundary from '@/components/states/ScreenBoundary'
import StatusBanners, { BannerSlotProvider } from '@/components/states/StatusBanners'
import { UpdateProvider } from '@/components/states/UpdateBanner'
import Shell from '@/components/Shell'
import { ToastProvider } from '@/components/toast/ToastProvider'
import { useArrivalToast } from '@/components/toast/useArrivalToast'
import type { ArrivalToast } from '@/components/toast/useArrivalToast'
import { useReloadNotice } from '@/lib/reloadNotice'
import Loading from '@/components/states/Loading'
import ErrorState from '@/components/states/ErrorState'
import Register from '@/screens/Register'
import Login from '@/screens/Login'
import Setup from '@/screens/Setup/Setup'
import RecordTransaction from '@/screens/RecordTransaction'
import type { Recorded } from '@/screens/RecordTransaction'
import Reconcile from '@/screens/Reconcile'
import DuesTierScreen from '@/screens/DuesTier'
import Incidentals from '@/screens/Incidentals'
import History from '@/screens/History/History'
import Transactions from '@/screens/History/Transactions'
import Reimbursements from '@/screens/History/Reimbursements'
import CorrectClaim from '@/screens/Reimbursements/Correct'
import type { TalanganState } from '@/screens/Reimbursements/helpers'
import Reconciliations from '@/screens/History/Reconciliations'
import DuesStatus from '@/screens/Dues/Status'
import PaymentHistory from '@/screens/Dues/PaymentHistory'
import Home from '@/screens/Home'
import Members from '@/screens/Members'
import Settings from '@/screens/Settings'
import SettingsPage from '@/screens/Settings/Pages'
import ClosedIncidentals from '@/screens/ClosedIncidentals'
import type { IncidentalOpenedState } from '@/components/OpenIncidentalDialog'
import { demoLoginOf, getSession } from '@/lib/auth'
import { type Fund, getFund } from '@/lib/fund'
import { useApi } from '@/lib/useApi'
import { DemoMode } from '@/lib/demoMode'
import { recordOriginFrom, returnToOf } from '@/lib/recordOrigin'
import { useRefetchKey } from '@/lib/useDialogParam'
import type { SessionStatus, AuthUser } from '@/lib/auth'
import type { RecordOriginState } from '@/lib/recordOrigin'
import { copy } from '@/copy/id'
import { hasCode } from '@/lib/errorCopy'

/**
 * Router root for the whole SPA.
 *
 * On mount it probes GET /api/session once and routes off the result:
 * `has_account: false` renders Register, `has_account: true, authenticated:
 * false` renders Login, and `authenticated: true` hands off to AuthedGate,
 * which probes GET /api/fund the same way: 404 renders Setup, 200 renders the
 * everyday-loop routes inside Shell. A successful register or login calls back
 * here and optimistically marks the session probe authenticated rather than
 * re-fetching /api/session, so the handoff needs no reload; Setup's onDone
 * re-probes GET /api/fund the same way.
 */
export default function App() {
  const [state, run] = useApi<SessionStatus>()

  // Probed once, on boot: `run` is a stable useCallback (useApi.ts), so this
  // effect never re-fires on its own. A session established afterward
  // (register/login) updates local state directly instead.
  useEffect(() => {
    void run(getSession)
  }, [run])

  // The last probe, for the handoffs below: a demo's login rides on the probe
  // (ADR-045), and a logout must land on a Login that still knows it.
  const probe = useRef<SessionStatus | undefined>(undefined)
  useEffect(() => {
    probe.current = state.data
  }, [state.data])

  function handleAuthenticated(_user: AuthUser) {
    // The server session is already established (register.go and login.go both
    // RenewToken + Put before answering 2xx) - this syncs the client's view of
    // /api/session without a second round trip.
    void run(async () => ({ ...demoFields(probe.current), authenticated: true, has_account: true }))
  }

  // Mirror image of handleAuthenticated, for the shell's logout button:
  // POST /api/logout has already destroyed the server session by the time
  // Shell calls this. has_account stays true - the account exists, only the
  // session is gone - so this lands on Login, never Register. useCallback
  // because Shell's success effect depends on this identity.
  const handleLoggedOut = useCallback(() => {
    void run(async () => ({ ...demoFields(probe.current), authenticated: false, has_account: true }))
  }, [run])

  return (
    <BrowserRouter>
      <UpdateProvider>
        <BannerSlotProvider>
          <StatusBanners />
          <ScreenBoundary page>
            <Routes>
              <Route
                path="*"
                element={
                  <AuthGate
                    state={state}
                    onRetry={() => void run(getSession)}
                    onAuthenticated={handleAuthenticated}
                    onLoggedOut={handleLoggedOut}
                  />
                }
              />
            </Routes>
          </ScreenBoundary>
        </BannerSlotProvider>
      </UpdateProvider>
    </BrowserRouter>
  )
}

function AuthGate({
  state,
  onRetry,
  onAuthenticated,
  onLoggedOut,
}: {
  state: ReturnType<typeof useApi<SessionStatus>>[0]
  onRetry: () => void
  onAuthenticated: (user: AuthUser) => void
  onLoggedOut: () => void
}) {
  if (state.status === 'idle' || state.status === 'loading') {
    return (
      <main className="flex min-h-dvh items-center justify-center p-6">
        <Loading />
      </main>
    )
  }

  if (state.status === 'error' || !state.data) {
    return (
      <main className="flex min-h-dvh items-center justify-center p-6">
        {state.error && <ErrorState error={state.error} onRetry={onRetry} />}
      </main>
    )
  }

  if (!state.data.has_account) {
    return <Register onRegistered={onAuthenticated} />
  }

  const demo = demoLoginOf(state.data)

  if (!state.data.authenticated) {
    return <Login onLoggedIn={onAuthenticated} demo={demo} />
  }

  return (
    <DemoMode.Provider value={demo !== null}>
      <ToastProvider>
        <AuthedGate onLoggedOut={onLoggedOut} />
      </ToastProvider>
    </DemoMode.Provider>
  )
}

/** The part of a probe that outlives a login or a logout: the demo's shared
 * login, if the server sent one. */
function demoFields(session: SessionStatus | undefined): Pick<SessionStatus, 'demo_email' | 'demo_password'> {
  return session ? { demo_email: session.demo_email, demo_password: session.demo_password } : {}
}

/** What a successful record hands to the screen it returns to (Beranda, or
 * the screen Catat was opened from) through the history entry it creates.
 * photoFailed is true only when a photo was picked and the transaction posted
 * but the receipt upload failed - never set for a transfer, which has no photo
 * field. */
interface RecordedState {
  // 'dues': a dues payment recorded through Catat's Iuran.
  // 'reimbursement': a Keluar ticked "ditalangi" - a Talangan claim.
  recorded: Recorded | 'dues'
  photoFailed?: boolean
}

/** The confirmation a navigation hands to the screen it lands on, if any: the
 * record form's (to wherever Catat returns) or Buka amplop's (to the new
 * amplop). A
 * failed photo upload replaces the ordinary success line rather than joining it
 * - the sentence already says the transaction is saved, so repeating
 * successIn/successOut would say the same thing twice in two tones - and is the
 * attention tone: the transaction is fine, but something did not go through. */
function pickArrivalToast(state: unknown): ArrivalToast | null {
  const s = state as Partial<RecordedState & IncidentalOpenedState> | null
  if (s?.incidentalOpened === true) return { tone: 'success', text: copy.incidentals.opened }
  const recorded = s?.recorded
  if (recorded === undefined) return null
  if (s?.photoFailed === true) {
    return {
      tone: 'attention',
      text: recorded === 'reimbursement' ? copy.receipts.reimbursementPhotoFailed : copy.receipts.transactionPhotoFailed,
    }
  }
  const text =
    recorded === 'reimbursement'
      ? copy.record.successFronted
      : recorded === 'in'
        ? copy.record.successIn
        : recorded === 'out'
          ? copy.record.successOut
          : recorded === 'transfer'
            ? copy.record.successTransfer
            : recorded === 'purpose'
              ? copy.record.successPurposeMove
              : recorded === 'dues'
                ? copy.dues.payment.success
                : null
  return text === null ? null : { tone: 'success', text }
}

/** "YYYY-MM" from a URL value, else null. */
function periodParam(value: string | null): string | null {
  return value !== null && /^\d{4}-(0[1-9]|1[0-2])$/.test(value) ? value : null
}

/**
 * Once GET /api/session says authenticated: true, this decides setup-vs-home
 * from GET /api/fund - the same probe-once shape as the session probe above.
 * A 404 (no fund yet) renders Setup; any other success renders the
 * everyday-loop routes inside Shell, titled with the fund's name. Register,
 * Login and the setup wizard stay outside it deliberately: there is no fund
 * to name in the header yet, and no session worth a logout button.
 */
function AuthedGate({ onLoggedOut }: { onLoggedOut: () => void }) {
  const [state, run] = useApi<Fund>()
  const navigate = useNavigate()
  const location = useLocation()
  // location.key, minus the entries a dialog pushes or clears - so opening a
  // dialog never reloads the list under it (useRefetchKey).
  const refetchKey = useRefetchKey()
  // Catat opened from another screen returns there on save and on Kembali
  // (#745); opened from its own nav button, it returns to Beranda.
  const recordReturn = returnToOf(location.state)
  const [searchParams, setSearchParams] = useSearchParams()

  // ?purpose=<id> - shared by three routes, read here for two of them
  // (History/Transactions.tsx reads its own). /record?purpose=<id> is
  // Incidentals.tsx's contribute/disburse entry point, reusing this form; a
  // missing or non-numeric value falls back to RecordTransaction's default
  // (the `kind: "main"` row) as if absent. /incidentals?purpose=<id> is
  // Home's purpose-breakdown row and Pengaturan's incidentals cards: the only
  // way that route renders a detail view now that its list is retired.
  // (Beranda is the only door since ADR-047; Pengaturan's cards are gone.)
  // /history/transactions?purpose=<id> is the filter ADR-032 makes a closed
  // envelope's only route to its own record.
  const rawPurpose = searchParams.get('purpose')
  const parsedPurpose = rawPurpose === null || rawPurpose.trim() === '' ? NaN : Number(rawPurpose)
  const initialPurposeId = Number.isInteger(parsedPurpose) && parsedPurpose > 0 ? parsedPurpose : null

  // /record?member=<id> (ADR-034): Incidentals.tsx's participation row action
  // pre-chooses the contributor as ?purpose= pre-chooses the envelope - a
  // missing or unparseable value falls back to nobody named.
  const rawMember = searchParams.get('member')
  const parsedMember = rawMember === null || rawMember.trim() === '' ? NaN : Number(rawMember)
  const initialMemberId = Number.isInteger(parsedMember) && parsedMember > 0 ? parsedMember : null
  // /record?amount=<rupiah> (#746): the participation row's Catat sumbangan
  // opens with what that member still owes toward the envelope's minimum.
  // Parsed like ?member=; anything but a positive integer leaves Jumlah empty.
  const rawAmount = searchParams.get('amount')
  const parsedAmount = rawAmount === null || rawAmount.trim() === '' ? NaN : Number(rawAmount)
  const initialAmount = Number.isSafeInteger(parsedAmount) && parsedAmount > 0 ? parsedAmount : null

  // /dues-tiers?tier=<id> is a tier's screen, reached from the Kategori
  // card in Pengaturan only - parsed like /incidentals?purpose=<id> above.
  const rawTier = searchParams.get('tier')
  const parsedTier = rawTier === null || rawTier.trim() === '' ? NaN : Number(rawTier)
  const tierId = Number.isInteger(parsedTier) && parsedTier > 0 ? parsedTier : null

  // /reimbursements/correct?id=<id> is one claim's screen, reached from
  // Talangan's row only - parsed like ?tier= above. Without a usable id there
  // is nothing to show, so it redirects to the tab. /reimbursements/settle?id=
  // redirects to the tab's settle dialog (ADR-046).
  const rawClaim = searchParams.get('id')
  const parsedClaim = rawClaim === null || rawClaim.trim() === '' ? NaN : Number(rawClaim)
  const claimId = Number.isInteger(parsedClaim) && parsedClaim > 0 ? parsedClaim : null
  const backToTalangan = () => navigate('/history/reimbursements')
  const talanganDone = (reimbursementDone: TalanganState['reimbursementDone']) =>
    navigate('/history/reimbursements', { state: { reimbursementDone } satisfies TalanganState })

  useEffect(() => {
    void run(getFund)
  }, [run])

  useArrivalToast(pickArrivalToast)
  useReloadNotice()

  // The record form's onRecorded contract (RecordTransaction.tsx): fired once
  // after a successful POST /api/transactions. Home reads refetchKey to
  // refetch on this navigation, so the new entry shows in recent activity; the
  // success message stays here, not duplicated inside Home.
  //
  // Carried as router location state, not component state: state on this
  // component outlives the navigation, so recording once and later opening
  // the form again would show the old confirmation on the way back. A history
  // entry's state belongs to that entry alone, the lifetime this message
  // wants.
  function handleRecorded(recorded: Recorded, photoFailed?: boolean) {
    navigate(recordReturn ?? '/', { state: { recorded, photoFailed } satisfies RecordedState })
  }

  if (state.status === 'idle' || state.status === 'loading') {
    return (
      <main className="flex min-h-dvh items-center justify-center p-6">
        <Loading />
      </main>
    )
  }

  if (state.status === 'error') {
    if (hasCode(state.error, 'not_found')) {
      return <Setup onDone={() => void run(getFund)} />
    }
    return (
      <main className="flex min-h-dvh items-center justify-center p-6">
        {state.error && <ErrorState error={state.error} onRetry={() => void run(getFund)} />}
      </main>
    )
  }

  const title = state.data?.name ?? copy.app.name
  const recordDuesPeriod = periodParam(searchParams.get('period'))
  const recordDues = searchParams.get('type') === 'dues'
  // "Pengeluaran ini ditalangi": form mode is a route (ADR-032), like
  // ?type=dues. Written with replace so ticking it adds no history entry, and
  // with the entry's state, which a replace would otherwise drop - and with it
  // the screen Catat returns to.
  const recordFronted = searchParams.get('fronted') === '1'
  const setRecordFronted = (next: boolean) =>
    setSearchParams(
      (prev) => {
        const params = new URLSearchParams(prev)
        if (next) params.set('fronted', '1')
        else params.delete('fronted')
        return params
      },
      { replace: true, state: location.state },
    )
  return (
    <Routes>
      <Route
        path="/record"
        element={
          <Shell title={title} onLoggedOut={onLoggedOut}>
            <RecordTransaction
              onRecorded={handleRecorded}
              onCancel={() => navigate(recordReturn ?? '/')}
              initialPurposeId={initialPurposeId}
              initialMemberId={initialMemberId}
              initialAmount={initialAmount}
              initialDues={recordDues}
              initialDuesPeriod={recordDuesPeriod}
              fronted={recordFronted}
              onFrontedChange={setRecordFronted}
              onDuesRecorded={() => navigate(recordReturn ?? '/', { state: { recorded: 'dues' } satisfies RecordedState })}
            />
          </Shell>
        }
      />
      <Route
        path="/reconcile"
        element={
          <Shell title={title} onLoggedOut={onLoggedOut}>
            <Reconcile onDone={() => navigate('/')} onCancel={() => navigate('/')} />
          </Shell>
        }
      />
      {/* Riwayat (M6.23, ADR-032): a tab strip over an Outlet, one Shell for
          every tab. Iuran's tab is the payment history alone (#228); the
          status matrix is its own screen at /dues, below. */}
      <Route
        path="/history"
        element={
          <Shell title={title} onLoggedOut={onLoggedOut}>
            <History />
          </Shell>
        }
      >
        <Route index element={<Navigate to="transactions" replace />} />
        <Route path="transactions" element={<Transactions refetchKey={refetchKey} />} />
        <Route path="dues" element={<PaymentHistory onOpenStatus={() => navigate('/dues')} refetchKey={refetchKey} />} />
        <Route path="reimbursements" element={<Reimbursements refetchKey={refetchKey} />} />
        <Route path="reconciliations" element={<Reconciliations refetchKey={refetchKey} />} />
      </Route>
      {/* The dues status roster, its own screen again (#228): one month's
          reading does not share a page with an unbounded list, so it sits
          one row away from Riwayat's Iuran tab rather than on top of it
          (ADR-032). Back returns to that tab, not home. */}
      <Route
        path="/dues"
        element={
          <Shell title={title} onLoggedOut={onLoggedOut}>
            <DuesStatus
              onBack={() => navigate('/history/dues')}
              onRecordPayment={(target) =>
                navigate(target ? `/record?type=dues&member=${target.memberId}&period=${target.period}` : '/record?type=dues', {
                  state: recordOriginFrom(location),
                })
              }
              refetchKey={refetchKey}
            />
          </Shell>
        }
      />
      {/* The reimbursements screen's own former address (through M6.24) -
          Talangan now lives at /history/reimbursements (#226, ADR-032),
          same redirect precedent as /dues above. */}
      <Route path="/reimbursements" element={<Navigate to="/history/reimbursements" replace />} />
      {/* #368, ADR-032: recording a claim is Catat's Keluar with "Pengeluaran
          ini ditalangi" ticked, so its own former address redirects there
          (same precedent as /dues/payment below). Correct is a
          screen: cancel and success both return to the tab, and success
          hands its confirmation back through router state. */}
      <Route path="/reimbursements/new" element={<Navigate to="/record?fronted=1" replace />} />
      {/* ADR-046: settling is a dialog on the tab, so the screen's old address
          is a redirect to it, the dialog open - a bookmark or an old link
          still lands on the claim. Without a usable id, the tab alone. */}
      <Route
        path="/reimbursements/settle"
        element={<Navigate to={claimId === null ? '/history/reimbursements' : `/history/reimbursements?edit=settle:${claimId}`} replace />}
      />
      <Route
        path="/reimbursements/correct"
        element={
          claimId === null ? (
            <Navigate to="/history/reimbursements" replace />
          ) : (
            <Shell title={title} onLoggedOut={onLoggedOut}>
              <CorrectClaim claimId={claimId} onDone={() => talanganDone('corrected')} onCancel={backToTalangan} />
            </Shell>
          )
        }
      />
      {/* The dues payment form's own former address (M6.13) - it is Catat's
          fourth Jenis now (#315), opened with Iuran chosen and the matrix as
          the door to return through. */}
      <Route
        path="/dues/payment"
        element={<Navigate to="/record?type=dues" state={{ returnTo: '/dues' } satisfies RecordOriginState} replace />}
      />
      <Route
        path="/members"
        element={
          <Shell title={title} onLoggedOut={onLoggedOut}>
            <Members />
          </Shell>
        }
      />
      {/* Pengaturan is an index with a page per section (ADR-054). Both read the
          fund this gate already holds rather than fetching it again, and a
          change lands here silently: a visible run would drop to the loading
          screen and remount the page. */}
      <Route
        path="/settings"
        element={
          <Shell title={title} onLoggedOut={onLoggedOut}>
            {state.data && <Settings fund={state.data} />}
          </Shell>
        }
      />
      <Route
        path="/settings/:section"
        element={
          <Shell title={title} onLoggedOut={onLoggedOut}>
            {state.data && (
              <SettingsPage
                fund={state.data}
                onFundChanged={(fund) => void run(async () => fund, { silent: true })}
                refreshFund={() => run(getFund, { silent: true })}
              />
            )}
          </Shell>
        }
      />
      {/* #263/ADR-032: the list view is retired, so /incidentals is only
          ever a detail view reached with ?purpose=<id> (a Beranda row, or a
          card on the closed list). Without one - a bare visit, or an
          unparseable value - there is nothing here to show, so this
          redirects to Beranda, where envelopes are listed (ADR-047). */}
      {/* Closed envelopes, behind Beranda's closed row (#319, ADR-047). */}
      <Route
        path="/incidentals/closed"
        element={
          <Shell title={title} onLoggedOut={onLoggedOut}>
            <ClosedIncidentals onBack={() => navigate('/')} onOpen={(purposeId) => navigate(`/incidentals?purpose=${purposeId}`)} />
          </Shell>
        }
      />
      <Route
        path="/incidentals"
        element={
          initialPurposeId === null ? (
            <Navigate to="/" replace />
          ) : (
            <Shell title={title} onLoggedOut={onLoggedOut}>
              <Incidentals
                onBack={() => navigate('/')}
                onRecordFor={(purposeId, memberId, amount) =>
                  navigate(
                    `/record?purpose=${purposeId}${memberId !== undefined ? `&member=${memberId}` : ''}${amount !== undefined ? `&amount=${amount}` : ''}`,
                    {
                      state: recordOriginFrom(location),
                    },
                  )
                }
                onViewTransactionsFor={(purposeId) => navigate(`/history/transactions?purpose=${purposeId}`)}
                purposeId={initialPurposeId}
              />
            </Shell>
          )
        }
      />
      {/* #285: a tier holds a name and a price history, which a dialog
          has neither the height for nor one unambiguous way out of. Like
          /incidentals, this route is only ever a detail view: without a
          usable ?tier=<id> there is nothing to show, so it redirects to
          Pengaturan's Kategori iuran page, which owns the list. */}
      <Route
        path="/dues-tiers"
        element={
          tierId === null ? (
            <Navigate to="/settings/dues-tiers" replace />
          ) : (
            <Shell title={title} onLoggedOut={onLoggedOut}>
              <DuesTierScreen tierId={tierId} onBack={() => navigate('/settings/dues-tiers')} />
            </Shell>
          )
        }
      />
      <Route
        path="*"
        element={
          <Shell title={title} onLoggedOut={onLoggedOut}>
            <Home
              refetchKey={refetchKey}
              onReconcile={() => navigate('/reconcile')}
              onOpenIncidental={(purposeId) => navigate(`/incidentals?purpose=${purposeId}`)}
              onIncidentalOpened={(purposeId) =>
                // Straight onto the new amplop (#745), in place of the dialog's
                // entry: back from there is Beranda, not the dialog again.
                navigate(`/incidentals?purpose=${purposeId}`, {
                  replace: true,
                  state: { incidentalOpened: true } satisfies IncidentalOpenedState,
                })
              }
              onViewClosedIncidentals={() => navigate('/incidentals/closed')}
              onViewTransactionsFor={(purposeId) => navigate(`/history/transactions?purpose=${purposeId}`)}
              onViewTransactionsForAccount={(accountId) => navigate(`/history/transactions?account=${accountId}`)}
              onViewHistory={() => navigate('/history/transactions')}
              onViewOwed={() => navigate('/history/reimbursements')}
            />
          </Shell>
        }
      />
    </Routes>
  )
}

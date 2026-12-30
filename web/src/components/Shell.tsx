import { useEffect, useLayoutEffect, useRef, type ReactNode } from 'react'
import { ClockCounterClockwise, GearSix, House, Plus, SignOut, Users } from '@phosphor-icons/react'
import { Link, useLocation } from 'react-router'

import AppVersion from '@/components/AppVersion'
import { LogoMark } from '@/components/Logo'
import { Button } from '@/components/ui/button'
import ErrorState from '@/components/states/ErrorState'
import ScreenBoundary from '@/components/states/ScreenBoundary'
import { useBannerSlot } from '@/components/states/bannerSlot'
import { copy } from '@/copy/id'
import { activeTab } from '@/lib/activeTab'
import { logout } from '@/lib/auth'
import { useWrite } from '@/lib/useApi'

/** The footer's five destinations, in order (ADR-032). Kept here rather than
 * passed in: the bar is the app's navigation, and a caller that could vary it
 * could give one screen a different app. `primary` marks Catat, the one
 * raised slot. Riwayat's icon is a clock, not a money glyph: Design-System.md
 * rules those out as imagery. */
const navItems = [
  { to: '/', icon: House, label: copy.shell.nav.home, primary: false },
  { to: '/history', icon: ClockCounterClockwise, label: copy.shell.nav.history, primary: false },
  // Plus, not CirclePlus: the circle is already drawn around it.
  { to: '/record', icon: Plus, label: copy.shell.nav.record, primary: true },
  { to: '/members', icon: Users, label: copy.shell.nav.members, primary: false },
  { to: '/settings', icon: GearSix, label: copy.shell.nav.settings, primary: false },
] as const

/**
 * The frame every authenticated screen renders inside. Three jobs, and
 * deliberately no more:
 *
 * 1. A header naming the fund, so the treasurer always knows which kas she is
 *    looking at, with the app's only logout affordance next to it.
 * 2. Safe-area padding, so the header clears a notch and the footer clears a
 *    home indicator. index.html carries the matching `viewport-fit=cover`;
 *    without it the env() insets are all zero.
 * 3. A fixed footer carrying the app's five destinations - Beranda,
 *    Riwayat, Catat, Anggota, Pengaturan (ADR-032). Five is the platform's
 *    cap for a tab bar: at 375px that is 75px a tab, which fits an 11px
 *    label. Four are nouns; Catat is the one privileged verb ADR-032 allows,
 *    which is why it alone renders as a raised Forest pill.
 *
 * Catat is a tab, so a screen may not also have Design-System.md's circular
 * add-FAB (a second entry point). Iuran is a tab under Riwayat (History.tsx,
 * /history/dues), not on this bar: dues status is one reading of one month.
 * That tab is the payment history; the status matrix is its own screen at
 * /dues, opened from the tab.
 *
 * Reconcile is deliberately not a tab: the reconciliation banner on home IS
 * its affordance, and a tab would give that screen a second door.
 *
 * The header's fund name is a link home as well - a second way to the same
 * place, never the only one: a top-corner control is the hardest thing on a
 * phone to reach one-handed, which is why the Beranda tab stays.
 *
 * Active state: a Forest line on the bar's top edge above the current slot,
 * plus a Forest caption and icon - the line is the half that is not color. It
 * is the same for all five, Catat included, which lets Catat's raised Forest
 * circle stay identical on every screen: the circle is the verb's permanent
 * emphasis, never "you are here". `aria-current` is what assistive tech
 * reads. Resting slots sit at 80% of muted-foreground, icon and caption
 * alike, which keeps the icons at the 3:1 non-text contrast minimum.
 *
 * Every slot reserves the same icon row above its caption, so all five
 * captions sit on one baseline; Catat's row stays empty and its icon rides in
 * the circle above it. Icons keep one size when active for the same reason.
 */
export default function Shell({
  title,
  onLoggedOut,
  children,
}: {
  /** Shown as the header's heading - the fund's name (GET /api/fund). */
  title: string
  /** Called once POST /api/logout has succeeded, so App can re-render Login. */
  onLoggedOut: () => void
  children: ReactNode
}) {
  const [state, run] = useWrite<void>(null)
  const current = activeTab(
    useLocation().pathname,
    navItems.map(({ to }) => to),
  )

  useEffect(() => {
    if (state.status === 'success') onLoggedOut()
  }, [state.status, onLoggedOut])

  const loggingOut = state.status === 'loading'

  // Both bars are fixed, so nothing in the page's flow can push them - or be
  // pushed by them. The header's height varies (the notch inset, a banner in
  // the slot below its row), so both are measured onto the root:
  // --shell-header is what main's top padding and the toast read (each falls
  // back to the bare header's height while it is unset), and the pair is
  // index.css's scroll-padding, so focus never parks a field under a bar.
  const header = useRef<HTMLElement>(null)
  const nav = useRef<HTMLElement>(null)
  const bannerSlot = useBannerSlot()
  useLayoutEffect(() => {
    const bars = [
      [header.current, '--shell-header'],
      [nav.current, '--shell-nav'],
    ] as const
    const root = document.documentElement
    const measure = () => {
      for (const [el, name] of bars) if (el) root.style.setProperty(name, `${el.getBoundingClientRect().height}px`)
    }
    measure()
    const observer = new ResizeObserver(measure)
    for (const [el] of bars) if (el) observer.observe(el)
    return () => {
      observer.disconnect()
      for (const [, name] of bars) root.style.removeProperty(name)
    }
  }, [])

  return (
    <div className="flex min-h-dvh flex-col bg-background">
      {/* Fixed, like the footer, not sticky: a sticky header belongs to the
          page, so iOS's bounce past the top pulled it down with the content
          while the fixed footer stayed put. Pinned, the page bounces beneath
          both bars, as a native app's does. main reserves its height. */}
      <header ref={header} className="fixed inset-x-0 top-0 z-10 border-b border-border pt-[env(safe-area-inset-top)] header-glass">
        {/* One column for every screen (max-w-xl, 576px): on a phone it is
            the whole width; on a tablet the header, each screen and the
            footer's buttons line up in it, while the bars' glass still spans
            the screen. */}
        <div className="mx-auto flex w-full max-w-xl items-center justify-between gap-3 py-2 pl-[max(1rem,env(safe-area-inset-left))] pr-[max(1rem,env(safe-area-inset-right))]">
          <div className="flex min-w-0 items-center gap-2.5">
            {/* The mark, left of the fund's name (#356). A second way home
                for a thumb, but not for a keyboard or a screen reader: the
                title link below already is that, and announcing the same
                destination twice is noise. */}
            <Link to="/" tabIndex={-1} aria-hidden="true" className="shrink-0">
              <LogoMark className="size-7" />
            </Link>
            <div className="flex min-w-0 flex-col">
              <h1 className="min-w-0 truncate text-lg font-semibold">
                {/* No aria-label: one here would become the *heading's*
                accessible name too, so the h1 would announce as "Kas RT 04 -
                kembali ke beranda" rather than the fund's name. A title link
                named after the site is the pattern a screen reader already
                knows. */}
                <Link to="/" className="block truncate rounded-lg outline-none focus-visible:ring-3 focus-visible:ring-ring/50">
                  {title}
                </Link>
              </h1>
              <AppVersion />
            </div>
          </div>
          {/* The label is on the button, not a tooltip - a tooltip is
              invisible to a thumb. */}
          <Button
            variant="ghost"
            size="icon"
            onClick={() => void run(logout)}
            disabled={loggingOut}
            aria-label={loggingOut ? copy.shell.loggingOut : copy.shell.logout}
          >
            <SignOut aria-hidden="true" />
          </Button>
        </div>
        {/* The offline and update banners land here while Shell is up
            (StatusBanners.tsx): in the page's flow they would sit beneath
            this fixed header, hidden. Below the row, so the fund's name keeps
            the top; pinned with it, so a waiting update stays in view. */}
        <div ref={bannerSlot} />
      </header>

      {/* Both bars are fixed, so main reserves them. Top: the measured
          header (--shell-header, above; the fallback is the bare header: the
          notch inset, its 2.75rem row - the 44px logout button sets it -
          plus py-2 and the 1px border) and the page's own 1rem. Bottom: the bar
          (3.75rem), Catat's circle rising 1.75rem above it, and the
          home-indicator inset - otherwise the first and last rows of every
          screen sit under a bar. */}
      <main className="flex-1 pt-[calc(var(--shell-header,calc(env(safe-area-inset-top)+3.75rem+1px))+1rem)] pb-[calc(env(safe-area-inset-bottom)+6rem)] pl-[max(1rem,env(safe-area-inset-left))] pr-[max(1rem,env(safe-area-inset-right))]">
        <div className="mx-auto w-full max-w-xl">
          {state.status === 'error' && state.error && (
            <div className="mb-4">
              <ErrorState error={state.error} onRetry={() => void run(logout)} />
            </div>
          )}
          <ScreenBoundary>{children}</ScreenBoundary>
        </div>
      </main>

      <nav
        ref={nav}
        aria-label={copy.shell.nav.label}
        className="fixed inset-x-0 bottom-0 z-20 border-t border-border pb-[env(safe-area-inset-bottom)] bar-glass"
      >
        <ul className="mx-auto flex w-full max-w-xl items-stretch">
          {navItems.map(({ to, icon: Icon, label, primary }) => {
            const isActive = current === to
            return (
              <li key={to} className="flex-1">
                {/* A link, not a Button: these are destinations. The active
                  tab comes from the URL (lib/activeTab), not from anything Shell
                  remembers, so a deep link and a back button both land on
                  the right tab; Riwayat stays current across every
                  /history/* tab, and a screen outside the five trees lights
                  the tab it belongs to. */}
                <Link
                  to={to}
                  aria-current={isActive ? 'page' : undefined}
                  className={
                    // min-h-15 with pb-2 leaves 8px over the icon row, matching
                    // the 8px under the caption.
                    `relative flex min-h-15 flex-col items-center justify-end gap-1 px-1 pb-2 text-[11px] leading-4 font-medium ${
                      isActive ? 'text-primary' : 'text-muted-foreground'
                    }`
                  }
                >
                  {/* -top-px lays the line over the bar's own border. */}
                  {isActive && <span aria-hidden="true" data-nav-marker className="absolute inset-x-0 -top-px h-0.5 bg-primary" />}
                  <span className="flex h-6 items-center justify-center">
                    {primary ? (
                      // Inside the link, so the part above the bar is
                      // still Catat's touch target. fab-glass (index.css)
                      // lifts it clearly above the bar's own shadow-bar.
                      <span
                        data-nav-raised
                        className="absolute -top-7 left-1/2 flex size-14 -translate-x-1/2 items-center justify-center rounded-full bg-primary text-primary-foreground fab-glass glass-rim"
                      >
                        <Icon aria-hidden="true" className="size-7" />
                      </span>
                    ) : (
                      <Icon aria-hidden="true" className="size-6" />
                    )}
                  </span>
                  <span>{label}</span>
                </Link>
              </li>
            )
          })}
        </ul>
      </nav>
    </div>
  )
}

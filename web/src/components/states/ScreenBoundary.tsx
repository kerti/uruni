import { Component, type ReactNode } from 'react'
import { useLocation } from 'react-router'

import ErrorNotice from '@/components/states/ErrorNotice'
import { useReloadApp } from '@/components/states/updateContext'
import { copy } from '@/copy/id'

type CatcherProps = { place: string; fallback: ReactNode; children: ReactNode }

/** React offers catching a render error to class components only. */
class Catcher extends Component<CatcherProps, { failed: boolean; place: string }> {
  state = { failed: false, place: this.props.place }

  static getDerivedStateFromError() {
    return { failed: true }
  }

  static getDerivedStateFromProps({ place }: CatcherProps, state: { place: string }) {
    return place === state.place ? null : { failed: false, place }
  }

  render() {
    return this.state.failed ? this.props.fallback : this.props.children
  }
}

function ScreenFailed() {
  return <ErrorNotice action={{ label: copy.common.updateReload, onClick: useReloadApp() }}>{copy.common.screenFailed}</ErrorNotice>
}

/**
 * A screen that throws while rendering is replaced by a sentence and a reload, never by
 * a blank page (#1084). The case that asked for it: after an upgrade the cached old app
 * keeps running until she reloads, and the new server may answer in a shape it cannot read.
 *
 * Mounted twice. Inside Shell, so the header, the update banner in it and the footer stay
 * usable; and around the routes (`page`), for the screens without Shell and for Shell itself.
 *
 * Going to another address clears it. The address is compared, not used as a key: a key
 * would remount every healthy screen whenever its address changes.
 */
export default function ScreenBoundary({ page = false, children }: { page?: boolean; children: ReactNode }) {
  const { pathname, search } = useLocation()
  const fallback = page ? (
    <main className="flex min-h-dvh items-center justify-center p-6">
      <ScreenFailed />
    </main>
  ) : (
    // Centred between Shell's bars, away from the update banner in the header, which may be
    // offering the same reload. The height is the screen less what Shell's main reserves.
    <div className="flex min-h-[calc(100dvh-var(--shell-header,calc(env(safe-area-inset-top)+3.75rem+1px))-1rem-env(safe-area-inset-bottom)-6rem)] flex-col justify-center">
      <ScreenFailed />
    </div>
  )
  return (
    <Catcher place={pathname + search} fallback={fallback}>
      {children}
    </Catcher>
  )
}

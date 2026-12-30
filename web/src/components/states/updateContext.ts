import { createContext, useContext } from 'react'

/** Whether a new build is waiting, and what takes it (UpdateBanner.tsx). Its own module
 * so UpdateBanner.tsx exports only components, which fast refresh needs. */
export const UpdateContext = createContext<{ needRefresh: boolean; reload: () => void }>({ needRefresh: false, reload: () => {} })

/** Loads the app again: into the waiting build when there is one, as the banner does,
 * and as it is otherwise. Taking a build that is not there would do nothing at all. */
export function useReloadApp() {
  const { needRefresh, reload } = useContext(UpdateContext)
  return needRefresh ? reload : () => window.location.reload()
}

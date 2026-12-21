import { lazy, Suspense, type ComponentType, type ReactNode } from 'react'

/**
 * A component whose code loads on its first render (showing `fallback`, or what it returns for the props, meanwhile). Hosts use it for the
 * components they hand to modules, so that code stays out of the entry chunk until something renders it.
 */
export function lazyComponent<P extends object>(load: () => Promise<ComponentType<P>>, fallback: ReactNode | ((props: P) => ReactNode) = null): ComponentType<P> {
  const Lazy = lazy(() => load().then((C) => ({ default: C }))) as unknown as ComponentType<P>
  return function LazyComponent(props: P) {
    return (
      <Suspense fallback={typeof fallback === 'function' ? fallback(props) : fallback}>
        <Lazy {...props} />
      </Suspense>
    )
  }
}

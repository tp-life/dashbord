import { Suspense, useState, type ReactNode } from 'react'

/**
 * Mounts a code-split dialog on first open and keeps it mounted afterwards, like the always-mounted
 * dialogs it replaces (they render nothing while closed). `when` is the dialog's open condition; the
 * chunk is only downloaded the first time it becomes true.
 */
export function LazyMount({ when, children }: { when: boolean; children: ReactNode }) {
  const [opened, setOpened] = useState(when)
  if (when && !opened) setOpened(true)
  return opened || when ? <Suspense fallback={null}>{children}</Suspense> : null
}

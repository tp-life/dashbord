import { useEffect, useRef, useState } from 'react'
import { startOfDay } from './dates'

/** Local midnight of the current day; updates when the day changes or the page becomes visible again. */
export function useToday(): Date {
  const [today, setToday] = useState(() => startOfDay(new Date()))
  useEffect(() => {
    const check = () =>
      setToday((cur) => {
        const d = startOfDay(new Date())
        return d.getTime() === cur.getTime() ? cur : d
      })
    const t = setInterval(check, 30000)
    document.addEventListener('visibilitychange', check)
    window.addEventListener('focus', check)
    return () => {
      clearInterval(t)
      document.removeEventListener('visibilitychange', check)
      window.removeEventListener('focus', check)
    }
  }, [])
  return today
}

/** Calls fn(previous, next) when the day changes while the component is mounted. */
export function useDayChange(today: Date, fn: (prev: Date, next: Date) => void) {
  const prev = useRef(today)
  const cb = useRef(fn)
  cb.current = fn
  useEffect(() => {
    if (prev.current.getTime() === today.getTime()) return
    const was = prev.current
    prev.current = today
    cb.current(was, today)
  }, [today])
}

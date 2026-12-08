import { useEffect, useState } from 'react'

const seconds = () => Math.floor(Date.now() / 1000)

// useNow is the clock in unix seconds, refreshed every interval ms.
export function useNow(interval = 15000): number {
  const [now, setNow] = useState(seconds)
  useEffect(() => {
    const t = setInterval(() => setNow(seconds()), interval)
    return () => clearInterval(t)
  }, [interval])
  return now
}

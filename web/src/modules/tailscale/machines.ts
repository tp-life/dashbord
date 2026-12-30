/** Tailscale 只消费机器候选、导航和终端意图，不保存机器档案或解析任何凭据。 */
import { createContext, useContext, useEffect, useState } from 'react'

type Machine = { id: string; name: string; host: string }
interface Machines {
  version: 1
  list(): Promise<Machine[]>
  open(request: { kind: 'show'; query: string; hostId?: string } | {
    kind: 'create'; input: { name: string; host: string; username: string; jump_host_id: string }
  }): void
  terminal(id: string, signal: AbortSignal): Promise<void>
}
export const NetworkMachinesV1 = createContext<Machines | null>(null)

/** 接收 active（boolean，是否需要候选），返回当前提供者可见的机器。读取失败、撤权或停用时返回空列表。 */
export function useMachineChoices(active: boolean) {
  const source = useContext(NetworkMachinesV1)
  const [snapshot, setSnapshot] = useState<{ source: Machines; rows: Machine[] } | null>(null)
  useEffect(() => {
    setSnapshot(null)
    if (!active || !source) return
    // 丢弃上一个提供者的响应，防止停用后旧结果重新出现在下拉列表中。
    let closed = false
    void source.list().then((rows) => {
      if (!closed) setSnapshot({ source, rows })
    }).catch(() => {
      if (!closed) setSnapshot(null)
    })
    return () => { closed = true }
  }, [source, active])
  return active && snapshot && snapshot.source === source ? snapshot.rows : []
}

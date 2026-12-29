/** 远程访问只接收候选项的公开元数据，主机和密钥的解析始终由后端在拨号时完成。 */
import { createContext, useContext, useEffect, useState } from 'react'

/** 宿主适配的候选项消息，不包含口令、私钥或本机文件名。 */
interface CredentialChoices {
  hosts: { id: string; name: string; host: string; username: string }[]
  sshKeys: { id: string; name: string; fingerprint?: string }[]
}

const empty: CredentialChoices = { hosts: [], sshKeys: [] }
export const CredentialChoicesV1 = createContext<null | (() => Promise<CredentialChoices>)>(null)

/** open 表示弹窗可见。返回候选元数据，失效、未提供或请求失败时返回空列表，保留手工登录能力。 */
export function useCredentialChoices(open: boolean) {
  const read = useContext(CredentialChoicesV1)
  const [choices, setChoices] = useState<CredentialChoices | null>(null)
  useEffect(() => {
    let disposed = false
    setChoices(null)
    if (!open || !read) return
    void read()
      .catch(() => empty)
      .then((value) => {
        if (!disposed) setChoices(value)
      })
    return () => {
      disposed = true
    }
  }, [open, read])
  return read && open ? choices : empty
}

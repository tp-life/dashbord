import { useState } from 'react'
import { useShell } from '../../shell/context'
import { Dialog, Field } from '../../ui/forms'
import { Notice } from '../../ui/kit'
import { codelabApi, type CodelabRepo } from './api'

/** Switches the version and the focus directory. Directories of the user's own projects keep their version. */
export function VersionDialog({ repo, switchable, onClose, onDone }: { repo: CodelabRepo; switchable: boolean; onClose: () => void; onDone: () => void }) {
  const { notify } = useShell()
  const [ref, setRef] = useState(repo.ref)
  const [subdir, setSubdir] = useState(repo.subdir)
  const [busy, setBusy] = useState(false)
  const refChanged = switchable && ref.trim() !== '' && ref.trim() !== repo.ref

  const save = async () => {
    setBusy(true)
    try {
      await codelabApi.checkoutRepo(repo.id, refChanged ? ref.trim() : '', subdir.trim())
      notify(refChanged ? `已切换到 ${ref.trim()}` : '已更新阅读范围')
      onDone()
      onClose()
    } catch (e: unknown) {
      notify(e instanceof Error ? e.message : '切换失败', true)
      onDone() // the version may have changed even when the directory was rejected
    } finally {
      setBusy(false)
    }
  }

  return (
    <Dialog
      title="版本与阅读范围"
      description={`当前 ${repo.ref || 'HEAD'} · ${repo.commit || '未知提交'}`}
      onClose={onClose}
      footer={
        <>
          <button type="button" onClick={onClose} className="ui-btn">
            取消
          </button>
          <button type="button" disabled={busy || (!refChanged && subdir.trim() === repo.subdir)} onClick={() => void save()} className="ui-btn ui-btn-primary">
            {busy ? '切换中…' : '应用'}
          </button>
        </>
      }
    >
      <div className="space-y-4">
        {switchable ? (
          <Field label="分支、标签或提交" hint="切换后会重新分析。已读标记按版本分别记录，笔记会保留并标注旧版本。">
            <input value={ref} onChange={(e) => setRef(e.target.value)} className="ui-input font-mono" />
          </Field>
        ) : (
          <Notice tone="info">这是你自己的项目目录，版本请在项目里用 Git 切换。</Notice>
        )}
        <Field label="只分析这个子目录" hint="留空表示整个仓库">
          <input value={subdir} onChange={(e) => setSubdir(e.target.value)} placeholder="例如 internal/transport" className="ui-input font-mono" />
        </Field>
      </div>
    </Dialog>
  )
}

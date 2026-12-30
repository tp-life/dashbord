/** 运行配置的设备输入。仅在用户打开弹窗时读取来源，切换目录或关闭时销毁未提交的临时值。 */
import { useEffect, useState } from 'react'
import { Dialog, Notice } from './runtime'
import { scriptsApi, type ProfileInputsView, type ProfilePreview, type ProfileRuntime, type ProfileVariable } from './api'

/** 弹窗只把已选范围交回预检。上层持有到单次确认结束，项目切换时整体卸载。 */
interface Props {
  project: string
  id: string
  version: string
  initialRoot?: string
  busy: boolean
  issue: string
  close: () => void
  preview: (options: ProfileRuntime) => void
}

/** 接收 row（变量来源）并返回不含原值的说明。明确区分无值、空字符串与有内容的遮蔽值，无异常。 */
function Source({ row }: { row: ProfileVariable }) {
  return <span className="break-all text-xs text-muted">
    {row.source}{row.present && (row.empty ? ' · 空字符串' : ' · 已遮蔽')}
    {!!row.overridden?.length && ' · 覆盖 ' + row.overridden.join('、')}
  </span>
}

/** 接收 data（服务端执行预览），返回单次执行与工作流共用的实际工作树、端口和变量来源，无异常。 */
export function ProfileScope({ data }: { data: ProfilePreview }) {
  return <>
    {!!data.differences?.length && <strong className="text-tone-warn">请重新核对 · {data.differences.join('、')}</strong>}
    <span>程序 {data.executable}</span>
    <span>项目 {data.root}</span>
    {data.head && <span>{data.branch || '分离头指针'} · {data.head}</span>}
    <span>工作目录 {data.dir}</span>
    {!!data.port && <span>生效端口 {data.port}</span>}
    {data.variables?.map((row) => <span key={row.key}>{row.key} · <Source row={row} /></span>)}
  </>
}

/** 单次只修改一个持久层。删除与显式空值分开操作，输入内容不会因切换保存位置自动转移。 */
type Edit = { layer: 'tree' | 'device'; key: string; value: string; remove: boolean; empty: boolean }

/** 接收 Props 中的配置身份、状态和回调，返回输入弹窗。请求失败保留可编辑内容，拒绝自动重发或自动执行。 */
export function ProfileInputs({ project, id, version, initialRoot, busy, issue, close, preview }: Props) {
  const [root, setRoot] = useState(initialRoot ?? '')
  const [data, setData] = useState<ProfileInputsView>()
  const [temporary, setTemporary] = useState<Record<string, string>>({})
  const [edit, setEdit] = useState<Edit>()
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState('')
  const locked = saving || busy

  // 慢请求只允许写回发起它的工作树。重新选择后旧结果即使晚到也不能变更新目录的审批基线。
  useEffect(() => {
    let current = true
    setData(undefined)
    setError('')
    setTemporary({})
    scriptsApi.profileInputs(project, id, version, root).then((result) => {
      if (current) setData(result)
    }).catch((cause) => {
      if (current) setError(cause instanceof Error ? cause.message : '无法读取本机输入')
    })
    return () => { current = false }
  }, [project, id, version, root])

  /** 按 key（目标变量）和 value（本次值，缺省为撤销）替换草稿，无返回值。使用自有属性区分空串和继承。 */
  function change(key: string, value?: string) {
    const next = { ...temporary }
    if (value === undefined) delete next[key]
    else Object.defineProperty(next, key, { value, enumerable: true, configurable: true, writable: true })
    setTemporary(next)
  }

  /** 接收 layer（目标层）、key（变量名）与 remove（是否撤销），仅打开编辑确认，无返回值和写入。 */
  function begin(layer: Edit['layer'], key: string, remove = false) {
    setEdit({ layer, key, value: '', remove, empty: false })
    setError('')
  }

  /** 无参数，明确提交一个覆盖或撤销，返回异步完成状态。版本冲突时不自动合并密钥，需重新打开窗口核对。 */
  async function save() {
    if (!edit || !data || locked) return
    setSaving(true)
    setError('')
    try {
      const value = edit.remove ? null : edit.empty ? '' : edit.value
      const updated = await scriptsApi.profileInputs(project, id, version, data.location.tree.path, data.base, {
        [edit.layer]: { [edit.key]: value },
      })
      setData(updated)
      setEdit(undefined)
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : '本机输入保存失败')
    } finally {
      setSaving(false)
    }
  }

  const incomplete = data?.variables.some((row) => !row.present && !Object.prototype.hasOwnProperty.call(temporary, row.key))
  return <Dialog title="工作树与本机输入" wide="xl" onClose={() => { if (!locked) close() }}
    description="设备默认可被工作树覆盖，均使用本机密钥保存。本次输入优先级最高，切换目录或关闭时清除。"
    footer={<>
      <button type="button" className="ui-btn" disabled={locked} onClick={close}>取消</button>
      <button type="button" className="ui-btn ui-btn-primary" disabled={locked || !!edit || !data || incomplete}
        onClick={() => data && preview({ root: data.location.tree.path, base: data.base, temporary })}>核对执行范围</button>
    </>}>
    <div className="grid gap-3 text-[13px]">
      {(error || issue) && <Notice tone="error">{error || issue}</Notice>}
      {!data && !error && <span>正在读取本机输入…</span>}
      {data && <>
        <label>执行目录
          <select className="ui-input w-full" disabled={locked || !!edit} value={data.location.tree.path}
            onChange={(e) => { setData(undefined); setRoot(e.target.value) }}>
            {data.location.choices.map((tree) => <option key={tree.path} value={tree.path}>{tree.branch || tree.head.slice(0, 10)} · {tree.path}</option>)}
          </select>
        </label>
        {edit ? <div className="grid gap-2 break-all">
          <strong>{edit.remove ? '撤销覆盖并恢复继承' : '设置本机覆盖'} · {edit.layer === 'tree' ? '工作树' : '设备'} · {edit.key}</strong>
          {!edit.remove && <>
            <input type="password" className="ui-input" disabled={locked || edit.empty} autoComplete="new-password" aria-label="本机覆盖值"
              value={edit.value} onChange={(e) => setEdit({ ...edit, value: e.target.value })} />
            <label><input type="checkbox" checked={edit.empty} disabled={locked}
              onChange={(e) => setEdit({ ...edit, value: '', empty: e.target.checked })} /> 显式设置为空字符串</label>
          </>}
          <div className="flex gap-2">
            <button type="button" className="ui-btn" disabled={locked} onClick={() => setEdit(undefined)}>返回</button>
            <button type="button" className="ui-btn ui-btn-primary" disabled={locked || (!edit.remove && !edit.empty && !edit.value)}
              onClick={() => void save()}>{edit.remove ? '确认撤销' : '加密保存'}</button>
          </div>
        </div> : <>
          {data.variables.map((row) => {
            const active = Object.prototype.hasOwnProperty.call(temporary, row.key)
            return <div key={row.key} className="grid gap-2 border-t border-hairline-soft pt-2">
              <span><strong>{row.key}</strong> · <Source row={row} /></span>
              {!row.fixed && <div className="flex flex-wrap gap-2">
                {(['device', 'tree'] as const).map((layer) => <div key={layer} className="flex gap-1">
                  <button type="button" className="ui-btn" disabled={locked} onClick={() => begin(layer, row.key)}>
                    {row[layer] ? '修改' : '设置'}{layer === 'tree' ? '树覆盖' : '设备默认'}
                  </button>
                  {row[layer] && <button type="button" className="ui-btn" disabled={locked} onClick={() => begin(layer, row.key, true)}>撤销</button>}
                </div>)}
                <button type="button" className="ui-btn" disabled={locked} onClick={() => change(row.key, active ? undefined : '')}>{active ? '撤销本次输入' : '本次输入'}</button>
              </div>}
              {active && <label>本次输入{temporary[row.key] === '' && ' · 将传入空字符串'}
                <input className="ui-input w-full" type="password" disabled={locked} autoComplete="new-password" value={temporary[row.key]}
                  onChange={(e) => change(row.key, e.target.value)} />
              </label>}
            </div>
          })}
          {(['device', 'tree'] as const).map((layer) => data.unused[layer]?.map((key) =>
            <button type="button" key={layer + key} className="ui-btn" disabled={locked} onClick={() => begin(layer, key, true)}>
              移除已停用的{layer === 'device' ? '设备' : '工作树'}覆盖 · {key}
            </button>))}
          {incomplete && <span className="text-tone-warn">请补齐未设置的变量。</span>}
        </>}
      </>}
    </div>
  </Dialog>
}

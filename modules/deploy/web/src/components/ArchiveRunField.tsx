/** 单项目选包时可主动选择一次 CI 运行核对。输入不参与偏好、自动触发和其他归档的预览。 */
type Props = { value: string; change: (value: string) => void; disabled: boolean; commit?: string }

/** 接收 value（运行号字符串）、change（输入回调）、disabled（是否锁定）和 commit（所选归档提交），返回核对控件。
 * 不在输入阶段联网，不从 URL 推断仓库。使用文本保留长编号，非法值在本地提示，服务端独立拒绝。 */
export function ArchiveRunField({ value, change, disabled, commit }: Props) {
  const available = !!commit && /^(?:[0-9a-f]{40}|[0-9a-f]{64})$/.test(commit) && !/^0+$/.test(commit)
  const invalid = !!value && !/^[1-9][0-9]{0,18}$/.test(value)
  return (
    <label className="mt-3 block min-w-0 space-y-1 text-xs">
      <span className="font-medium text-ink">核对 CI 运行（可选）</span>
      <input className="ui-input min-h-11 w-full font-mono" autoComplete="off" inputMode="numeric"
        value={value} aria-invalid={invalid} disabled={disabled || !available}
        placeholder="GitHub 运行 ID 或 GitLab 管线 ID" onChange={event => change(event.target.value.trim())} />
      <span className={invalid ? 'block text-tone-warn' : 'block leading-relaxed text-muted'}>
        {!available ? '本归档缺少完整提交，无法核对 CI。' : invalid ? '请填写平台地址中的正整数 ID。' :
          '填写后，预览和确认都会用项目账号查询平台。指定运行须成功且提交与归档一致，留空则自行核对。'}
      </span>
    </label>
  )
}

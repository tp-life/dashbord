import { useEffect, useMemo, useState } from 'react'
import { ArrowRight, Loader2, Settings } from 'lucide-react'
import { moduleSettingsTab, useShell } from '../../shell/context'
import { isDesktop } from '../../shell/desktop'
import { ModuleFooterSettings } from '../../shell/Layout'
import { useLive } from '../../shell/live'
import { Switch } from '../../ui/forms'
import { refreshHolidays, useHolidays } from './holidays'
import { allDayRemindTime, saveScheduleSettings, useScheduleSettings } from './settings'
import { disablePush, enablePush, pushStatus, pushSupport, testPush, type PushStatus } from '../../mobile/push'

function permissionNow(): NotificationPermission | 'unsupported' {
  try {
    return 'Notification' in window ? Notification.permission : 'unsupported'
  } catch {
    return 'unsupported'
  }
}

const PERM_TEXT: Record<NotificationPermission | 'unsupported', string> = {
  granted: '已允许',
  default: '未授权',
  denied: '已被拒绝（请在浏览器网站设置中允许）',
  unsupported: '当前浏览器不支持',
}

/** Preferences synced between devices: when all-day items remind, and what calendar days show. */
export function CalendarSettings() {
  const { notify } = useShell()
  const cfg = useScheduleSettings()
  const holidays = useHolidays()
  const [refreshing, setRefreshing] = useState(false)
  const refresh = async () => {
    setRefreshing(true)
    try {
      await refreshHolidays()
      notify('节假日安排已是最新')
    } catch (e: any) {
      notify('更新节假日安排失败：' + e.message, true)
    } finally {
      setRefreshing(false)
    }
  }
  const save = async (patch: Parameters<typeof saveScheduleSettings>[0]) => {
    try {
      await saveScheduleSettings(patch)
    } catch (e: any) {
      notify('保存失败：' + e.message, true)
    }
  }
  const at = allDayRemindTime()
  return (
    <div className="space-y-3">
      <Row title="全天事项的提醒时刻" desc="全天日程、待办、项目任务与里程碑在当天（或提前 N 天）的这个时刻提醒。">
        <input
          key={at}
          type="time"
          defaultValue={at}
          aria-label="全天事项的提醒时刻"
          onBlur={(e) => {
            const [h, m] = e.target.value.split(':').map(Number)
            if (e.target.value && e.target.value !== at) void save({ all_day_remind_minute: h * 60 + m })
          }}
          className="ui-input w-[116px]"
        />
      </Row>
      <Row title="显示农历" desc="在日历的日期旁显示农历与传统节日。">
        <Switch checked={cfg.show_lunar} onChange={(v) => void save({ show_lunar: v })} label="显示农历" />
      </Row>
      <Row
        title="显示节假日与调休"
        desc={`在日期旁标注「休」「班」，每周自动检查一次放假安排（数据来自公开数据集 holiday-cn，只请求年份文件）。${
          holidays?.years.length ? `已有 ${holidays.years[0]}–${holidays.years[holidays.years.length - 1]} 年。` : ''
        }`}
      >
        <div className="flex items-center gap-2">
          <button type="button" className="ui-btn ui-btn-sm" disabled={refreshing} onClick={() => void refresh()}>
            {refreshing && <Loader2 className="h-3.5 w-3.5 animate-spin" />} 立即更新
          </button>
          <Switch checked={cfg.show_holidays} onChange={(v) => void save({ show_holidays: v })} label="显示节假日与调休" />
        </div>
      </Row>
    </div>
  )
}

/**
 * Where reminders go when they fire: the notification center (always), this page's browser
 * notifications, Web Push to this browser, or the desktop app's system notifications. Permissions
 * and push subscriptions are per device, nothing here is synced. Shown in 设置 › 日程.
 */
export function ReminderSettings() {
  const { notify, openPanelSettings } = useShell()
  const { setCenterOpen } = useLive()
  const desktop = isDesktop()
  const [perm, setPerm] = useState(permissionNow)
  const support = useMemo(pushSupport, [])
  const [push, setPush] = useState<PushStatus | null>(null)
  const [busy, setBusy] = useState(false)

  useEffect(() => {
    if (!support.ok) return
    pushStatus().then(setPush, () => setPush({ enabled: false, permission: Notification.permission }))
  }, [support.ok])

  const askPermission = async () => {
    try {
      setPerm(await Notification.requestPermission())
    } catch (e: any) {
      notify(e?.message || '无法请求通知权限', true)
    }
  }

  const runPush = async (fn: () => Promise<void>, ok: string) => {
    setBusy(true)
    try {
      await fn()
      notify(ok)
      setPush(await pushStatus())
      setPerm(permissionNow())
    } catch (e: any) {
      notify(e.message || '操作失败', true)
    } finally {
      setBusy(false)
    }
  }

  return (
    <div className="space-y-3">
      <Row title="通知中心" desc="所有日程与待办提醒到点都会写入通知中心，各设备共享。">
        <button
          type="button"
          className="ui-btn ui-btn-sm"
          onClick={() => setCenterOpen(true)}
        >
          打开 <ArrowRight className="h-3.5 w-3.5" />
        </button>
      </Row>

      {desktop ? (
        <Row title="系统通知" desc="桌面应用通过系统通知弹出提醒，可在桌面端设置中调整。">
          <button
            type="button"
            className="ui-btn ui-btn-sm"
            onClick={() => openPanelSettings('desktop')}
          >
            桌面端设置
          </button>
        </Row>
      ) : (
        <Row title="浏览器弹窗通知" desc={`页面打开时到点弹出系统通知 · ${PERM_TEXT[perm]}`}>
          {perm === 'default' && (
            <button type="button" className="ui-btn ui-btn-sm ui-btn-primary" onClick={() => void askPermission()}>
              允许
            </button>
          )}
        </Row>
      )}

      {!desktop && (
        <Row
          title="后台推送"
          desc={
            !support.ok
              ? support.reason
              : push?.lastError
                ? `上次推送失败：${push.lastError}`
                : push?.enabled
                  ? '已开启：页面关闭时也会收到提醒'
                  : '开启后，页面关闭时也能在这台设备上收到提醒'
          }
        >
          {support.ok &&
            (busy || !push ? (
              <Loader2 className="h-4 w-4 animate-spin text-muted" />
            ) : push.enabled ? (
              <div className="flex gap-1">
                <button type="button" className="ui-btn ui-btn-sm" onClick={() => void runPush(testPush, '已发送测试通知')}>
                  测试
                </button>
                <button type="button" className="ui-btn ui-btn-sm ui-btn-ghost" onClick={() => void runPush(disablePush, '已关闭提醒推送')}>
                  关闭
                </button>
              </div>
            ) : (
              <button
                type="button"
                className="ui-btn ui-btn-sm ui-btn-primary"
                disabled={push.permission === 'denied'}
                onClick={() => void runPush(enablePush, '已开启提醒推送')}
              >
                开启
              </button>
            ))}
        </Row>
      )}
      <div className="text-[11px] text-muted-soft">通知权限与推送订阅按设备单独设置，不参与多端同步。</div>
    </div>
  )
}


/**
 * 日程 sidebar footer: a shortcut to the notification center and to 设置 › 日程, where reminder
 * delivery and the daily planner are configured.
 */
export function ScheduleFooterSettings() {
  const { openPanelSettings } = useShell()
  const { setCenterOpen } = useLive()
  return (
    <ModuleFooterSettings label="到点提醒写入通知中心" title="提醒方式">
      {(close) => (
        <div className="space-y-3">
          <div className="text-[12px] text-muted">日程与待办提醒到点都会写入通知中心，各设备共享；本机的弹窗通知与后台推送在日程设置中开启。</div>
          <div className="flex flex-wrap gap-2">
            <button
              type="button"
              className="ui-btn ui-btn-sm"
              onClick={() => {
                close()
                setCenterOpen(true)
              }}
            >
              通知中心 <ArrowRight className="h-3.5 w-3.5" />
            </button>
            <button
              type="button"
              className="ui-btn ui-btn-sm"
              onClick={() => {
                close()
                openPanelSettings(moduleSettingsTab('schedule'))
              }}
            >
              <Settings className="h-3.5 w-3.5" /> 提醒与规划设置
            </button>
          </div>
        </div>
      )}
    </ModuleFooterSettings>
  )
}

function Row({ title, desc, children }: { title: string; desc: string; children?: React.ReactNode }) {
  return (
    <div className="flex items-start justify-between gap-3">
      <div className="min-w-0">
        <div className="text-[12.5px] font-medium text-ink">{title}</div>
        <div className="text-[11.5px] text-muted">{desc}</div>
      </div>
      {children && <div className="shrink-0">{children}</div>}
    </div>
  )
}

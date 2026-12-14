import { ArrowRight, Settings } from 'lucide-react'
import { moduleSettingsTab, useShell } from '../../shell/context'
import { ModuleFooterSettings } from '../../shell/Layout'
import { Card, Segmented } from '../../ui/kit'
import { Switch } from '../../ui/forms'
import { useMarketSettings, type TickerSettings } from './api'

/**
 * 设置中心 › 行情: colours, the bottom ticker and calendar dates. These sync with the 行情 module;
 * the same toggles also sit in each board's 行情设置 menu.
 */
export function MarketSettingsPane() {
  const { notify, connectors } = useShell()
  const [settings, saveSettings] = useMarketSettings()
  const proxyd = connectors.find((c) => c.id === 'proxyd')
  const save = (next: typeof settings) => saveSettings(next).catch((e) => notify('保存失败：' + e.message, true))
  const saveTicker = (p: Partial<TickerSettings>) => save({ ...settings, ticker: { ...settings.ticker, ...p } })
  return (
    <Card title="显示与日程">
      <div className="space-y-3">
        <div className="flex items-center justify-between gap-3">
          <span className="text-[12.5px] font-medium text-ink">涨跌颜色</span>
          <Segmented
            value={settings.up_color}
            onChange={(v) => void save({ ...settings, up_color: v })}
            options={[
              { value: 'red', label: '红涨绿跌' },
              { value: 'green', label: '绿涨红跌' },
            ]}
          />
        </div>
        <ToggleRow label="底部滚动行情" checked={!settings.ticker.hidden} onChange={(v) => void saveTicker({ hidden: !v })} />
        <ToggleRow
          label="在行情页也显示滚动行情"
          checked={settings.ticker.show_on_market}
          disabled={settings.ticker.hidden}
          onChange={(v) => void saveTicker({ show_on_market: v })}
        />
        <div className="flex items-center justify-between gap-3">
          <span className="text-[12.5px] font-medium text-ink">滚动速度</span>
          <Segmented
            value={settings.ticker.speed}
            onChange={(v) => void saveTicker({ speed: v })}
            options={[
              { value: 'slow', label: '慢' },
              { value: 'normal', label: '中' },
              { value: 'fast', label: '快' },
            ]}
          />
        </div>
        <ToggleRow label="财报与分红日期进日程" checked={!settings.calendar_off} onChange={(v) => void save({ ...settings, calendar_off: !v })} />

        <div className="space-y-1 border-t border-hairline-soft pt-2.5 text-[11.5px] text-muted">
          <div>A 股 / 港股 / 美股：腾讯行情直连，交易时段每 3 秒刷新。</div>
          <div>
            加密货币：币安、OKX
            {proxyd ? (proxyd.enabled ? '，经 proxyd 代理访问。' : '；proxyd 未启用，当前直连。') : '；未接入 proxyd，当前直连。'}
          </div>
        </div>
      </div>
    </Card>
  )
}

/** 行情 sidebar footer: data sources at a glance, with shortcuts to alerts, proxyd and 设置 › 行情. */
export function MarketFooterSettings({ onOpenAlerts }: { onOpenAlerts: () => void }) {
  const { connectors, setModule, openPanelSettings } = useShell()
  const proxyd = connectors.find((c) => c.id === 'proxyd')
  return (
    <ModuleFooterSettings label="股指直连腾讯 · 币安 / OKX 在 proxyd 可用时经其代理" title="行情">
      {(close) => (
        <div className="space-y-3">
          <div className="space-y-1 text-[11.5px] text-muted">
            <div>A 股 / 港股 / 美股：腾讯行情直连，交易时段每 3 秒刷新。</div>
            <div>
              加密货币：币安、OKX
              {proxyd ? (proxyd.enabled ? '，经 proxyd 代理访问。' : '；proxyd 未启用，当前直连。') : '；未接入 proxyd，当前直连。'}
            </div>
          </div>
          <div className="flex flex-wrap gap-2">
            <button
              type="button"
              className="ui-btn ui-btn-sm"
              onClick={() => {
                close()
                onOpenAlerts()
              }}
            >
              价格提醒 <ArrowRight className="h-3.5 w-3.5" />
            </button>
            <button
              type="button"
              className="ui-btn ui-btn-sm"
              onClick={() => {
                close()
                openPanelSettings(moduleSettingsTab('market'))
              }}
            >
              <Settings className="h-3.5 w-3.5" /> 行情设置
            </button>
            {proxyd?.enabled && (
              <button
                type="button"
                className="ui-btn ui-btn-sm"
                onClick={() => {
                  close()
                  setModule('proxyd')
                }}
              >
                proxyd <ArrowRight className="h-3.5 w-3.5" />
              </button>
            )}
          </div>
        </div>
      )}
    </ModuleFooterSettings>
  )
}

function ToggleRow({ label, checked, disabled, onChange }: { label: string; checked: boolean; disabled?: boolean; onChange: (v: boolean) => void }) {
  return (
    <div className="flex items-center justify-between gap-3">
      <span className={`text-[12.5px] font-medium ${disabled ? 'text-muted' : 'text-ink'}`}>{label}</span>
      <Switch label={label} checked={checked} disabled={disabled} onChange={onChange} />
    </div>
  )
}

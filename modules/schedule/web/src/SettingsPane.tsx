import { Card } from '@workbench/ui'
import { CalendarSettings, ReminderSettings } from './FooterSettings'
import { PlannerSettingsForm } from './PlannerSettingsModal'

/** 设置中心 › 日程: reminder delivery on this device, and the daily planner / AI memory. */
export function ScheduleSettingsPane() {
  return (
    <div className="space-y-4">
      <Card title="日历与提醒" description="随「全局偏好」同步到其他设备。">
        <CalendarSettings />
      </Card>
      <Card title="提醒方式">
        <ReminderSettings />
      </Card>
      <Card title="每日规划与 AI 记忆" description="数据源与作息随「全局偏好」同步；本机自动生成开关仅本机。">
        <PlannerSettingsForm />
      </Card>
    </div>
  )
}

/** Local-time date helpers (weeks start on Monday): shared via @workbench/ui/datetime. */
export {
  WEEKDAY,
  addDays,
  addMinutes,
  fmtDay,
  fmtDuration,
  fmtTime,
  fromInputs,
  isPastDay,
  minutesBetween,
  sameDay,
  startOfDay,
  startOfMonth,
  startOfWeek,
  toDateInput,
  toTimeInput,
} from '@workbench/ui/datetime'

export const PAST_DAY_MSG = '不能添加过去日期的日程，开始日期最早为今天'

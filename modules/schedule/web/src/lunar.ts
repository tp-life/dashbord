/**
 * Lunar calendar of the years 2000–2069, from the conversion tables of the Hong Kong Observatory.
 * Not computed with Intl: its approximation is a day off when a new moon falls close to midnight,
 * e.g. it puts the Spring Festival of 2027 on February 7 instead of 6.
 *
 * One hex number per lunar year: bit n set = the n-th month has 30 days; bits 13+ = the month
 * followed by a leap month (0 = none).
 */
const YEARS =
  '693,952b,52b,a5b,555a,56a,fb55,ba4,b49,ba93,a95,52d,8aad,ab5,135aa,5d2,da5,dd4a,d4a,c95,952e,556,ab5,55b2,6d2,cea5,725,64b,ac97,cab,55a,6ad6,b69,17752,b52,b25,da4b,a4b,4ab,a55b,5ad,b6a,5b52,d92,fd25,d25,a55,b4ad,4b6,5b5,6daa,ec9,11e92,e92,d26,ca56,a57,556,86d5,755,749,6e93,693,f52b,52b,a5b,b55a,56a,b65,974a'
    .split(',')
    .map((h) => parseInt(h, 16))
/** The first day of the first lunar year, as days since 1970. */
const FIRST = Date.UTC(2000, 1, 5) / 86400000

const MONTHS = ['正', '二', '三', '四', '五', '六', '七', '八', '九', '十', '冬', '腊']
const DIGITS = ['十', '一', '二', '三', '四', '五', '六', '七', '八', '九']
const LUNAR_FESTIVALS: Record<string, string> = {
  '1-1': '春节',
  '1-15': '元宵节',
  '5-5': '端午节',
  '7-7': '七夕',
  '8-15': '中秋节',
  '9-9': '重阳节',
  '12-8': '腊八节',
}
const SOLAR_FESTIVALS: Record<string, string> = { '1-1': '元旦', '5-1': '劳动节', '10-1': '国庆节' }

export interface LunarDate {
  month: number
  day: number
  leap: boolean
}

/** Lunar date of a local date; null outside the table. */
export function lunarOf(d: Date): LunarDate | null {
  let n = Date.UTC(d.getFullYear(), d.getMonth(), d.getDate()) / 86400000 - FIRST
  if (n < 0) return null
  for (const y of YEARS) {
    const leapAfter = y >> 13
    const months = leapAfter ? 13 : 12
    for (let i = 0; i < months; i++) {
      const len = (y >> i) & 1 ? 30 : 29
      if (n < len) {
        const leap = leapAfter > 0 && i === leapAfter
        return { month: leapAfter && i >= leapAfter ? i : i + 1, day: n + 1, leap }
      }
      n -= len
    }
  }
  return null
}

function dayName(n: number): string {
  if (n === 20 || n === 30) return DIGITS[n / 10] + '十'
  return (n <= 10 ? '初' : n < 20 ? '十' : '廿') + DIGITS[n % 10]
}

/** Qingming falls on April 4 or 5 (formula valid for 2000–2099). */
function isQingming(d: Date): boolean {
  const y = d.getFullYear() % 100
  return d.getMonth() === 3 && d.getDate() === Math.floor(y * 0.2422 + 4.81) - Math.floor(y / 4)
}

/** What a calendar cell shows below the date: a festival, the month on its first day, or the day. */
export function lunarLabel(d: Date): { text: string; festival: boolean } | null {
  const l = lunarOf(d)
  if (!l) return null
  const next = lunarOf(new Date(d.getFullYear(), d.getMonth(), d.getDate() + 1))
  const festival =
    (next?.month === 1 && next.day === 1 && '除夕') ||
    (!l.leap && LUNAR_FESTIVALS[`${l.month}-${l.day}`]) ||
    SOLAR_FESTIVALS[`${d.getMonth() + 1}-${d.getDate()}`] ||
    (isQingming(d) && '清明节')
  if (festival) return { text: festival, festival: true }
  return { text: l.day === 1 ? `${l.leap ? '闰' : ''}${MONTHS[l.month - 1]}月` : dayName(l.day), festival: false }
}

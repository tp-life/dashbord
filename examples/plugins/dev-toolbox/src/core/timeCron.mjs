/** Auto-detects Unix timestamp precision (s / ms / ns) and converts to Date + multi-timezone strings. */
export function parseTimestampAuto(raw) {
  const s = String(raw || '').trim();
  if (/^-?\d+$/.test(s)) {
    const n = Number(s);
    const abs = Math.abs(n);
    let unit = 's';
    let ms = n * 1000;
    if (abs >= 1e17) {
      unit = 'ns';
      ms = Math.floor(n / 1e6);
    } else if (abs >= 1e14) {
      unit = 'us';
      ms = Math.floor(n / 1e3);
    } else if (abs >= 1e11) {
      unit = 'ms';
      ms = n;
    }
    return { unit, ms, date: new Date(ms) };
  }
  const parsed = Date.parse(s);
  if (Number.isNaN(parsed)) throw new Error('无法识别的时间戳或日期字符串');
  return { unit: 'iso', ms: parsed, date: new Date(parsed) };
}

export function formatGoLayout(date, layout = '2006-01-02 15:04:05') {
  const pad = (n, l = 2) => String(n).padStart(l, '0');
  const map = {
    '2006': String(date.getFullYear()),
    '06': String(date.getFullYear()).slice(-2),
    '01': pad(date.getMonth() + 1),
    '02': pad(date.getDate()),
    '15': pad(date.getHours()),
    '04': pad(date.getMinutes()),
    '05': pad(date.getSeconds()),
  };
  return layout.replace(/2006|06|01|02|15|04|05/g, (tok) => map[tok]);
}

export function formatInTimezones(date, zones = ['Asia/Shanghai', 'UTC', 'America/New_York']) {
  return zones.map((tz) => {
    try {
      const str = new Intl.DateTimeFormat('zh-CN', {
        timeZone: tz,
        year: 'numeric',
        month: '2-digit',
        day: '2-digit',
        hour: '2-digit',
        minute: '2-digit',
        second: '2-digit',
        hour12: false,
      }).format(date);
      return { tz, value: str };
    } catch {
      return { tz, value: '无效时区' };
    }
  });
}

// ---------------------------------------------------------------- 5/6-field Cron Parser & Next 5 Runs

function parseCronField(expr, min, max) {
  const set = new Set();
  for (const part of expr.split(',')) {
    const [rangePart, stepPart] = part.split('/');
    const step = stepPart ? Number(stepPart) : 1;
    if (!Number.isInteger(step) || step <= 0) throw new Error(`无效步长: ${part}`);
    let lo = min;
    let hi = max;
    if (rangePart !== '*' && rangePart !== '?') {
      if (rangePart.includes('-')) {
        const [a, b] = rangePart.split('-').map(Number);
        lo = a;
        hi = b;
      } else {
        lo = Number(rangePart);
        hi = stepPart ? max : lo;
      }
    }
    if (Number.isNaN(lo) || Number.isNaN(hi) || lo < min || hi > max || lo > hi) {
      throw new Error(`超出范围: ${part}`);
    }
    for (let v = lo; v <= hi; v += step) set.add(v);
  }
  return set;
}

/**
 * Parses 5-field standard cron or 6-field robfig/cron (with seconds).
 * Returns Chinese description and next N execution Dates.
 */
export function explainCron(expr, fromDate = new Date(), count = 5) {
  const fields = String(expr || '').trim().split(/\s+/).filter(Boolean);
  if (fields.length !== 5 && fields.length !== 6) {
    throw new Error('Cron 表达式需为 5 段（分 时 日 月 周）或 6 段（秒 分 时 日 月 周）');
  }
  const hasSec = fields.length === 6;
  const [secF, minF, hrF, domF, monF, dowF] = hasSec ? fields : ['0', ...fields];

  const secs = parseCronField(secF, 0, 59);
  const mins = parseCronField(minF, 0, 59);
  const hrs = parseCronField(hrF, 0, 23);
  const doms = parseCronField(domF, 1, 31);
  const mons = parseCronField(monF, 1, 12);
  const dows = parseCronField(dowF.replace(/7/g, '0'), 0, 6);

  const parts = [];
  if (hasSec) parts.push(secF === '*' ? '每秒' : `第 ${secF} 秒`);
  parts.push(minF === '*' ? '每分钟' : minF.startsWith('*/') ? `每 ${minF.slice(2)} 分钟` : `第 ${minF} 分`);
  parts.push(hrF === '*' ? '每小时' : hrF.startsWith('*/') ? `每 ${hrF.slice(2)} 小时` : `${hrF} 点`);
  if (domF !== '*' && domF !== '?') parts.push(`每月 ${domF} 日`);
  if (monF !== '*') parts.push(`${monF} 月`);
  if (dowF !== '*' && dowF !== '?') parts.push(`周 ${dowF}`);

  const nextRuns = [];
  const cur = new Date(fromDate.getTime());
  cur.setMilliseconds(0);
  cur.setSeconds(cur.getSeconds() + 1);
  if (!hasSec) {
    cur.setSeconds(0);
    if (cur <= fromDate) cur.setMinutes(cur.getMinutes() + 1);
  }

  const maxIter = hasSec ? 500000 : 200000;
  const stepMs = hasSec ? 1000 : 60000;
  for (let i = 0; i < maxIter && nextRuns.length < count; i++) {
    if (
      mons.has(cur.getMonth() + 1) &&
      doms.has(cur.getDate()) &&
      dows.has(cur.getDay()) &&
      hrs.has(cur.getHours()) &&
      mins.has(cur.getMinutes()) &&
      secs.has(cur.getSeconds())
    ) {
      nextRuns.push(new Date(cur.getTime()));
    }
    cur.setTime(cur.getTime() + stepMs);
  }
  return {
    fields: fields.length,
    description: parts.join(' · '),
    nextRuns,
  };
}

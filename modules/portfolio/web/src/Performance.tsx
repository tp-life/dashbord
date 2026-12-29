/** 业绩视图仅使用本模块确认的估值和有效周期，浏览器只负责汇总展示，凭证核算保留在领域层。 */
import { useState } from "react";

/** 归因金额均为本币，原币标签只用作分组。 */
type Row = {
  Account: string;
  Ref: string;
  Currency: string;
  Industry: string;
  Net: string;
  Realized: string;
  Floating: string;
  Dividend: string;
  Funding: string;
};
export type Frame = {
  At: string;
  Profit: string;
  Allocation: Record<string, string>;
  Attribution?: {
    Rows: Row[] | null;
    Missing: string[] | null;
    Interest: string;
    FX: string;
    Fees: string;
    Taxes: string;
    Residual: string;
  } | null;
};
type Holding = {
  Account: string;
  Ref: string;
  Currency: string;
  Cycles?: { Start: string; End: string; Profit: string }[] | null;
};
export type WindowSpec = { Zone: string; From: string; To: string };

/** 输入时刻和报告时区，返回当地自然日，时区无效时由查询端拒绝。 */
function day(at: Date, zone: string) {
  return at.toLocaleDateString("sv-SE", { timeZone: zone });
}

/** 输入报告窗口与切换回调，返回区间控件。周一作为周起点，日期计算不跨用浏览器与所选时区。 */
export function WindowPicker({
  range,
  change,
}: {
  range: WindowSpec;
  change: (s: WindowSpec) => void;
}) {
  const now = day(new Date(), range.Zone),
    d = new Date(now + "T00:00:00Z");
  d.setUTCDate(d.getUTCDate() - ((d.getUTCDay() + 6) % 7));
  const periods = {
    今日: now,
    本周: d.toISOString().slice(0, 10),
    本月: now.slice(0, 7) + "-01",
    今年: now.slice(0, 4) + "-01-01",
    累计: "",
  };
  return (
    <div className="pf-row">
      <label>
        报告时区
        <select
          value={range.Zone}
          onChange={(e) => change({ ...range, Zone: e.target.value })}
        >
          {Array.from(
            new Set([
              Intl.DateTimeFormat().resolvedOptions().timeZone,
              "Asia/Shanghai",
              "Asia/Hong_Kong",
              "America/New_York",
              "Europe/London",
              "UTC",
            ]),
          ).map((z) => (
            <option key={z}>{z}</option>
          ))}
        </select>
      </label>
      {Object.entries(periods).map(([label, From]) => (
        <button
          key={label}
          onClick={() => change({ ...range, From, To: From ? now : "" })}
        >
          {label}
        </button>
      ))}
      <input
        aria-label="起始日"
        type="date"
        max={range.To}
        value={range.From}
        onChange={(e) => change({ ...range, From: e.target.value })}
      />
      <input
        aria-label="截止日"
        type="date"
        min={range.From}
        value={range.To}
        onChange={(e) => change({ ...range, To: e.target.value })}
      />
    </div>
  );
}

/** 输入十进制金额文本，返回固定十八位的整数。累计时不丢失小额币种精度，非数值由服务端事先拒绝。 */
function units(s: string) {
  const [a, b = ""] = s.replace(/^-/, "").split(".");
  return BigInt(a + b.padEnd(18, "0")) * (s.startsWith("-") ? -1n : 1n);
}
/** 输入十八位定点整数，返回去尾零的金额字符串，零值保留，无异常。 */
function money(x: bigint) {
  const a = (x < 0n ? -x : x).toString().padStart(19, "0");
  return (
    (x < 0n ? "-" : "") +
    a.slice(0, -18) +
    ("." + a.slice(-18)).replace(/\.?0+$/, "")
  );
}

/** 输入区间估值、持仓、账户与日期窗口，返回贡献排名、盈亏矩阵和闭合交易统计。按原币分开统计，缺口不连成连续收益。 */
export function Performance({
  series,
  positions,
  accounts,
  range,
}: {
  series: Frame[];
  positions: Holding[];
  accounts: Record<string, { Name: string }>;
  range: WindowSpec;
}) {
  const [by, group] = useState("标的");
  const rows = new Map<string, bigint[]>(),
    days = new Map<string, bigint>(),
    months = new Map<string, bigint>(),
    missing = new Set<string>();
  let fx = 0n,
    fees = 0n,
    taxes = 0n,
    interest = 0n,
    residual = 0n;
  for (const s of series.slice(1)) {
    const a = s.Attribution,
      date = day(new Date(s.At), range.Zone),
      month = date.slice(0, 7);
    if (!a || !s.Profit) {
      missing.add(date + " 无法归因");
      continue;
    }
    days.set(date, (days.get(date) || 0n) + units(s.Profit));
    months.set(month, (months.get(month) || 0n) + units(s.Profit));
    fx += units(a.FX);
    fees += units(a.Fees);
    taxes += units(a.Taxes);
    interest += units(a.Interest);
    residual += units(a.Residual);
    for (const m of a.Missing || []) missing.add(m);
    for (const r of a.Rows || []) {
      const key =
        by === "账户"
          ? accounts[r.Account]?.Name + " · " + r.Account.slice(0, 6)
          : by === "行业"
            ? r.Industry || "未分类"
            : by === "市场"
              ? r.Ref.split(":")[0]
              : by === "币种"
                ? r.Currency
                : r.Ref;
      const v = rows.get(key) || [0n, 0n, 0n, 0n, 0n];
      for (const [i, x] of [
        r.Net,
        r.Realized,
        r.Floating,
        r.Dividend,
        r.Funding,
      ].entries())
        v[i] += units(x);
      rows.set(key, v);
    }
  }
  const cycles = [];
  for (const p of positions)
    for (const c of p.Cycles || []) {
      const date = day(new Date(c.End), range.Zone);
      if (
        (!range.From || date >= range.From) &&
        (!range.To || date <= range.To)
      )
        cycles.push({ ...c, code: p.Currency });
    }
  cycles.sort((a, b) => Date.parse(a.End) - Date.parse(b.End));
  const stats = [];
  for (const code of new Set(cycles.map((c) => c.code))) {
    let wins = 0,
      losses = 0,
      n = 0,
      duration = 0,
      w = 0,
      l = 0,
      maxW = 0,
      maxL = 0,
      gain = 0n,
      loss = 0n;
    for (const c of cycles)
      if (c.code === code) {
        n++;
        duration += Date.parse(c.End) - Date.parse(c.Start);
        const x = units(c.Profit);
        if (x > 0n) {
          gain += x;
          wins++;
          w++;
        } else w = 0;
        if (x < 0n) {
          loss -= x;
          losses++;
          l++;
        } else l = 0;
        maxW = Math.max(w, maxW);
        maxL = Math.max(l, maxL);
      }
    stats.push(
      <p key={code}>
        {code} · 已结 {n} 轮 · 胜率 {((100 * wins) / n).toFixed(1)}% ·
        平均盈亏比{" "}
        {losses && wins
          ? ((Number(gain) * losses) / Number(loss) / wins).toFixed(2)
          : "—"}{" "}
        · 最长连盈 / 连亏 {maxW} / {maxL} · 平均持有{" "}
        {(duration / n / 86400000).toFixed(2)} 天
      </p>,
    );
  }
  const allocation = Object.entries(series.at(-1)?.Allocation || {}),
    total = allocation.reduce((n, [, v]) => n + Math.abs(Number(v)), 0);
  return (
    <>
      <h3>区间贡献 · 按期末汇率折算</h3>
      <select
        aria-label="贡献分组"
        value={by}
        onChange={(e) => group(e.target.value)}
      >
        {["标的", "账户", "市场", "行业", "币种"].map((x) => (
          <option key={x}>{x}</option>
        ))}
      </select>
      {series.length < 2 ? (
        <p>请在区间内提供至少两个估值截面。</p>
      ) : (
        <>
          <div style={{ overflowX: "auto" }}>
            <table>
              <thead>
                <tr>
                  {[
                    by,
                    "净贡献",
                    "已实现",
                    "浮盈变化",
                    "税后分红",
                    "资金费",
                  ].map((x) => (
                    <th key={x}>{x}</th>
                  ))}
                </tr>
              </thead>
              <tbody>
                {Array.from(rows)
                  .sort((a, b) => Number(b[1][0] - a[1][0]))
                  .map(([k, v]) => (
                    <tr key={k}>
                      <td>{k}</td>
                      {v.map((x, i) => (
                        <td key={i}>{money(x)}</td>
                      ))}
                    </tr>
                  ))}
              </tbody>
            </table>
          </div>
          <p>
            期初汇率影响 {money(fx)} · 利息 {money(interest)} · 其他及待核对{" "}
            {money(residual)} · 手续费 {money(fees)} · 税费 {money(taxes)}
            （费税已计入，不重复扣减）
          </p>
          <p>{[...missing].join("、")}</p>
          <h3>盈亏日历与月度汇总</h3>
          <p>分段盈亏归于估值截止日，跨日缺口不插值。缺失区间不计入汇总。</p>
          {[months, days].map((m, i) => (
            <div key={i} className="pf-row">
              {Array.from(m).map(([date, x]) => (
                <span
                  key={date}
                  style={{
                    padding: 8,
                    background:
                      x > 0n
                        ? "#16946b25"
                        : x < 0n
                          ? "#df653825"
                          : "transparent",
                  }}
                >
                  {date} · {money(x)}
                </span>
              ))}
            </div>
          ))}
        </>
      )}
      <h3>期末配置 · 面积按绝对值</h3>
      <div style={{ display: "flex", flexWrap: "wrap" }}>
        {allocation.map(([k, v]) => (
          <div
            key={k}
            style={{
              flexGrow: total ? (100 * Math.abs(+v)) / total : 1,
              flexBasis: 0,
              minWidth: 80,
              padding: 10,
              background: "#379da029",
              border: "1px solid #8885",
              overflowWrap: "anywhere",
            }}
          >
            {k}
            <br />
            {v}
            <br />
            期初 {series[0]?.Allocation[k] || "—"}
          </div>
        ))}
      </div>
      <h3>闭合交易 · 按平仓日归属</h3>
      {stats.length ? (
        stats
      ) : (
        <p>暂无可计算的完整交易周期。期初持仓、转移及成本缺失的轮次不纳入。</p>
      )}
    </>
  );
}

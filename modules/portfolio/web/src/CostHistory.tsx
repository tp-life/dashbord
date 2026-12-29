/** 本组件仅接收账本投影内的真实成交和逐笔成本，不读取网络、不打开外部图表、不注册截图或复盘导出。 */
import { useState } from "react";

/** 每行均来自已确认账本。均价缺失表示持仓已清空或取得成本未知。 */
type Point = {
  At: string;
  Kind: string;
  Average: string;
  Price: string;
  Qty: string;
  ID: string;
};
type Series = {
  Account: string;
  Ref: string;
  Currency: string;
  Side: string;
  Trace?: Point[] | null;
};

/** 输入受控账户名称、范围及投影，返回按实际时间绘制的成本阶梯和成交标记。无样本隐藏组件，未知区间不延长旧成本。 */
export function CostHistory({
  positions,
  accounts,
  scope,
}: {
  positions: Series[];
  accounts: Record<string, { Name: string; Parent: string }>;
  scope: string;
}) {
  const [choice, choose] = useState("");
  // 参数为持仓投影，返回当前汇总范围内的持仓，已归档的真实记录保留供审核。
  const rows = positions.filter(function visible(p) {
    return (
      p.Trace?.length &&
      (!scope || scope === p.Account || scope === accounts[p.Account]?.Parent)
    );
  });
  /** 输入持仓，返回页面选择键。展示名称不参与身份匹配，避免同名账户串单。 */
  function key(p: Series) {
    return [p.Account, p.Ref, p.Currency, p.Side].join("/");
  }
  const selected =
    rows.find(
      // 参数为持仓，按本地键匹配。切换范围后找不到原行时回退到首条可见记录。
      function match(row) {
        return key(row) === choice;
      },
    ) || rows[0];
  if (!selected?.Trace?.length) return null;
  const entries = selected.Trace;
  let lo = Infinity,
    hi = -Infinity;
  for (const e of entries)
    for (const value of [e.Price, e.Average]) {
      if (value === "" || !Number.isFinite(+value)) continue;
      lo = Math.min(lo, +value);
      hi = Math.max(hi, +value);
    }
  const first = Date.parse(entries[0].At),
    last = Date.parse(entries[entries.length - 1].At);
  /** 输入凭证时刻文本，返回横坐标。同秒成交保留每笔记录，重合的标记可在表格逐条核对。 */
  function x(at: string) {
    return last === first
      ? 300
      : 10 + (580 * (Date.parse(at) - first)) / (last - first);
  }
  /** 输入正价格文本，返回绘图坐标。恒定价格居中，数值转换仅影响绘图。 */
  function y(price: string) {
    return hi === lo ? 84 : 154 - (140 * (+price - lo)) / (hi - lo);
  }
  let path = "";
  const dots = [];
  for (let i = 0; i < entries.length; i++) {
    const e = entries[i],
      px = x(e.At);
    if (e.Average) {
      path += entries[i - 1]?.Average
        ? "V" + y(e.Average)
        : "M" + px + " " + y(e.Average);
      path += "H" + (i + 1 === entries.length ? 596 : x(entries[i + 1].At));
    }
    if (e.Price)
      dots.push(
        <circle
          key={e.ID}
          cx={px}
          cy={y(e.Price)}
          r="4"
          fill={["sell", "close"].includes(e.Kind) ? "#d78032" : "#3279ce"}
        >
          <title>
            {new Date(e.At).toLocaleString()} · {e.Kind} · {e.Qty} × {e.Price}
          </title>
        </circle>,
      );
  }
  return (
    <details>
      <summary>成本变动与真实成交 · 仅本页可见</summary>
      <select
        aria-label="选择持仓"
        value={key(selected)}
        onChange={(e) => choose(e.target.value)}
      >
        {rows.map(
          // 输入持仓，返回带账户和方向的本机选项，缺失账户仅显示标的。
          function option(p) {
            return (
              <option key={key(p)} value={key(p)}>
                {accounts[p.Account]?.Name} · {p.Ref} · {p.Currency} {p.Side}
              </option>
            );
          },
        )}
      </select>
      <p>
        阶梯线为每次变动后的持仓均价。蓝点为买入或开仓，橙点为卖出或平仓，未做复权。
      </p>
      {Number.isFinite(lo) ? (
        <figure>
          <figcaption>
            {lo} 至 {hi} {selected.Currency} · {entries.length} 次变动
          </figcaption>
          <svg
            role="img"
            aria-label="原始成交价格和逐笔平均成本"
            viewBox="0 0 600 168"
          >
            <path d={path} stroke="currentColor" strokeWidth="2" fill="none" />
            {dots}
          </svg>
          <figcaption>
            {new Date(first).toLocaleString()} 至{" "}
            {new Date(last).toLocaleString()}
          </figcaption>
        </figure>
      ) : (
        <p>取得成本待补充。</p>
      )}
    </details>
  );
}

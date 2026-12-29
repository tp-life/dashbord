/** 持仓只在受控页面内动态解析。提醒授权随范围变化、页面隐藏或卸载失效，不同步本次授权或行情响应。 */
import { useEffect, useState } from "react";
type Quotes = Record<string, { Price: string; Source: string; At: string }>;
type Holding = {
  Ref: string;
  Qty: string;
  Side: string;
  Liquidation: string;
  RiskAt: string;
  Average: string;
  Account: string;
};

/** 输入当前范围持仓和受权查询函数，返回动态持仓表与本地偏离提醒。只发送用户核准的标识，空报价、失败或权限撤销后立即停止轮询。 */
export function Watch({
  positions,
  request,
}: {
  positions: Holding[];
  request: (data: { Refs: string[] }) => Promise<Quotes>;
}) {
  const open = positions.filter((p) => p.Qty !== "0"),
    scope = JSON.stringify(Array.from(new Set(open.map((p) => p.Ref))).sort());
  const [values, set] = useState<Quotes>({}),
    [auth, allow] = useState(""),
    [pct, threshold] = useState("5"),
    [error, fail] = useState("");
  useEffect(() => {
    if (!auth || auth !== scope) {
      allow("");
      set({});
      return;
    }
    let live = true,
      timer: number;
    /** 无参数，清除当前页面的临时授权和所有报价。撤权即刻失效，迟到的响应丢弃。 */
    function stop() {
      live = false;
      clearTimeout(timer);
      allow("");
      set({});
    }
    /** 无参数，按批串行取价并在完成后安排下一次，返回异步任务，失败时不静默重试。 */
    async function poll() {
      try {
        const q = await request({ Refs: JSON.parse(scope) });
        if (!live) return;
        if (!Object.keys(q).length)
          throw Error("无可用自选行情，请检查授权和时效");
        set(q);
        timer = window.setTimeout(poll, 15000);
      } catch {
        if (live) {
          stop();
          fail("来源失效或无有效自选报价，监看已停止");
        }
      }
    }
    document.addEventListener("visibilitychange", stop);
    void poll();
    return () => {
      live = false;
      clearTimeout(timer);
      document.removeEventListener("visibilitychange", stop);
    };
  }, [auth, scope, request]);
  if (!open.length) return null;
  return (
    <details
      onToggle={(e) => {
        if (!e.currentTarget.open) allow("");
      }}
    >
      <summary>动态持仓自选 · {open.length} 项 · 本页提醒</summary>
      <p>
        开启期间每 15
        秒只发送当前标识，切换页面即停止。偏离按成交均价和行情原价计算，强平距离只对比已录入快照。
      </p>
      <label>
        偏离或强平距离阈值 %{" "}
        <input
          type="number"
          min="0.01"
          step="0.01"
          value={pct}
          onChange={(e) => threshold(e.target.value)}
        />
      </label>
      <button
        disabled={!(+pct > 0) && !auth}
        onClick={() => {
          if (auth) allow("");
          else if (
            confirm(
              "授权本页持续查询以下自选代码，直到离开或手动停止？\n" +
                JSON.parse(scope).join("、"),
            )
          ) {
            fail("");
            allow(scope);
          }
        }}
      >
        {auth ? "停止监看" : "授权监看"}
      </button>
      <p role="status">{error}</p>
      {open.map((p, i) => {
        const q = auth === scope ? values[p.Ref] : undefined,
          price = q ? +q.Price : 0,
          delta = price && +p.Average ? (price / +p.Average - 1) * 100 : NaN,
          dist =
            price && +p.Liquidation
              ? ((price - +p.Liquidation) / price) *
                100 *
                (p.Side === "short" ? -1 : 1)
              : NaN;
        return (
          <p role="status" key={i}>
            {p.Ref} {p.Side} ·{" "}
            {q
              ? q.Price +
                " · " +
                q.Source +
                " · " +
                new Date(q.At).toLocaleTimeString()
              : "暂无有效价"}{" "}
            {Number.isFinite(delta) && " · 偏离 " + delta.toFixed(2) + "%"}{" "}
            {Number.isFinite(dist) &&
              " · 距记录强平价 " +
                dist.toFixed(2) +
                "%（" +
                p.RiskAt +
                "）"}{" "}
            {+pct > 0 && (Math.abs(delta) >= +pct || dist <= +pct) && (
              <b>请核对风险</b>
            )}
          </p>
        );
      })}
    </details>
  );
}

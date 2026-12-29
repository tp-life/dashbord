/** 投资组合只在打开时加载。所有金额以原始十进制字符串提交，展示隐藏时卸载表单和敏感明细。 */
import { useState, useEffect, useRef, type FormEvent } from "react";
import { shellApi, useLiveEvent } from "@workbench/shell";
import { Watch } from "./Watch";
import {
  Performance,
  WindowPicker,
  type WindowSpec,
  type Frame,
} from "./Performance";
import { CostHistory } from "./CostHistory";
import "./portfolio.css";

/** 资产视图投影，不共享任何其他业务模块的类型。 */
type Account = {
  ID: string;
  Name: string;
  Kind: string;
  Parent: string;
  Archived: boolean;
  Icon?: string;
  Color?: string;
};
type Entry = {
  Review?: string;
  Plan?: string;
  Row?: number;
  ID: string;
  Account: string;
  Kind: string;
  At: string;
  Ref: string;
  Currency: string;
  Qty: string;
  Price: string;
  Amount: string;
  Fee: string;
  FeeCurrency: string;
  Tax: string;
  Source: string;
  External: string;
  Note: string;
  Attachment?: string;
  Confirmed?: boolean;
  Pending?: boolean;
};
type Batch = {
  ID: string;
  At: string;
  Reason: string;
  Actor: string;
  Entries: Entry[] | null;
  Account?: Account;
  File?: string;
  Reverse?: string[];
  Method?: string;
};
type Position = {
  Account: string;
  Ref: string;
  Currency: string;
  Qty: string;
  Cost: string;
  Average: string;
  BreakEven: string;
  ExitFee: string;
  Mark: string;
  MarkAt: string;
  MarkSource: string;
  Unrealized: string;
  Diluted: string;
  Side: string;
  Realized: string;
  Fees: string;
  Dividends: string;
  Margin: string;
  Funding: string;
  Unknown: boolean;
  Incomplete: boolean;
  Latest: string;
  ContractMark: string;
  Available: string;
  RiskSource: string;
  RiskAt: string;
  Index: string;
  Liquidation: string;
  Maintenance: string;
  Leverage: string;
  Multiplier: string;
};
type Cash = {
  Account: string;
  Currency: string;
  Balance: string;
  Fee: string;
  Tax: string;
  Income: string;
  Flow: string;
  Funding: string;
};
type Projection = {
  Positions: Record<string, Position>;
  Cash: Record<string, Cash>;
  Warnings: string[] | null;
  Method: string;
};
type Valuation = Frame & {
  At: string;
  Equity: string;
  Profit: string;
  Return: string;
  Relative: string;
  Drawdown: string;
  Missing: string[] | null;
  Source: string;
  Allocation: Record<string, string>;
};
type View = {
  Revision: number;
  Backup: boolean;
  Sync: boolean;
  Duplicate: boolean;
  Pending: boolean;
  Branches: Batch[] | null;
  Ledger: {
    Accounts: Record<string, Account>;
    Entries: Entry[] | null;
    Pending?: Entry[] | null;
    History: Batch[] | null;
    Method: string;
  } | null;
  Projection: Projection | null;
  Series: Valuation[] | null;
  Money?: { Rate: number | null; Reason: string };
  Risk: {
    Reason: string;
    Volatility: number | null;
    Sharpe: number | null;
    Sortino: number | null;
  };
};
type Imported = {
  Header: string[];
  Map: Record<string, number>;
  Batch: Batch;
  Issues: Record<string, string>;
  Rows: number[];
};
type Data = Record<string, unknown>;
const kinds: Record<string, string> = {
  opening_cash: "期初现金",
  opening: "期初持仓",
  deposit: "入金",
  withdraw: "出金",
  buy: "买入",
  sell: "卖出",
  transfer: "内部划转",
  fx: "换汇",
  interest: "利息",
  fee: "单独手续费",
  dividend: "现金分红",
  split: "拆股 / 合股",
  rights: "配股",
  open: "合约开仓 / 加仓",
  close: "合约平仓",
  margin: "调整保证金",
  funding: "实际资金费",
  leverage: "变更杠杆",
  risk: "记录实际强平价",
};
const types: Record<string, string> = {
  stock: "证券",
  crypto: "加密",
  spot: "现货",
  perp: "合约",
  wallet: "钱包",
  cash: "现金",
  fund: "基金",
  other: "其他",
  group: "汇总账户",
};
const fields: Record<string, string> = {
  Industry: "行业",
  Clock: "单独时间列",
  Commission: "佣金",
  TransferFee: "过户费",
  Review: "受保护复盘",
  At: "日期或完整时间",
  Kind: "业务",
  Ref: "标的",
  Currency: "原币",
  Qty: "数量",
  Price: "单价",
  Amount: "金额",
  Fee: "手续费",
  FeeCurrency: "费用币种",
  FeeRate: "费用折算率",
  Tax: "税费",
  External: "外部编号",
  Note: "备注",
  Side: "方向",
  Mode: "仓位模式",
  Settlement: "结算类型",
  Multiplier: "乘数",
  MarginMode: "保证金模式",
  Leverage: "杠杆",
  Other: "买入币种",
  To: "目标账户",
};
/** 输入请求载荷，返回本模块受保护响应，网络错误交表单显示。 */
function request<T>(data: Data) {
  return shellApi<T>("/api/portfolio", {
    method: "POST",
    body: JSON.stringify(data),
  });
}
/** 输入时间戳字符串，返回浏览器当前时区日期，空值显示占位。 */
function local(at: string) {
  return at ? new Date(at).toLocaleString() : "—";
}
/** 无参数，返回浏览器本地时间输入值，提交时再转换到 UTC。 */
function now() {
  const d = new Date();
  return new Date(d.getTime() - d.getTimezoneOffset() * 60000)
    .toISOString()
    .slice(0, 19);
}
/** 输入表单节点，返回去除附件的纯文本键值，读取文件由专用入口限量处理。 */
function values(el: HTMLFormElement) {
  const data = new FormData(el);
  data.delete("file");
  return Object.fromEntries(data) as Record<string, string>;
}
/** 输入单个文件，返回限量编码。过大或读取失败拒绝，内容不放入本机通用缓存。 */
async function readFile(file: File) {
  if (!file || !file.size || file.size > 2 * 1024 * 1024)
    throw Error("请选择 2 MiB 以内文件");
  const bytes = new Uint8Array(await file.arrayBuffer());
  let text = "";
  for (let i = 0; i < bytes.length; i += 8192)
    text += String.fromCharCode(...bytes.subarray(i, i + 8192));
  return btoa(text);
}
/** 输入报表小数，返回百分比展示，空值保留不可用原因。 */
function pct(v: string | number | null) {
  return v == null || v === "" ? "—" : (Number(v) * 100).toFixed(2) + "%";
}
/** 输入词典，返回选项列表，无错误。 */
function choices(dict: Record<string, string>) {
  return Object.entries(dict).map(([v, t]) => (
    <option key={v} value={v}>
      {t}
    </option>
  ));
}
/** 输入列标题与文本行，返回可水平滚动的数据表，缺值不显示零。 */
function Table({
  labels,
  rows,
}: {
  labels: string;
  rows: React.ReactNode[][];
}) {
  return (
    <div className="pf-scroll">
      <table>
        <thead>
          <tr>
            {labels.split("|").map((l) => (
              <th key={l}>{l}</th>
            ))}
          </tr>
        </thead>
        <tbody>
          {rows.map((r, i) => (
            <tr key={i}>
              {r.map((c, j) => (
                <td key={j}>{c === "" || c == null ? "—" : c}</td>
              ))}
            </tr>
          ))}
        </tbody>
      </table>
      {!rows.length && <p>暂无记录</p>}
    </div>
  );
}
/** 输入已核算的投影和账户索引，返回现金、持仓和合约状态。未知取得成本不显示盈利。 */
function Balances({
  p,
  accounts,
  scope,
}: {
  p: Projection;
  accounts: Record<string, Account>;
  scope: string;
}) {
  const cash = Object.values(p.Cash).filter(
    (x) =>
      !scope || x.Account === scope || accounts[x.Account]?.Parent === scope,
  );
  const positions = Object.values(p.Positions).filter(
    (x) =>
      !scope || x.Account === scope || accounts[x.Account]?.Parent === scope,
  );
  return (
    <>
      <h3>持仓与收益 · {p.Method === "fifo" ? "先进先出" : "移动平均"}</h3>
      <Table
        labels="账户|标的|方向|结算币|数量|成交均价|剩余成本|摊薄成本|预计卖出费税|预计保本价|估值价|浮动盈亏|估值时点与来源|已实现|费税|税后分红|保证金|杠杆|资金费|实际强平价|维持保证金"
        rows={positions.map((x) => [
          accounts[x.Account]?.Name,
          x.Ref,
          x.Side || "现货",
          x.Currency,
          x.Qty,
          x.Unknown ? "待补" : x.Average,
          x.Unknown || x.Side ? "" : x.Cost,
          x.Diluted,
          x.ExitFee,
          x.BreakEven,
          x.Mark,
          x.Unrealized,
          x.MarkAt
            ? new Date(x.MarkAt).toLocaleString() + " · " + x.MarkSource
            : "",
          x.Incomplete ? "待补" : x.Realized,
          x.Fees,
          x.Dividends,
          x.Margin,
          x.Leverage,
          x.Funding,
          x.Liquidation,
          x.Maintenance,
        ])}
      />
      <p>
        摊薄成本按本轮净投入计算。仅当单一账户持有该现货并明确预计卖出总费税时，才按净投入加预计费税计算保本价。不估算强平价。
      </p>
      {positions.some((p) => p.Side && p.Qty !== "0") && (
        <>
          <h3>交易所风险快照 · 仅供核对</h3>
          <Table
            labels="账户|标的|方向|最新价|标记价|指数价|账户可用权益|实际强平价|来源|时间"
            rows={positions
              .filter((x) => x.Side && x.Qty !== "0")
              .map((x) => [
                accounts[x.Account]?.Name,
                x.Ref,
                x.Side,
                x.Latest,
                x.ContractMark,
                x.Index,
                x.Available,
                x.Liquidation,
                x.RiskSource,
                x.RiskAt ? local(x.RiskAt) : "待核对",
              ])}
          />
          <p>可用权益为交易所原始快照，不跨持仓累加。旧快照不代表当前风险。</p>
        </>
      )}
      <h3>原币余额与归因</h3>
      <Table
        labels="账户|原币|余额|净流入|手续费|税费|分红与利息|资金费"
        rows={cash.map((x) => [
          accounts[x.Account]?.Name,
          x.Currency,
          x.Balance,
          x.Flow,
          x.Fee,
          x.Tax,
          x.Income,
          x.Funding,
        ])}
      />
      {p.Warnings?.map((w) => (
        <p key={w}>{w}</p>
      ))}
    </>
  );
}
/** 输入页面是否活跃，返回资产入口。离开页面直接销毁所有资产数据，重新进入需要再次展开。 */
export function PortfolioModule({ active }: { active: boolean }) {
  const [visible, show] = useState(false);
  useEffect(() => {
    if (!active) show(false);
  }, [active]);
  if (!active) return null;
  return (
    <main className="pf-root">
      <header>
        <div>
          <h2>投资组合</h2>
          <p>真实账本 · 仅记录已发生的交易</p>
        </div>
        <button onClick={() => show(!visible)}>
          {visible ? "隐藏资产" : "查看资产"}
        </button>
      </header>
      {visible ? (
        <Book />
      ) : (
        <section>
          <h3>资产已隐藏</h3>
          <p>
            可离线记账。资产同步和整机备份分别授权，默认均关闭。此页面不会执行交易。
          </p>
        </section>
      )}
    </main>
  );
}
/** 无输入，返回本次查看会话。预览和确认锁定同一版本，刷新或远端修改后必须重新核对。 */
function Book() {
  const [v, set] = useState<View>(),
    [tab, select] = useState("账户"),
    [kind, choose] = useState("buy"),
    [scope, filter] = useState(""),
    [base, baseSet] = useState("CNY");
  const [message, msg] = useState(""),
    [busy, wait] = useState(false),
    [draft, stage] = useState<{ cmd: Data; result: View }>();
  const [selected, pick] = useState<string[]>([]),
    [imported, inspect] = useState<Imported>(),
    [omitted, skip] = useState<number[]>([]),
    [mapping, remap] = useState<Record<string, number>>({});
  const [quotes, prices] = useState<
      Record<string, { Price: string; Source: string; At: string }>
    >({}),
    [mark, write] = useState(""),
    [comparison, diff] = useState("");
  const [range, change] = useState<WindowSpec>({
    Zone: Intl.DateTimeFormat().resolvedOptions().timeZone,
    From: "",
    To: "",
  });
  const [rebuild, replace] = useState(false);
  const seq = useRef(0);
  const accounts = v?.Ledger?.Accounts || {},
    all = Object.values(accounts),
    leaf = all.filter(
      (a) => a.Kind !== "group" && !a.Archived && !accounts[a.Parent]?.Archived,
    );
  const list = v?.Ledger?.Entries || [],
    positions = Object.values(v?.Projection?.Positions || {}),
    refs = Array.from(
      new Set(
        positions
          .filter(
            (p) =>
              p.Qty !== "0" &&
              (!scope ||
                p.Account === scope ||
                accounts[p.Account]?.Parent === scope),
          )
          .map((p) => p.Ref),
      ),
    );
  /** 输入可选查询，异步刷新受控投影，较晚到达的旧响应丢弃，错误仅显示在当前页。 */
  async function load(extra: Data = {}) {
    const id = ++seq.current;
    try {
      const res = await request<View>({
        Base: base,
        Accounts: scope ? [scope] : [],
        ...(tab === "分析" ? range : {}),
        ...extra,
      });
      if (id === seq.current) set(res);
    } catch (e) {
      msg(String(e));
    }
  }
  useEffect(() => {
    void load();
  }, [base, scope, range, tab]);
  useLiveEvent((ev) => {
    if (ev.type === "portfolio.changed" || ev.type === "reset") void load();
  });
  /** 输入异步用户动作，返回完成状态，串行执行避免重复提交并在失败后保留草稿。 */
  async function guard(fn: () => Promise<void>) {
    if (busy) return;
    wait(true);
    msg("");
    try {
      await fn();
    } catch (e) {
      msg(e instanceof Error ? e.message : String(e));
    } finally {
      wait(false);
    }
  }
  /** 输入批次、可选冲突选择和确认标志，返回异步结果。提交只使用预览过的原命令。 */
  async function submit(batch: Data, extra: Data = {}, commit = false) {
    const cmd = commit
      ? draft!.cmd
      : { Revision: v?.Revision, Batch: batch, ...extra };
    const result = await request<View>({
      Command: { ...cmd, Preview: !commit },
      Base: base,
    });
    if (result.Duplicate) {
      msg("该文件已导入，未重复入账");
      return;
    }
    if (!commit) {
      stage({ cmd, result });
      return;
    }
    stage(undefined);
    pick([]);
    inspect(undefined);
    skip([]);
    set(result);
    select("总览");
    msg("已登记，审计记录已保留");
    void load();
  }
  /** 输入原生表单事件，返回空值。价格和数量保持字符串，时刻必须由用户明确填写。 */
  function form(ev: FormEvent<HTMLFormElement>) {
    ev.preventDefault();
    const el = ev.currentTarget,
      f = values(el),
      file = el.querySelector<HTMLInputElement>("[type=file]")?.files?.[0];
    void guard(async () => {
      if (tab === "账户") return submit({ Account: f });
      if (tab === "导入") {
        if (!file) throw Error("请选择文件");
        const data = await request<Imported>({
          Import: {
            ...f,
            Data: await readFile(file),
            Map: Object.keys(mapping).length ? mapping : undefined,
          },
        });
        inspect(data);
        replace(false);
        remap(data.Map);
        skip([]);
        return;
      }
      if (tab === "分析") {
        const Prices = Object.fromEntries(parsePairs(mark)),
          Rates = Object.fromEntries(parsePairs(f.Rates));
        return submit({
          Point: {
            At: new Date(f.At).toISOString(),
            Base: base,
            Source: f.Source,
            ExitFees: Object.fromEntries(parsePairs(f.ExitFees)),
            Benchmark: f.Benchmark,
            Index: f.Index,
            Prices,
            Rates,
          },
        });
      }
      const entry: Data = {
        ...f,
        Kind: kind,
        At: new Date(f.At).toISOString(),
        Confirmed: f.Confirmed === "on",
        Pending: company && f.Confirmed !== "on",
      };
      if (file) {
        if (
          !["image/png", "image/jpeg"].includes(file.type) ||
          file.size > 1024 * 1024
        )
          throw Error("截图限 1 MiB PNG 或 JPEG");
        entry.Attachment =
          "data:" + file.type + ";base64," + (await readFile(file));
      }
      const reason = f.Reason;
      delete entry.Reason;
      return submit({ Entries: [entry], Reverse: selected, Reason: reason });
    });
  }
  /** 输入逐行标识及数值，返回键值对，重复或无值时拒绝覆盖。 */
  function parsePairs(text: string) {
    const map = new Map<string, string>();
    for (const line of text.split(/[\n,，]+/)) {
      if (!line.trim()) continue;
      const pair = line.trim().split("=");
      if (pair.length !== 2 || map.has(pair[0].trim()))
        throw Error("每行使用 标识=数值，不能重复");
      map.set(pair[0].trim(), pair[1].trim());
    }
    return map;
  }
  const menu = all.map((a) => (
    <option key={a.ID} value={a.ID}>
      {a.Name}
      {a.Archived ? "（已归档）" : ""}
    </option>
  ));
  const opts = leaf.map((a) => (
    <option key={a.ID} value={a.ID}>
      {a.Name}
    </option>
  ));
  const timestamp = (
    <label>
      生效时间 · 本机时区
      <input
        name="At"
        type="datetime-local"
        step="1"
        required
        defaultValue={now()}
      />
    </label>
  );
  const account = (
    <label>
      记账账户
      <select name="Account" required>
        {opts}
      </select>
    </label>
  );
  const currency = (
    <label>
      币种
      <input
        name="Currency"
        defaultValue={base}
        required
        pattern="[A-Z][A-Z0-9]{1,11}"
      />
    </label>
  );
  const contract = [
      "open",
      "close",
      "risk",
      "margin",
      "leverage",
      "funding",
    ].includes(kind),
    company = ["split", "rights", "dividend"].includes(kind);
  const visible = positions.filter(
    (p) =>
      !scope || p.Account === scope || accounts[p.Account]?.Parent === scope,
  );
  const opening = list.filter(
    (e) =>
      e.Account === imported?.Batch.Entries?.[0]?.Account &&
      ["opening", "opening_cash"].includes(e.Kind),
  );
  const overlap = imported?.Batch.Entries?.some(
    (x, i) =>
      !omitted.includes(imported.Rows[i]) &&
      opening.some((o) => Date.parse(x.At) <= Date.parse(o.At)),
  );
  const series = v?.Series || [];
  if (!v) return <p>{message || "正在解封本机账本…"}</p>;
  return (
    <>
      <nav>
        {["总览", "账户", "记账", "导入", "流水", "分析", "对账", "隐私"].map(
          (t) => (
            <button
              key={t}
              disabled={!!draft || busy}
              aria-pressed={t === tab}
              onClick={() => {
                select(t);
                msg("");
              }}
            >
              {t}
            </button>
          ),
        )}
      </nav>
      {message && <p role="status">{message}</p>}
      {v.Pending && <p>已在本机入账，同步登记待重试。</p>}
      {draft && (
        <section className="pf-preview">
          <h3>变更预览 · 尚未入账</h3>
          <p>
            核对变更后的全部账户。冲销会重算后续交易，选择分支将停止使用其他版本并保留历史。
          </p>
          {draft.result.Projection && (
            <Balances
              p={draft.result.Projection}
              accounts={draft.result.Ledger!.Accounts}
              scope=""
            />
          )}
          <details>
            <summary>本次凭证和参数</summary>
            <pre>
              {JSON.stringify(
                draft.cmd,
                (k, val) => (k === "Attachment" ? "已附加图片" : val),
                2,
              )}
            </pre>
          </details>
          <button
            disabled={busy || draft.result.Revision !== v.Revision}
            onClick={() => void guard(() => submit({}, {}, true))}
          >
            确认入账
          </button>
          <button onClick={() => stage(undefined)}>取消预览</button>
          {draft.result.Revision !== v.Revision && (
            <p>版本已变化，请重新预览。</p>
          )}
        </section>
      )}
      {!draft && v.Branches?.length ? (
        <section>
          <h3>设备间存在分歧 · 暂停汇总</h3>
          {v.Branches.map((b) => (
            <details key={b.ID}>
              <summary>
                {local(b.At)} · {b.Actor}
              </summary>
              <pre>{JSON.stringify(b, null, 2)}</pre>
              <button
                onClick={() =>
                  void guard(() =>
                    submit(
                      { Reason: "人工选择生效分支" },
                      { Resolve: true, Branch: b.ID },
                    ),
                  )
                }
              >
                预览保留此版本
              </button>
            </details>
          ))}
        </section>
      ) : null}
      {v.Ledger && v.Projection && (
        <section hidden={!!draft} key={tab}>
          {["总览", "分析"].includes(tab) && (
            <div className="pf-row">
              <select
                aria-label="汇总范围"
                value={scope}
                onChange={(e) => filter(e.target.value)}
              >
                <option value="">全部账户</option>
                {menu}
              </select>
              <select
                aria-label="报告币种"
                value={base}
                onChange={(e) => baseSet(e.target.value)}
              >
                <option>CNY</option>
                <option>USD</option>
              </select>
            </div>
          )}
          {tab === "总览" && (
            <>
              <h3>最近一次确认的净资产 · {base}</h3>
              <strong>{series.at(-1)?.Equity || "待估值"}</strong>
              <p>
                {series.at(-1)?.Missing?.join("、") ||
                  "按已确认的价格和汇率计算，未接入的标的可手动录入。"}
              </p>
              {!draft && <Watch positions={visible} request={request} />}
              <CostHistory
                positions={positions}
                accounts={accounts}
                scope={scope}
              />
              <Balances p={v.Projection} accounts={accounts} scope={scope} />
              <button
                onClick={() =>
                  void guard(() =>
                    submit({
                      Method: v.Ledger?.Method === "fifo" ? "average" : "fifo",
                    }),
                  )
                }
              >
                预览切换为{v.Ledger.Method === "fifo" ? "移动平均" : "先进先出"}{" "}
                · 全部历史
              </button>
            </>
          )}
          {tab === "账户" && (
            <>
              <h3>投资账户</h3>
              {all.map((a) => (
                <div className="pf-row" key={a.ID}>
                  <b style={{ color: a.Color }}>
                    {a.Icon} {a.Name}
                  </b>
                  {types[a.Kind]} {accounts[a.Parent]?.Name}
                  <button
                    onClick={() =>
                      void guard(() =>
                        submit({ Account: { ...a, Archived: !a.Archived } }),
                      )
                    }
                  >
                    {a.Archived ? "恢复" : "归档"}
                  </button>
                </div>
              ))}
              <form onSubmit={form}>
                <label>
                  账户名称
                  <input name="Name" maxLength={120} required />
                </label>
                <label>
                  分类<select name="Kind">{choices(types)}</select>
                </label>
                <label>
                  父账户
                  <select name="Parent">
                    <option value="">独立账户</option>
                    {all
                      .filter((a) => a.Kind === "group" && !a.Archived)
                      .map((a) => (
                        <option key={a.ID} value={a.ID}>
                          {a.Name}
                        </option>
                      ))}
                  </select>
                </label>
                <label>
                  图标
                  <input name="Icon" maxLength={5} />
                </label>
                <label>
                  颜色
                  <input name="Color" type="color" defaultValue="#0d9488" />
                </label>
                <button>预览开户</button>
              </form>
            </>
          )}
          {tab === "记账" && (
            <>
              <h3>登记已发生的业务</h3>
              <label>
                业务类型
                <select value={kind} onChange={(e) => choose(e.target.value)}>
                  {choices(kinds)}
                </select>
              </label>
              <form key={kind} onSubmit={form}>
                {account}
                {timestamp}
                {currency}
                {![
                  "deposit",
                  "withdraw",
                  "opening_cash",
                  "interest",
                  "fx",
                  "fee",
                ].includes(kind) && (
                  <label>
                    标的
                    <input
                      name="Ref"
                      placeholder="us:AAPL"
                      required={kind !== "transfer"}
                    />
                  </label>
                )}
                {[
                  "opening",
                  "buy",
                  "sell",
                  "rights",
                  "transfer",
                  "split",
                  "open",
                  "close",
                ].includes(kind) && (
                  <label>
                    {kind === "split" ? "新数量 / 原数量" : "数量或张数"}
                    <input name="Qty" inputMode="decimal" />
                  </label>
                )}
                {[
                  "opening",
                  "buy",
                  "sell",
                  "rights",
                  "fx",
                  "open",
                  "close",
                  "risk",
                ].includes(kind) && (
                  <label>
                    {kind === "fx"
                      ? "实际汇率"
                      : kind === "risk"
                        ? "实际强平价"
                        : "单价 · 期初未知可留空"}
                    <input name="Price" inputMode="decimal" />
                  </label>
                )}
                {[
                  "deposit",
                  "withdraw",
                  "opening_cash",
                  "interest",
                  "fx",
                  "fee",
                  "dividend",
                  "margin",
                  "funding",
                  "risk",
                  "transfer",
                  "open",
                ].includes(kind) && (
                  <label>
                    {kind === "risk"
                      ? "维持保证金"
                      : kind === "open"
                        ? "初始保证金"
                        : "金额 · 资金费及保证金按正负"}
                    <input name="Amount" inputMode="decimal" />
                  </label>
                )}
                {kind === "transfer" && (
                  <label>
                    目标账户<select name="To">{opts}</select>
                  </label>
                )}
                {kind === "fx" && (
                  <label>
                    买入币种
                    <input name="Other" required />
                  </label>
                )}
                {contract && (
                  <label>
                    方向
                    <select name="Side">
                      <option value="long">多</option>
                      <option value="short">空</option>
                    </select>
                  </label>
                )}
                {kind === "open" && (
                  <>
                    <label>
                      合约类型
                      <select name="Settlement">
                        <option value="linear">U 本位线性</option>
                        <option value="inverse">币本位反向</option>
                      </select>
                    </label>
                    <label>
                      乘数
                      <input name="Multiplier" required />
                    </label>
                    <label>
                      仓位
                      <select name="Mode">
                        <option value="net">净持仓</option>
                        <option value="hedge">双向</option>
                      </select>
                    </label>
                    <label>
                      保证金模式
                      <select name="MarginMode">
                        <option value="cross">全仓</option>
                        <option value="isolated">逐仓</option>
                      </select>
                    </label>
                  </>
                )}
                {kind === "risk" &&
                  Object.entries({
                    Latest: "最新价",
                    Mark: "标记价",
                    Index: "指数价",
                    Available: "账户可用权益",
                  }).map(([key, name]) => (
                    <label key={key}>
                      {name}
                      <input name={key} inputMode="decimal" />
                    </label>
                  ))}
                {["open", "leverage"].includes(kind) && (
                  <label>
                    杠杆
                    <input name="Leverage" />
                  </label>
                )}
                {[
                  "Fee",
                  "FeeCurrency",
                  "FeeRate",
                  "Tax",
                  "Source",
                  "External",
                  "Note",
                  "Plan",
                  "Industry",
                  "Review",
                ].map((k) => (
                  <label key={k}>
                    {fields[k] ||
                      (
                        { Source: "来源", Plan: "计划引用" } as Record<
                          string,
                          string
                        >
                      )[k]}
                    <input
                      name={k}
                      required={company && ["Source", "External"].includes(k)}
                    />
                  </label>
                ))}
                {company && (
                  <label>
                    <input type="checkbox" name="Confirmed" />
                    已核实权益、税费及方案。未勾选将保存至流水待核，不计入资产。
                  </label>
                )}
                <label>
                  受保护截图
                  <input
                    name="file"
                    type="file"
                    accept="image/png,image/jpeg"
                  />
                </label>
                {selected.length > 0 && (
                  <label>
                    替代所选 {selected.length} 笔的原因
                    <input name="Reason" required />
                  </label>
                )}
                <button disabled={!opts.length || busy}>预览凭证</button>
              </form>
            </>
          )}
          {tab === "流水" && (
            <>
              <h3>公司事件待核 · {v.Ledger.Pending?.length || 0} 笔</h3>
              {(v.Ledger.Pending || []).map((e) => (
                <div key={e.ID}>
                  {local(e.At)} · {accounts[e.Account]?.Name} · {kinds[e.Kind]}{" "}
                  · {e.Ref} · 数量 {e.Qty || "—"} · 金额 {e.Amount || "—"}{" "}
                  {e.Currency} · 税 {e.Tax || "—"} · {e.Source} / {e.External}
                  <button
                    disabled={busy}
                    onClick={
                      /** 无参数，预览原事件按所列时点到账的替代批次。只有再次确认才写入，校验错误由页面展示。 */ () =>
                        void guard(() =>
                          submit({
                            Entries: [
                              { ...e, Pending: false, Confirmed: true },
                            ],
                            Reverse: [e.ID],
                            Reason: "核实公司事件并按列明时点入账",
                          }),
                        )
                    }
                  >
                    预览确认到账
                  </button>
                  <button
                    onClick={
                      /** 无参数，选择待核项并打开替代凭证录入，保留原凭证以供审计。 */ () => {
                        pick([e.ID]);
                        select("记账");
                      }
                    }
                  >
                    调整后入账
                  </button>
                  <button
                    disabled={busy}
                    onClick={
                      /** 无参数，预览撤销单项，失败不改变原待办。 */ () =>
                        void guard(() =>
                          submit({
                            Reverse: [e.ID],
                            Reason: "撤销未生效的公司事件",
                          }),
                        )
                    }
                  >
                    预览撤销
                  </button>
                </div>
              ))}
              <h3>有效凭证 · 按生效时间</h3>
              <Table
                labels="选择|时间|账户|业务|标的|原币|数量|价格|金额|手续费|来源|外部编号|原行|备注|计划|受保护复盘|截图"
                rows={list.map((e) => [
                  <input
                    type="checkbox"
                    checked={selected.includes(e.ID)}
                    onChange={() =>
                      pick(
                        selected.includes(e.ID)
                          ? selected.filter((id) => id !== e.ID)
                          : [...selected, e.ID],
                      )
                    }
                  />,
                  local(e.At),
                  accounts[e.Account]?.Name,
                  kinds[e.Kind],
                  e.Ref,
                  e.Currency,
                  e.Qty,
                  e.Price,
                  e.Amount,
                  e.Fee,
                  e.Source,
                  e.External,
                  e.Row,
                  e.Note,
                  e.Plan,
                  e.Review,
                  e.Attachment &&
                  /^data:image\/(png|jpeg);base64,/.test(e.Attachment) ? (
                    <img width="120" src={e.Attachment} alt="交易截图" />
                  ) : (
                    ""
                  ),
                ])}
              />
              <button
                disabled={!selected.length}
                onClick={() => {
                  const reason = window.prompt("冲销原因");
                  if (reason)
                    void guard(() =>
                      submit({ Reverse: selected, Reason: reason }),
                    );
                }}
              >
                预览冲销 {selected.length} 笔
              </button>
              <button
                disabled={!selected.length}
                onClick={() => select("记账")}
              >
                录入替代凭证
              </button>
              <h3>审计历史</h3>
              {v.Ledger.History?.slice()
                .reverse()
                .map((b) => (
                  <details key={b.ID}>
                    <summary>
                      {local(b.At)} ·{" "}
                      {b.Reason ||
                        b.Account?.Name ||
                        b.Method ||
                        (b.Entries?.length || 0) + " 笔业务"}
                    </summary>
                    <button
                      onClick={() =>
                        pick(
                          b.Entries?.map((x) => x.ID).filter((id) =>
                            list.some((x) => x.ID === id),
                          ) || [],
                        )
                      }
                    >
                      选择本批有效凭证
                    </button>
                    <pre>
                      {JSON.stringify(
                        b,
                        (k, val) => (k === "Attachment" ? "已保护" : val),
                        2,
                      )}
                    </pre>
                  </details>
                ))}
            </>
          )}

          {tab === "导入" && (
            <>
              <h3>本机解析 CSV / XLSX</h3>
              <p>
                仅首张工作表，日期使用文本。已入账文件不会重复提交。跳过的行可单独另存为新文件再核对。
              </p>
              <form onSubmit={form} onChange={() => inspect(undefined)}>
                {account}
                {currency}
                <label>
                  来源
                  <input name="Source" required />
                </label>
                <label>
                  时区
                  <input
                    name="Zone"
                    required
                    defaultValue={
                      Intl.DateTimeFormat().resolvedOptions().timeZone
                    }
                  />
                </label>
                <label>
                  交割单或交易记录
                  <input
                    type="file"
                    name="file"
                    accept=".csv,.xlsx"
                    required
                    onChange={() => remap({})}
                  />
                </label>
                <button>解析并核对</button>
              </form>
              {imported && (
                <>
                  <details>
                    <summary>手动映射 · 修改后重新解析</summary>
                    <div className="pf-row">
                      {Object.entries(fields).map(([k, title]) => (
                        <label key={k}>
                          {title}
                          <select
                            value={mapping[k] ?? -1}
                            onChange={(e) => {
                              remap({
                                ...mapping,
                                [k]: Number(e.target.value),
                              });
                              msg("映射已修改，请重新解析");
                            }}
                          >
                            <option value={-1}>忽略</option>
                            {imported.Header.map((t, i) => (
                              <option key={i} value={i}>
                                {t}
                              </option>
                            ))}
                          </select>
                        </label>
                      ))}
                    </div>
                  </details>
                  <Table
                    labels="跳过|行号|业务|时间|标的|数量|价格|金额|币种|费用|核对"
                    rows={(imported.Batch.Entries || []).map((x, i) => {
                      const n = imported.Rows[i],
                        match = list.find(
                          (e) =>
                            e.Account === x.Account &&
                            e.Source === x.Source &&
                            (x.External
                              ? x.External === e.External
                              : x.At === e.At &&
                                x.Kind === e.Kind &&
                                x.Ref === e.Ref &&
                                x.Qty === e.Qty &&
                                x.Price === e.Price),
                        );
                      return [
                        <input
                          type="checkbox"
                          checked={omitted.includes(n)}
                          onChange={() =>
                            skip(
                              omitted.includes(n)
                                ? omitted.filter((k) => k !== n)
                                : [...omitted, n],
                            )
                          }
                        />,
                        n,
                        kinds[x.Kind] || x.Kind,
                        local(x.At),
                        x.Ref,
                        x.Qty,
                        x.Price,
                        x.Amount,
                        x.Currency,
                        x.Fee,
                        imported.Issues[n] || (match ? "重复候选，需核对" : ""),
                      ];
                    })}
                  />
                  {overlap && (
                    <div role="alert">
                      <p>
                        检测到与期初重叠，请跳过重叠行或确认冲销本账户全部期初，按完整记录重建。后续流水继续参与预览。
                      </p>
                      <button
                        onClick={() =>
                          skip(
                            Array.from(
                              new Set([
                                ...omitted,
                                ...(imported.Batch.Entries || []).flatMap(
                                  (e, i) =>
                                    opening.some(
                                      (o) =>
                                        Date.parse(e.At) <= Date.parse(o.At),
                                    )
                                      ? [imported.Rows[i]]
                                      : [],
                                ),
                              ]),
                            ),
                          )
                        }
                      >
                        跳过期初及以前各行
                      </button>
                      <label>
                        <input
                          type="checkbox"
                          checked={rebuild}
                          onChange={(e) => replace(e.target.checked)}
                        />
                        冲销 {opening.length} 条期初后重建
                      </label>
                    </div>
                  )}
                  <button
                    disabled={
                      (!!overlap && !rebuild) ||
                      busy ||
                      JSON.stringify(mapping) !== JSON.stringify(imported.Map)
                    }
                    onClick={() =>
                      void guard(async () => {
                        const entries =
                          imported.Batch.Entries?.filter(
                            (_, i) => !omitted.includes(imported.Rows[i]),
                          ) || [];
                        if (
                          !entries.length ||
                          Object.keys(imported.Issues).some(
                            (n) => !omitted.includes(Number(n)),
                          )
                        )
                          throw Error("请先修复或跳过异常行");
                        if (
                          entries.some((e) =>
                            ["dividend", "split", "rights"].includes(e.Kind),
                          ) &&
                          !window.confirm(
                            "是否已核实所有公司事件的权益、方案和税费？",
                          )
                        )
                          return;
                        await submit({
                          ...imported.Batch,
                          ...(overlap && rebuild
                            ? {
                                Reverse: opening.map((o) => o.ID),
                                Reason: "以完整账单冲销原期初重建",
                              }
                            : {}),
                          Entries: entries.map((e) => ({
                            ...e,
                            Confirmed: ["dividend", "split", "rights"].includes(
                              e.Kind,
                            ),
                          })),
                        });
                      })
                    }
                  >
                    预览批次 · 跳过 {omitted.length} 行
                  </button>
                </>
              )}
            </>
          )}
          {tab === "分析" && (
            <>
              <h3>净资产与区间表现 · {base}</h3>
              <WindowPicker range={range} change={change} />
              <Performance
                range={range}
                series={series}
                positions={visible}
                accounts={accounts}
              />
              <Curve series={series} field="Equity" />
              <Curve series={series} field="Return" />
              <Curve series={series} field="Drawdown" />
              <p>
                资金加权年化收益（XIRR，实际时长 / 365 日）{" "}
                {pct(v.Money?.Rate ?? null)} {v.Money?.Reason}
              </p>
              <Table
                labels="估值时刻|净资产|分段盈亏|时间加权收益|回撤|超额收益|来源|缺口"
                rows={series.map((s) => [
                  local(s.At),
                  s.Equity,
                  s.Profit,
                  pct(s.Return),
                  pct(s.Drawdown),
                  pct(s.Relative),
                  s.Source,
                  s.Missing?.join("、"),
                ])}
              />
              <p>
                日频 × 365 · 无风险收益与最低目标均为零。波动率{" "}
                {pct(v.Risk.Volatility)} · 夏普{" "}
                {v.Risk.Sharpe?.toFixed(3) || "—"} · 索提诺{" "}
                {v.Risk.Sortino?.toFixed(3) || "—"} · {v.Risk.Reason}
              </p>
              <p>
                基准按同起点、本币价格指数计算，不含分红。缺汇率或资金流时点估值时部分指标不可用。
              </p>
              <h3>录入确认估值 · 全部账户</h3>
              <button
                disabled={!refs.length}
                onClick={() =>
                  void guard(async () => {
                    if (
                      !window.confirm(
                        "仅向行情发送以下标的，不含资产金额或账户。\n" +
                          refs.join("、"),
                      )
                    )
                      return;
                    const q = await request<typeof quotes>({ Refs: refs });
                    prices(q);
                    write(
                      Object.entries(q)
                        .map(([id, x]) => id + "=" + x.Price)
                        .join("\n"),
                    );
                    msg(
                      "已取得 " +
                        Object.keys(q).length +
                        " / " +
                        refs.length +
                        " 个同源有效报价。请核对其余价格、币种与时刻。",
                    );
                  })
                }
              >
                授权一次读取持仓自选报价
              </button>
              {Object.entries(quotes).map(([id, q]) => (
                <p key={id}>
                  {id} · {q.Price} · {q.Source} · {local(q.At)}
                </p>
              ))}
              <form onSubmit={form}>
                {timestamp}
                <label>
                  来源
                  <input name="Source" required defaultValue="人工确认" />
                </label>
                <label>
                  价格 · 每行一个标的
                  <textarea
                    value={mark}
                    placeholder="us:AAPL=200"
                    onChange={(e) => write(e.target.value)}
                  />
                </label>
                <label>
                  预计一次卖清的原币总费税 · 可留空
                  <textarea name="ExitFees" placeholder="us:AAPL=1.5" />
                </label>
                <label>
                  汇率 · 原币兑 {base}
                  <textarea name="Rates" placeholder="USD=7.2" />
                </label>
                <label>
                  价格基准
                  <input name="Benchmark" list="pf-index" />
                  <datalist id="pf-index">
                    {[
                      "沪深 300",
                      "恒生指数",
                      "标普 500",
                      "纳斯达克",
                      "BTC",
                    ].map((x) => (
                      <option key={x}>{x}</option>
                    ))}
                  </datalist>
                </label>
                <label>
                  基准点位
                  <input name="Index" />
                </label>
                <button>预览估值</button>
              </form>
            </>
          )}
          {tab === "对账" && (
            <>
              <h3>与对账单逐项核对</h3>
              <form
                onSubmit={(ev) => {
                  ev.preventDefault();
                  const f = values(ev.currentTarget);
                  const c = Object.values(v.Projection!.Cash).find(
                    (x) => x.Account === f.Account && x.Currency === f.Currency,
                  );
                  const pos = positions.find(
                    (x) =>
                      x.Account === f.Account &&
                      x.Currency === f.Currency &&
                      x.Ref === f.Ref &&
                      x.Side === f.Side,
                  );
                  try {
                    diff(
                      [
                        "余额 " + delta(c?.Balance, f.Balance),
                        "费用 " + delta(c?.Fee, f.Fee),
                        "数量 " + delta(pos?.Qty, f.Qty),
                        "成本 " +
                          delta(pos?.Unknown ? undefined : pos?.Cost, f.Cost),
                      ].join(" · "),
                    );
                  } catch {
                    msg("请核对十进制格式");
                  }
                }}
              >
                {account}
                {currency}
                <label>
                  标的
                  <input name="Ref" />
                </label>
                <label>
                  方向
                  <select name="Side">
                    <option value="">现货</option>
                    <option value="long">多</option>
                    <option value="short">空</option>
                  </select>
                </label>
                {["Balance", "Fee", "Qty", "Cost"].map((k, i) => (
                  <label key={k}>
                    {["余额", "累计费用", "数量", "剩余成本"][i]}
                    <input name={k} />
                  </label>
                ))}
                <button>计算差额</button>
              </form>
              <p>账本减对账单，差异不会自动填平。{comparison}</p>
            </>
          )}
          {tab === "隐私" && (
            <>
              <h3>授权与备份</h3>
              <p>
                资产加密同步{v.Sync ? "已开启" : "已关闭"}
                ，在设置的同步模块中单独选择。账本、备注和截图不进入普通笔记、模型或推送。
              </p>
              <label>
                <input
                  type="checkbox"
                  checked={v.Backup}
                  onChange={(e) => {
                    const on = e.target.checked;
                    if (
                      !on ||
                      window.confirm(
                        "之后的加密整机备份将包含真实账户、凭证和附件，是否允许？",
                      )
                    )
                      void load({ Backup: on });
                  }}
                />
                允许本机加密整机备份包含真实账本和截图
              </label>
            </>
          )}
        </section>
      )}
    </>
  );
}
/** 输入账本值与对账单文本，返回十八位定点差额。缺数保留未知，格式不合法抛错。 */
function delta(a: string | undefined, b: string) {
  if (!a || !b) return "待补";
  /** 输入十进制文本，返回放大到相同小数位的整数，非法文本拒绝。 */
  function fixed(s: string) {
    if (!/^-?\d{1,24}(\.\d{1,18})?$/.test(s)) throw Error("数值无效");
    const [n, f = ""] = s.split(".");
    return BigInt(n + f.padEnd(18, "0"));
  }
  const d = fixed(a) - fixed(b),
    s = (d < 0n ? -d : d).toString().padStart(19, "0");
  return (
    (d < 0n ? "-" : "") +
    s.slice(0, -18) +
    "." +
    s.slice(-18).replace(/0+$/, "").padEnd(1, "0")
  );
}
/** 输入确认后的序列与指标，返回折线。缺少估值时断开路径，不补休市点。 */
function Curve({
  series,
  field,
}: {
  series: Valuation[];
  field: "Equity" | "Return" | "Drawdown";
}) {
  const values = series.map((x) => (x[field] === "" ? NaN : Number(x[field]))),
    valid = values.filter(Number.isFinite);
  if (valid.length < 2) return null;
  const lo = Math.min(...valid),
    hi = Math.max(...valid);
  const path = values
    .map((x, i) =>
      Number.isFinite(x)
        ? (Number.isFinite(values[i - 1]) ? "L" : "M") +
          ((i * 596) / (values.length - 1) + 2) +
          " " +
          (98 - (96 * (x - lo)) / (hi - lo || 1))
        : "",
    )
    .join(" ");
  return (
    <figure>
      <figcaption>
        {field === "Equity"
          ? "净资产"
          : field === "Return"
            ? "累计时间加权收益"
            : "回撤"}{" "}
        · {valid.length} 个估值点
      </figcaption>
      <svg role="img" viewBox="0 0 600 100">
        <path d={path} stroke="currentColor" strokeWidth="2" fill="none" />
      </svg>
    </figure>
  );
}

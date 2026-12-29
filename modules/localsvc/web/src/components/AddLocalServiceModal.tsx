import { useEffect, useMemo, useState, useRef } from "react";
import { PathPickButton } from '../runtime'
import {
  Activity,
  ArrowLeft,
  Check,
  ChevronRight,
  Info,
  Link2,
  Loader2,
  RefreshCw,
  Search,
  Terminal,
  X,
} from "lucide-react";
import { api, formatBytes } from '../runtime'
import { EnvVarsEditor } from '../runtime'
import { useFormGuard } from '../runtime'
import type { EnvVar } from '../runtime'
import { localApi } from "../api";
import { CandidateAbout } from "./ServiceAboutPanel";
import {
  btnPrimary,
  btnSecondary,
  KIND_META,
  KindTag,
  StateBadge,
} from "../shared";
import type {
  DiscoverResponse,
  LocalCandidate,
  LocalCapabilities,
  LocalKind,
  LocalMatchRule,
  LocalServiceSpec,
  LocalSnapshot,
} from "../types";
import { useFocusTrap } from '../runtime'

type Mode = "discover" | "process" | "attach";

interface FormState {
  kind: LocalKind;
  ref: string;
  scope: "" | "system" | "user";
  name: string;
  group_name: string;
  notes: string;
  configPaths: string;
  spec: LocalServiceSpec;
  env_vars: EnvVar[];
}

const emptyForm = (kind: LocalKind): FormState => ({
  kind,
  ref: "",
  scope: "",
  name: "",
  group_name: "",
  notes: "",
  configPaths: "",
  spec:
    kind === "process"
      ? { restart: "on-failure", autostart: false }
      : kind === "attach"
        ? { match: {} }
        : {},
  env_vars: [],
});

function formFromCandidate(c: LocalCandidate): FormState {
  const f = emptyForm(c.kind);
  f.ref = c.ref;
  f.scope = c.scope || "";
  f.name = c.name;
  f.configPaths = (c.config_paths || []).join("\n");
  if (c.engine) f.spec.engine = c.engine;
  if (c.kind === "attach") f.spec.match = c.match || {};
  return f;
}

function formFromService(s: LocalSnapshot): FormState {
  return {
    kind: s.kind,
    ref: s.ref,
    scope: s.scope,
    name: s.name,
    group_name: s.group_name,
    notes: s.notes,
    configPaths: s.config_paths.join("\n"),
    spec: { ...s.spec, match: s.spec.match ? { ...s.spec.match } : undefined },
    env_vars: s.env_vars || [],
  };
}

interface Props {
  open: boolean;
  prefill: LocalCandidate | null;
  edit: LocalSnapshot | null;
  caps: LocalCapabilities | null;
  onClose: () => void;
  onSaved: (snap: LocalSnapshot, created: boolean) => void;
}

/** 接收 Props 类型弹窗参数，返回新增或编辑表单。保存失败保留表单和原始版本，等待用户关闭或重新加载。 */
export function AddLocalServiceModal({
  open,
  prefill,
  edit,
  caps,
  onClose,
  onSaved,
}: Props) {
  const [mode, setMode] = useState<Mode>("discover");
  const [form, setForm] = useState<FormState | null>(null);
  const [saving, setSaving] = useState(false);
  const [err, setErr] = useState("");

  const guard = useFormGuard(open, onClose);
  const layerRef = useRef<HTMLDivElement | null>(null);
  useFocusTrap(layerRef, open);

  useEffect(() => {
    if (!open) return;
    setErr("");
    setSaving(false);
    if (edit) {
      setForm(formFromService(edit));
      setMode(
        edit.kind === "process"
          ? "process"
          : edit.kind === "attach"
            ? "attach"
            : "discover",
      );
    } else if (prefill) {
      setForm(formFromCandidate(prefill));
      setMode(prefill.kind === "attach" ? "attach" : "discover");
    } else {
      setForm(null);
      setMode("discover");
    }
  }, [open, prefill, edit]);

  if (!open) return null;

  const switchMode = (m: Mode) => {
    setMode(m);
    setErr("");
    setForm(m === "discover" ? null : emptyForm(m));
  };

  /** 无参数，提交表单打开时的服务版本，返回完成状态。冲突或目标失效时保留输入并显示错误。 */
  const save = async () => {
    if (!form) return;
    setSaving(true);
    setErr("");
    const body = {
      kind: form.kind,
      ref: form.ref,
      scope: form.scope,
      name: form.name.trim(),
      group_name: form.group_name.trim(),
      notes: form.notes,
      config_paths: form.configPaths
        .split("\n")
        .map((s) => s.trim())
        .filter(Boolean),
      spec: form.spec,
      env_vars: form.env_vars.filter((kv) => kv.key.trim()),
      // 编辑保留原排序和版本，避免旧表单重建已解除的关联。创建时由服务端独立核对新目标。
      sort_order: edit?.sort_order ?? 0,
      updated_at: edit?.updated_at,
      project_id: edit?.project_id || "",
    };
    try {
      const snap = edit
        ? await localApi.update(edit.id, body)
        : await localApi.create(body);
      onSaved(snap, !edit);
    } catch (e: any) {
      setErr(e.message);
    } finally {
      setSaving(false);
    }
  };

  const title = edit ? `编辑纳管信息 · ${edit.name}` : "纳管本机服务";

  return (
    <div
      ref={layerRef}
      className="ui-overlay fixed inset-0 z-[60] flex items-center justify-center p-4"
      // mousedown, not click: a text selection dragged out of the dialog ends with a click on the backdrop.
      onMouseDown={(e) => e.target === e.currentTarget && guard.requestClose()}
      {...guard.formProps}
    >
      <div
        role="dialog"
        aria-modal="true"
        aria-label={title}
        className="flex max-h-[92dvh] w-full max-w-3xl flex-col overflow-hidden rounded-lg border border-hairline bg-canvas shadow-2xl sm:max-h-[88dvh]"
      >
        <div className="flex items-center justify-between border-b border-hairline-soft px-4 py-3 sm:px-5 sm:py-3.5">
          <div className="font-semibold text-ink">{title}</div>
          <button
            onClick={onClose}
            className="rounded p-1 text-muted hover:bg-surface-strong hover:text-ink"
           aria-label="关闭">
            <X className="h-4 w-4" />
          </button>
        </div>

        {!edit && (
          <div className="no-scrollbar flex gap-1 overflow-x-auto border-b border-hairline-soft px-4 pt-2 sm:px-5">
            <ModeTab
              active={mode === "discover"}
              onClick={() => switchMode("discover")}
              icon={Search}
              label="搜索已安装"
            />
            <ModeTab
              active={mode === "process"}
              onClick={() => switchMode("process")}
              icon={Terminal}
              label="自定义进程"
            />
            <ModeTab
              active={mode === "attach"}
              onClick={() => switchMode("attach")}
              icon={Link2}
              label="绑定运行中进程"
            />
          </div>
        )}

        <div className="min-h-0 flex-1 overflow-y-auto p-5">
          {mode === "discover" && !form && (
            <DiscoverPicker
              caps={caps}
              onPick={(c) => setForm(formFromCandidate(c))}
            />
          )}
          {form && (
            <ServiceForm
              form={form}
              setForm={setForm}
              editing={Boolean(edit)}
              onBack={
                mode === "discover" && !edit && !prefill
                  ? () => setForm(null)
                  : undefined
              }
            />
          )}
        </div>

        {form && (
          <div className="flex items-center justify-between gap-3 border-t border-hairline-soft px-5 py-3">
            <div className="min-w-0 truncate text-xs text-tone-error">{err}</div>
            <div className="flex shrink-0 gap-2">
              <button onClick={onClose} className={btnSecondary}>
                取消
              </button>
              <button disabled={saving} onClick={save} className={btnPrimary}>
                {saving ? (
                  <Loader2 className="h-3.5 w-3.5 animate-spin" />
                ) : (
                  <Check className="h-3.5 w-3.5" />
                )}
                {edit ? "保存" : "确认纳管"}
              </button>
            </div>
          </div>
        )}
      </div>
    </div>
  );
}

function ModeTab({
  active,
  onClick,
  icon: Icon,
  label,
}: {
  active: boolean;
  onClick: () => void;
  icon: any;
  label: string;
}) {
  return (
    <button
      type="button"
      onClick={onClick}
      className={`flex items-center gap-1.5 rounded-t-lg border-b-2 px-3 py-2 text-xs font-medium transition ${
        active
          ? "border-teal-400 text-teal-200"
          : "border-transparent text-muted hover:text-ink"
      }`}
    >
      <Icon className="h-3.5 w-3.5" /> {label}
    </button>
  );
}

function useDiscover(q: string, kind: string, minLen = 0) {
  const [res, setRes] = useState<DiscoverResponse | null>(null);
  const [loading, setLoading] = useState(false);
  const [nonce, setNonce] = useState(0);
  useEffect(() => {
    if (q.trim().length < minLen) {
      setRes(null);
      return;
    }
    const ctrl = new AbortController();
    setLoading(true);
    const t = setTimeout(() => {
      const params = new URLSearchParams({ q: q.trim() });
      if (kind) params.set("kind", kind);
      if (nonce) params.set("refresh", "1");
      api<DiscoverResponse>(`/api/local/discover?${params}`, {
        signal: ctrl.signal,
      })
        .then(setRes)
        .catch(() => {})
        .finally(() => {
          if (!ctrl.signal.aborted) setLoading(false);
        });
    }, 250);
    return () => {
      ctrl.abort();
      clearTimeout(t);
    };
  }, [q, kind, nonce, minLen]);
  return { res, loading, reload: () => setNonce((n) => n + 1) };
}

function DiscoverPicker({
  caps,
  onPick,
}: {
  caps: LocalCapabilities | null;
  onPick: (c: LocalCandidate) => void;
}) {
  const [q, setQ] = useState("");
  const kinds = useMemo(
    () =>
      (caps?.providers || [])
        .filter(
          (p) => p.available && p.kind !== "process" && p.kind !== "attach",
        )
        .map((p) => p.kind),
    [caps],
  );
  const [kind, setKind] = useState<string>("");
  const running = kind === "attach";
  const { res, loading, reload } = useDiscover(q, kind);
  const [openKey, setOpenKey] = useState("");
  const list = (res?.candidates || []).filter((c) =>
    running ? c.kind === "attach" : c.kind !== "attach",
  );

  return (
    <div className="space-y-3">
      <div className="flex gap-2">
        <div className="relative flex-1">
          <Search className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted" />
          <input
            autoFocus
            value={q}
            onChange={(e) => setQ(e.target.value)}
            placeholder={
              running
                ? "过滤进程名、命令行，或输入端口号，如 node、uvicorn、8080"
                : "搜索服务名，如 nginx、postgres、redis、docker…"
            }
            className="ui-input pl-8"
          />
        </div>
        <button onClick={reload} title="重新扫描" className={btnSecondary}>
          {loading ? (
            <Loader2 className="h-3.5 w-3.5 animate-spin" />
          ) : (
            <RefreshCw className="h-3.5 w-3.5" />
          )}
        </button>
      </div>
      <div className="flex flex-wrap gap-1.5">
        <Chip active={kind === ""} onClick={() => setKind("")} label="全部" />
        {kinds.map((k) => (
          <Chip
            key={k}
            active={kind === k}
            onClick={() => setKind(k)}
            label={KIND_META[k]?.label || k}
          />
        ))}
        <span className="mx-0.5 w-px self-stretch bg-surface-strong" />
        <Chip
          active={running}
          onClick={() => setKind(running ? "" : "attach")}
          label="运行中进程"
          icon={Activity}
        />
      </div>
      {running && (
        <div className="text-[12px] text-muted">
          监听端口的进程排在前面，其余按内存占用排序；同名进程合并显示。选中后按进程名绑定，可在下一步改为按端口或命令行匹配。
        </div>
      )}
      {res &&
        Object.keys(res.errors).filter((k) => k !== "attach").length > 0 && (
          <div className="space-y-1 rounded-lg border border-hairline bg-tone-warn-soft px-3 py-2 text-[12px] text-tone-warn">
            {Object.entries(res.errors)
              .filter(([k]) => k !== "attach")
              .map(([k, v]) => (
                <div key={k}>
                  <span className="font-semibold">
                    {KIND_META[k as LocalKind]?.label || k}：
                  </span>
                  {v}
                </div>
              ))}
          </div>
        )}
      <div className="divide-y divide-hairline-soft overflow-hidden rounded-lg border border-hairline-soft">
        {list.length === 0 ? (
          <div className="py-10 text-center text-xs text-muted">
            {loading
              ? running
                ? "正在读取运行中的进程…"
                : "正在扫描本机已安装的服务…"
              : running
                ? "没有匹配的运行中进程"
                : "没有找到匹配的服务"}
          </div>
        ) : (
          list.slice(0, 200).map((c) => {
            const k =
              c.kind === "attach"
                ? `p-${c.name}-${c.pid}-${c.match?.port || ""}`
                : `${c.kind}-${c.scope}-${c.ref}`;
            const isOpen = openKey === k;
            const toggle = () => setOpenKey(isOpen ? "" : k);
            return (
              <div key={k} className={isOpen ? "bg-surface-strong/40" : ""}>
                {c.kind === "attach" ? (
                  <RunningProcRow
                    c={c}
                    open={isOpen}
                    onToggle={toggle}
                    onPick={() => onPick(c)}
                  />
                ) : (
                  <div
                    onClick={toggle}
                    title="点击查看服务简介"
                    className="flex cursor-pointer items-center justify-between gap-3 px-3.5 py-2.5 hover:bg-surface-strong"
                  >
                    <div className="flex min-w-0 items-start gap-1.5">
                      <ExpandIcon open={isOpen} />
                      <div className="min-w-0">
                        <div className="flex items-center gap-2">
                          <span className="truncate text-xs font-medium text-ink">
                            {c.name}
                          </span>
                          <KindTag kind={c.kind} scope={c.scope} />
                          {c.state && <StateBadge state={c.state} />}
                          {c.enabled && (
                            <span className="text-[11px] text-muted">
                              {c.enabled}
                            </span>
                          )}
                        </div>
                        {c.description && (
                          <div className="mt-0.5 truncate text-[12px] text-muted">
                            {c.description}
                          </div>
                        )}
                      </div>
                    </div>
                    {c.managed_id ? (
                      <span className="shrink-0 text-[12px] text-muted">
                        已纳管
                      </span>
                    ) : (
                      <button
                        onClick={(e) => {
                          e.stopPropagation();
                          onPick(c);
                        }}
                        className={btnSecondary}
                      >
                        纳管
                      </button>
                    )}
                  </div>
                )}
                {isOpen && <CandidateAbout c={c} />}
              </div>
            );
          })
        )}
      </div>
    </div>
  );
}

function ExpandIcon({ open }: { open: boolean }) {
  return (
    <ChevronRight
      className={`mt-0.5 h-3.5 w-3.5 shrink-0 text-muted transition-transform ${open ? "rotate-90" : ""}`}
    />
  );
}

function RunningProcRow({
  c,
  open,
  onToggle,
  onPick,
}: {
  c: LocalCandidate;
  open: boolean;
  onToggle: () => void;
  onPick: () => void;
}) {
  return (
    <div
      onClick={onToggle}
      title="点击查看进程简介"
      className="flex cursor-pointer items-center justify-between gap-3 px-3.5 py-2.5 hover:bg-surface-strong"
    >
      <div className="flex min-w-0 items-start gap-1.5">
        <ExpandIcon open={open} />
        <div className="min-w-0">
          <div className="flex flex-wrap items-center gap-x-2 gap-y-0.5">
            <span className="truncate text-xs font-medium text-ink">
              {c.name}
            </span>
            <span className="font-mono text-[11px] text-muted">
              pid {c.pid}
              {c.procs && c.procs > 1 ? ` · ${c.procs} 个进程` : ""}
            </span>
            {(c.ports || []).slice(0, 4).map((p) => (
              <span
                key={p}
                className="rounded bg-tone-info-soft px-1 font-mono text-[11px] text-tone-info"
              >
                :{p}
              </span>
            ))}
            {(c.ports?.length || 0) > 4 && (
              <span className="text-[11px] text-muted">
                +{(c.ports?.length || 0) - 4}
              </span>
            )}
            {!!c.rss && (
              <span className="font-mono text-[11px] text-muted">
                {formatBytes(c.rss)}
              </span>
            )}
            {c.user && (
              <span className="text-[11px] text-muted">{c.user}</span>
            )}
          </div>
          {c.description && (
            <div
              className="mt-0.5 truncate font-mono text-[11px] text-muted"
              title={c.description}
            >
              {c.description}
            </div>
          )}
        </div>
      </div>
      <button
        onClick={(e) => {
          e.stopPropagation();
          onPick();
        }}
        className={btnSecondary}
      >
        <Link2 className="h-3.5 w-3.5" />
        绑定
      </button>
    </div>
  );
}

function Chip({
  active,
  onClick,
  label,
  icon: Icon,
}: {
  active: boolean;
  onClick: () => void;
  label: string;
  icon?: any;
}) {
  return (
    <button
      type="button"
      onClick={onClick}
      className={`flex items-center gap-1 rounded-full px-2.5 py-1 text-[12px] transition ${
        active
          ? "bg-teal-500/20 text-teal-200 ring-1 ring-inset ring-teal-500/40"
          : "bg-surface-strong text-muted hover:text-ink"
      }`}
    >
      {Icon && <Icon className="h-3 w-3" />}
      {label}
    </button>
  );
}

function Field({
  label,
  hint,
  children,
}: {
  label: string;
  hint?: string;
  children: React.ReactNode;
}) {
  return (
    <label className="block space-y-1">
      <span className="ui-label">{label}</span>
      {children}
      {hint && (
        <span className="block text-[11px] leading-relaxed text-muted">
          {hint}
        </span>
      )}
    </label>
  );
}

function ServiceForm({
  form,
  setForm,
  editing,
  onBack,
}: {
  form: FormState;
  setForm: (f: FormState) => void;
  editing: boolean;
  onBack?: () => void;
}) {
  const set = (patch: Partial<FormState>) => setForm({ ...form, ...patch });
  const setSpec = (patch: Partial<LocalServiceSpec>) =>
    setForm({ ...form, spec: { ...form.spec, ...patch } });
  const setMatch = (patch: Partial<LocalMatchRule>) =>
    setSpec({ match: { ...(form.spec.match || {}), ...patch } });
  const isSystem =
    form.kind === "systemd" ||
    form.kind === "launchd" ||
    form.kind === "brew" ||
    form.kind === "docker";

  return (
    <div className="space-y-4">
      {onBack && (
        <button
          onClick={onBack}
          className="inline-flex items-center gap-1 text-xs text-muted hover:text-ink"
        >
          <ArrowLeft className="h-3.5 w-3.5" /> 返回搜索结果
        </button>
      )}

      {isSystem && (
        <div className="flex items-center gap-2 rounded-lg border border-hairline-soft bg-surface px-3 py-2.5">
          <KindTag kind={form.kind} scope={form.scope} />
          <span className="truncate font-mono text-xs text-ink">
            {form.ref}
          </span>
          {editing && (
            <span className="ml-auto text-[11px] text-muted">
              类型与标识不可修改
            </span>
          )}
        </div>
      )}

      <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
        <Field label="显示名称">
          <input
            value={form.name}
            onChange={(e) => set({ name: e.target.value })}
            placeholder={form.ref || "例如：本地 API 服务"}
            className="ui-input"
          />
        </Field>
        <Field label="分组">
          <input
            value={form.group_name}
            onChange={(e) => set({ group_name: e.target.value })}
            placeholder="默认分组"
            className="ui-input"
          />
        </Field>
      </div>

      {form.kind === "attach" && (
        <AttachMatchFields
          match={form.spec.match || {}}
          setMatch={setMatch}
          onPickName={(n) => !form.name && set({ name: n })}
        />
      )}

      {(form.kind === "process" || form.kind === "attach") && (
        <div className="space-y-3 rounded-lg border border-hairline-soft p-3.5">
          {form.kind === "process" && (
            <Field
              label="构建命令（可选）"
              hint="「重新构建并重启」时先在工作目录执行；异常重启与开机启动直接运行已有产物。"
            >
              <input
                value={form.spec.build || ""}
                onChange={(e) => setSpec({ build: e.target.value })}
                placeholder="例如：make build"
                className="ui-input font-mono"
              />
            </Field>
          )}
          <Field
            label={form.kind === "process" ? "启动命令" : "启动命令（可选）"}
            hint="通过 /bin/sh -c 执行，支持管道、&& 与 $VAR；进程在独立进程组中运行，面板重启后会自动重新接管。"
          >
            <textarea
              value={form.spec.command || ""}
              onChange={(e) => setSpec({ command: e.target.value })}
              rows={2}
              placeholder="例如：python3 -m http.server 8077"
              className="ui-textarea font-mono"
            />
          </Field>
          <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
            <Field label="工作目录">
              <input
                value={form.spec.cwd || ""}
                onChange={(e) => setSpec({ cwd: e.target.value })}
                placeholder="~ (默认用户主目录)"
                className="ui-input font-mono"
              />
            </Field>
            <Field label="重启策略">
              <select
                value={form.spec.restart || "never"}
                onChange={(e) =>
                  setSpec({
                    restart: e.target.value as LocalServiceSpec["restart"],
                  })
                }
                className="ui-select"
              >
                <option value="never">不自动重启</option>
                <option value="on-failure">异常退出时重启</option>
                <option value="always">总是重启</option>
              </select>
            </Field>
            {form.kind === "process" && (
              <Field label="面板启动时">
                <label className="flex h-9 items-center gap-2 text-xs text-body">
                  <input
                    type="checkbox"
                    checked={Boolean(form.spec.autostart)}
                    onChange={(e) => setSpec({ autostart: e.target.checked })}
                    className=""
                  />
                  自动拉起
                </label>
              </Field>
            )}
          </div>
          <EnvVarsEditor
            title="环境变量"
            subtitle="在继承面板环境的基础上追加，加密存储"
            value={form.env_vars}
            onChange={(v: EnvVar[]) => set({ env_vars: v })}
          />
        </div>
      )}

      {(form.kind === "attach" ||
        form.kind === "launchd" ||
        form.kind === "brew" ||
        form.kind === "process") && (
        <Field
          label="额外日志文件（可选）"
          hint="会与自动识别的日志一起实时追踪（tail -F）"
        >
          <div className="flex gap-2">
            <input
              value={form.spec.log_path || ""}
              onChange={(e) => setSpec({ log_path: e.target.value })}
              placeholder="/var/log/app.log"
              className="ui-input font-mono"
            />
            <PathPickButton title="选择日志文件" current={form.spec.log_path} onPick={(p: string) => setSpec({ log_path: p })} />
          </div>
        </Field>
      )}

      <Field
        label="配置文件"
        hint="每行一个绝对路径（支持 ~/）。只有登记过的文件和自动识别的文件可以在面板中编辑。"
      >
        <textarea
          value={form.configPaths}
          onChange={(e) => set({ configPaths: e.target.value })}
          rows={3}
          placeholder="/etc/nginx/nginx.conf"
          className="ui-textarea font-mono"
        />
        <PathPickButton
          title="添加配置文件"
          className="ui-btn mt-2"
          onPick={(p: string) => set({ configPaths: form.configPaths.trim() ? `${form.configPaths.trimEnd()}\n${p}` : p })}
        />
      </Field>

      <Field label="备注">
        <input
          value={form.notes}
          onChange={(e) => set({ notes: e.target.value })}
          className="ui-input"
        />
      </Field>
    </div>
  );
}

function AttachMatchFields({
  match,
  setMatch,
  onPickName,
}: {
  match: LocalMatchRule;
  setMatch: (m: Partial<LocalMatchRule>) => void;
  onPickName: (n: string) => void;
}) {
  const [q, setQ] = useState("");
  const { res, loading } = useDiscover(q, "attach", 1);
  const [infoKey, setInfoKey] = useState("");
  const num = (v: string) => (v.trim() ? Number(v) || 0 : undefined);

  return (
    <div className="space-y-3 rounded-lg border border-hairline-soft p-3.5">
      <Field
        label="查找运行中的进程"
        hint="输入进程名、命令行片段或端口号，选择后自动填入匹配条件"
      >
        <div className="relative">
          <Search className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted" />
          <input
            value={q}
            onChange={(e) => setQ(e.target.value)}
            placeholder="例如：node、uvicorn、8080"
            className="ui-input pl-8"
          />
          {loading && (
            <Loader2 className="absolute right-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 animate-spin text-muted" />
          )}
        </div>
      </Field>
      {res && res.candidates.length > 0 && (
        <div className="max-h-72 divide-y divide-hairline-soft overflow-y-auto rounded-lg border border-hairline-soft">
          {res.candidates.map((c, i) => {
            const k = `${c.pid}-${i}`;
            return (
              <div key={k}>
                <div className="flex items-center hover:bg-surface-strong">
                  <button
                    type="button"
                    onClick={() => {
                      setMatch({
                        pid: undefined,
                        name: undefined,
                        port: undefined,
                        cmdline_regex: undefined,
                        ...(c.match || {}),
                      });
                      onPickName(c.name);
                    }}
                    className="flex min-w-0 flex-1 items-center justify-between gap-3 py-2 pl-3 text-left"
                  >
                    <div className="min-w-0">
                      <div className="text-xs font-medium text-ink">
                        {c.name}{" "}
                        <span className="font-mono text-[11px] text-muted">
                          pid {c.pid}
                        </span>
                      </div>
                      <div className="truncate font-mono text-[11px] text-muted">
                        {c.description}
                      </div>
                    </div>
                    <span className="shrink-0 font-mono text-[11px] text-tone-ok">
                      {c.match?.port
                        ? `port=${c.match.port}`
                        : `name=${c.match?.name}`}
                    </span>
                  </button>
                  <button
                    type="button"
                    title="查看进程简介"
                    onClick={() => setInfoKey(infoKey === k ? "" : k)}
                    className={`mx-2 flex shrink-0 items-center gap-0.5 rounded px-1.5 py-0.5 text-[11px] ${infoKey === k ? "bg-teal-500/15 text-teal-200" : "text-muted hover:bg-surface-strong hover:text-ink"}`}
                  >
                    <Info className="h-3 w-3" />
                    简介
                  </button>
                </div>
                {infoKey === k && <CandidateAbout c={c} />}
              </div>
            );
          })}
        </div>
      )}
      <div className="grid grid-cols-2 gap-3 sm:grid-cols-4">
        <Field label="进程名">
          <input
            value={match.name || ""}
            onChange={(e) => setMatch({ name: e.target.value || undefined })}
            className="ui-input font-mono"
          />
        </Field>
        <Field label="监听端口">
          <input
            value={match.port ?? ""}
            onChange={(e) => setMatch({ port: num(e.target.value) })}
            className="ui-input font-mono"
          />
        </Field>
        <Field label="PID">
          <input
            value={match.pid ?? ""}
            onChange={(e) => setMatch({ pid: num(e.target.value) })}
            className="ui-input font-mono"
          />
        </Field>
        <Field label="命令行正则">
          <input
            value={match.cmdline_regex || ""}
            onChange={(e) =>
              setMatch({ cmdline_regex: e.target.value || undefined })
            }
            className="ui-input font-mono"
          />
        </Field>
      </div>
      <div className="text-[11px] text-muted">
        所有填写的条件需同时满足。PID 重启后会变化，长期使用建议按进程名 / 端口
        / 命令行匹配。
      </div>
    </div>
  );
}

// Rebuilds web/src/modules/notes/diagram/libraries/community/*.json from the MIT-licensed
// Excalidraw community libraries (https://libraries.excalidraw.com).
//   node scripts/build-diagram-libraries.mjs [dir with downloaded .excalidrawlib files]
import { mkdirSync, readFileSync, writeFileSync, existsSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

const OUT = join(dirname(fileURLToPath(import.meta.url)), "../web/src/modules/notes/diagram/libraries/community");
const CACHE = process.argv[2];

// file name → source library. names are our Chinese item names in order (null skips an item); the
// original name stays searchable as a keyword.
const LIBRARIES = {
  "system-design": { src: "rohanp/system-design", names: ["方框", "应用服务器", "多实例服务器", "服务器", "多实例", "圆柱", "关系型数据库", "对象存储", "冷存储", "文档数据库", "列式数据库", "图数据库", "堆栈存储", "键值缓存", "认证与 IAM", "DNS", "负载均衡", "消息队列", "数据管道", "云", "CDN", "归档存储", "移动端", "Web 应用"] },
  "arch-components": { src: "anna-pastushko/architecture-diagram-components", names: ["Slack", "Docker", "GitHub", "VPC", "私有子网", "公有子网", "用户", "用户群", "设备", "服务器", "邮件"] },
  c4: { src: "dmitry-burnyshev/c4-architecture", names: ["C4 全部元素", "人员", "Web 应用", "移动应用", "组件", "系统", "外部系统", "数据库", "分组", "关系"] },
  "it-icons": { src: "mateuszbaransanok/it-icons", names: ["文档", "图片", "文件夹", "邮件", "声音", "视频", "麦克风", "摄像机", "扬声器", "模型", "网络", "互联网", "用户", "主页", "饼图", "柱状图", "防火墙", "云", "数据库", "磁盘", "服务器", "主机", "设备", "打印机", "设置", "密钥", "是", "否", "事件", "消息事件", "定时事件", "条件事件", "链接事件", "信号事件", "错误事件", "升级事件", "补偿事件", "取消事件", "多重事件", "并行多重事件", "网关", "排他网关", "包容网关", "并行网关", "注释", "区块", "生命线", "泳池"] },
  "software-logos": { src: "drwnio/drwnio", names: ["归档", "数据库", "Docker", "JSON", "Kubernetes", "Redis", "Nginx", "RabbitMQ", "微服务 / 芯片", "用户", "负载均衡", "代码", "PostgreSQL", "GitHub", "服务器", "Python", "浏览器", "DNS"] },
  kubernetes: { src: "boemska-nik/kubernetes-icons" },
  aws: { src: "childishgirl/aws-architecture-icons" },
  "uml-er": { src: "BjoernKW/UML-ER-library", names: ["类 / 实体表", "圆角实体表", "状态", "对象", "同步消息", "聚合", "组合", "继承", null, "一对多", "零或多", "一对一", "零或一", "0..1", "1..n", "n..m", "用例", "参与者", "起始消息", "生命线", "圆角生命线"] },
  "uml-activity": { src: "https-github-com-papacrispy/uml-library-activity-diagram", names: ["初始节点", "结束节点", "流终止", "动作", "对象节点", "判断 / 合并", "带条件判断", "分叉 / 汇合", "扩展区出入口", "«iterative» 迭代", "«parallel» 并行", "«stream» 流", "扩展区域", "区域", "注释", "泳道"] },
  "uml-component": { src: "jordangeurtsen/uml-component-diagram", names: ["依赖", "端口", "提供的接口", "需要的接口", "子系统", "组件"] },
  "uml-deployment": { src: "jordangeurtsen/uml-deployment-diagram", names: ["部署视图边框", "模式", "制品", "模式图标", "制品图标", "操作系统节点", "执行环境节点", "公开的接口"] },
  "flow-symbols": { src: "finfin/flow-chart-symbols", names: ["跨页连接符", "连接符", "延迟", "准备 / 初始化", "数据库", "或", "与", "输入 / 输出", "预定义流程", "手动输入", "多文档", "文档", "判断", "处理", "开始 / 结束"] },
  "flow-decision": { src: "aretecode/decision-flow-control", names: ["从右进，是上否下", "从左进，是上否下", "从上进，左是右否", "从上进，左否右是", "从左进，上否下是", "从左进，上是下否", "从上进，斜向分支", "从下进，斜向分支"] },
  bpmn: { src: "fraoustin/bpmn", names: ["任务", "泳道", "顺序流", "折线顺序流", "开始事件", "结束事件", "终止结束事件", "中间抛出事件", "消息开始事件", "消息中间捕获事件", "消息中间抛出事件", "消息结束事件", "定时开始事件", "定时中间捕获事件", "条件开始事件", "条件中间捕获事件", "信号开始事件", "信号中间捕获事件", "信号中间抛出事件", "信号结束事件", "链接中间捕获事件", "链接中间抛出事件", "升级中间抛出事件", "升级结束事件", "补偿中间抛出事件", "补偿结束事件", "错误结束事件", "并行网关", "排他网关", "包容网关", "复杂网关", "事件网关", "数据对象", "数据存储"] },
  "data-flow": { src: "wmartzh/data-flow", names: ["处理", "带编号处理", "数据存储", "外部实体"] },
};

// Fields Excalidraw fills in by itself when it restores an element.
const DROP = new Set(["version", "versionNonce", "updated", "isDeleted", "index", "customData", "link", "baseline", "rawText"]);

const round = (v) =>
  typeof v === "number" ? Math.round(v * 100) / 100 : Array.isArray(v) ? v.map(round) : v && typeof v === "object" ? Object.fromEntries(Object.entries(v).map(([k, x]) => [k, round(x)])) : v;

// Values restoreElements() fills in when the field is missing.
const DEFAULTS = { strokeStyle: "solid", opacity: 100, angle: 0, backgroundColor: "transparent" };

function compact(el) {
  const out = {};
  for (const [k, v] of Object.entries(el)) {
    if (DROP.has(k) || v === null || v === false || v === DEFAULTS[k] || (Array.isArray(v) && !v.length)) continue;
    if (k === "originalText" && v === el.text) continue;
    out[k] = k === "seed" || k === "lineHeight" ? v : round(v);
  }
  return out;
}

// Random 21-character element and group ids → short ones, unique within the item (inserting makes new ids).
function shortIds(elements) {
  const ids = new Map();
  for (const el of elements) for (const id of [el.id, ...(el.groupIds || [])]) if (!ids.has(id)) ids.set(id, ids.size.toString(36));
  const ref = (id) => ids.get(id) ?? id;
  return elements.map((el) => {
    const out = { ...el, id: ref(el.id) };
    for (const k of ["containerId", "frameId"]) if (el[k]) out[k] = ref(el[k]);
    if (el.groupIds) out.groupIds = el.groupIds.map(ref);
    if (el.boundElements) out.boundElements = el.boundElements.map((b) => ({ ...b, id: ref(b.id) }));
    for (const k of ["startBinding", "endBinding"]) if (el[k]) out[k] = { ...el[k], elementId: ref(el[k].elementId) };
    return out;
  });
}

async function read(src) {
  const cached = CACHE && join(CACHE, src.replace("/", "_") + ".json");
  if (cached && existsSync(cached)) return JSON.parse(readFileSync(cached, "utf8"));
  const res = await fetch(`https://libraries.excalidraw.com/libraries/${src}.excalidrawlib`);
  if (!res.ok) throw new Error(`${src}: HTTP ${res.status}`);
  return res.json();
}

mkdirSync(OUT, { recursive: true });
for (const [file, { src, names = [] }] of Object.entries(LIBRARIES)) {
  const doc = await read(src);
  const raw = doc.libraryItems || doc.library.map((elements) => ({ elements }));
  if (names.length && names.length !== raw.length) throw new Error(`${file}: ${names.length} names for ${raw.length} items`);
  const items = [];
  raw.forEach((it, i) => {
    if (names[i] === null) return;
    const text = it.elements.filter((e) => e.type === "text").map((e) => e.text.replace(/\s+/g, " ").trim()).join(" ");
    const original = (it.name || "").trim() || text.slice(0, 30);
    items.push({ name: names[i] || original || `#${i + 1}`, ...(names[i] && original ? { keywords: original } : {}), elements: shortIds(it.elements.filter((e) => !e.isDeleted).map(compact)) });
  });
  const body = JSON.stringify({ source: src, items });
  writeFileSync(join(OUT, `${file}.json`), body + "\n");
  console.log(file, items.length, `${Math.round(body.length / 1024)} KB`);
}

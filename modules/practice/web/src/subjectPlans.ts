/** 学科示例是可以复制的静态内容，只定义题目、答案与解释。用户生成的版本不保存执行脚本、私有引用或原有成绩。 */
import type { Question } from './ExerciseFields'

export const formats = { read: '引导学习', strict: '严格训练', diagnose: '起点诊断', exam: '限时考试' }
export type SubjectQuestion = Pick<Question, 'kind'|'prompt'|'options'> & { key: string; hint: string; reason: string }
export type Unit = { name: string; minutes: number; mode: keyof typeof formats; evidence: string; exercise: SubjectQuestion }
export type Plan = { title: string; subject: string; minutes: number; criteria: string; review_days: number; rubric: string[]; steps: Unit[] }
export type Edition = { id: string; root: string; parent?: string; seq: number; at: number; tags?: string[]; favorite?: boolean; archived?: boolean; plan: Plan }
export type Progress = { name: string; count: number; open?: string[]; last?: string; marks?: number[]; due?: number; reason?: string }
export type Instance = { id: string; edition: string; title: string; steps?: Progress[] }
export type Shelf = { scope: string; editions: Edition[]; runs: Instance[]; restricted: boolean }

/** unit 接收主题、题型、题目、答案、提示、解释与可选选项，返回独立可编辑的声明。开放题要求给出过程，客观题按固定答案核对。 */
export function unit(name = '', kind: SubjectQuestion['kind'] = 'short', prompt = '', key = '', hint = '', reason = '', options?: string[]): Unit {
  return { name, minutes: 15, mode: 'strict', evidence: kind === 'teach' || kind === 'short' ? '写出推理过程，给出结论与适用条件' : '独立作答，按要求选择或填写结果',
    exercise: { kind, prompt, key, hint, reason, options } }
}

/** plan 接收学科、目标、验收、评价项与有序环节，返回无个人进度的示例草案。顺序决定目标的前置链。 */
function plan(subject: string,title: string,criteria: string,rubric: string[],...steps: Unit[]): Plan {
  return { subject, title, criteria, rubric, steps, minutes: 30, review_days: 3 }
}

export const starters = [
  plan('数学','从图像推导二次函数的最小值','独立配方并解释顶点与最小值的关系',['计算准确','图像直觉','证明完整'],
    unit('公式配方','blank','把 x² − 6x + 11 写成 (x − 3)² + c，填写 c。','2','先展开平方项。','(x − 3)² 展开后常数为 9，还差 2。'),
    unit('图像与顶点','single','曲线 y = (x − 3)² + 2 的顶点在哪里？','B','想想平方项在哪个横坐标为零。','平方项最小为零，顶点为 (3, 2)。',['(−3, 2)','(3, 2)','(3, −2)']),
    unit('推导与证明','teach','向同学解释为什么实数范围内 x² − 6x + 11 不可能小于 2。','配方后平方项非负，且 x = 3 时取等号。','需要同时说明下界和取到下界的条件。','平方非负适用于所有实数，代入 3 可以验证最小值。')),
  plan('金融','读懂一份虚构公司的简化财报','分别说明利润、现金流和估值假设的差别',['口径一致','计算过程','假设边界'],
    unit('利润表','blank','教学案例中，收入 100，销售成本 65。只填毛利数值。','35','从收入中扣除销售成本。','毛利等于收入减销售成本，尚未扣除其他费用。'),
    unit('现金流','short','一笔赊销已经确认收入，但客户下月付款。解释本期利润和现金流为何不同。','确认收入与回款时间不同，本期形成应收款。','分别看收入确认和收款日期。','权责发生制与现金收付时间有差异。'),
    unit('估值案例','blank','虚构案例只考虑一年后收到的 110 单位现金，折现率设为 10%。只填现值。','100','将未来金额除以 1 加折现率。','在给定教学假设下 110 ÷ 1.1 = 100。')),
  plan('量化','复核一次历史实验','解释样本外表现、成本与回测偏差',['数据时序','可复现性','偏差识别'],
    unit('历史实验','judge','用全年的最高价决定年初是否买入，可以直接作为年初可用信息进行回测。','错','核对决策时点。','年初尚不知道全年的最高价。'),
    unit('成本核对','blank','虚拟实验毛收益率为 5%，总成本占初始资金 2%，只填净收益率的百分数值。','3','以相同分母计算。','相同资金口径下扣除两个百分点。'),
    unit('回测解读','teach','在同一测试集反复挑出最优参数后，如何重建可信的样本外评估？','固定参数和规则，使用未参与选择的后续时间段并计入成本。','测试集是否参与了选择？','调参会引入选择偏差，应隔离最终评估时段。')),
  plan('区块链','手工模拟一份本地账本','按顺序更新余额并解释失败时的处理',['状态守恒','边界条件','过程可复核'],
    unit('账本原理','judge','在不计手续费、不增发的模型里，单笔转账会增加账户余额总和。','错','对照借方和贷方。','相同金额一减一增，总量守恒。'),
    unit('本地状态推演','blank','甲有 7 单位，先向乙转 3，再尝试转 5。余额不足时整笔拒绝。只填甲的最终余额。','4','逐笔检查可用余额。','第二笔超过余额，保留第一笔完成后的状态。')),
  plan('计算机基础','跟踪一次请求的系统路径','讲清网络、操作系统、数据库和编译各自解决的问题',['抽象边界','因果关系','异常处理'],
    unit('操作系统','short','进程等待磁盘读取时，为什么调度器可以让其他进程运行？','阻塞进程暂时不需要处理器，调度器可选择就绪进程。','区分阻塞态与就绪态。','等待外设不要求处理器一直空转。'),
    unit('计算机网络','judge','TCP 保证接收端每次读取都恰好对应发送端的一次写入。','错','考虑字节流与消息边界。','应用协议需要自行定义消息边界。'),
    unit('数据库','single','转出、转入需要同时生效或都不生效，对应哪种性质？','A','考虑失败回滚。','原子性要求事务内操作整体生效或整体撤销。',['原子性','可用性','可读性']),
    unit('编译','teach','用算式 a + b 解释词法分析和语法分析各自的输出。','先识别标识符和加号，再构建以加法为根的语法结构。','先分词，再组织结构。','词法分析产生词法单元，语法分析识别组合。')),
  plan('经济学','推演供需变化','固定其他条件后解释均衡的方向变化',['前提清楚','变量方向','因果解释'],
    unit('供求模型','judge','在供给曲线向上且不变、需求曲线向下的常规模型里，需求整体右移会提高均衡价格。','对','比较新旧交点。','沿给定供给曲线向右上移动。'),
    unit('比较静态','short','需求和供给同时右移时，为何不能仅凭方向确定均衡价格变化？','需求增加推高价格，供给增加压低价格，相对幅度决定净效果。','拆开两个变化。','方向相反的价格效应需要知道幅度。')),
  plan('考证','按考纲完成一次限时模拟','按考点分类，限时完成样题并复核依据',['考点识别','时间分配','错因定位'],
    unit('拆解考纲','teach','将考纲动词“辨认、解释、应用”分别对应到一种练习方式。','辨认用选择，解释用简答，应用用情景案例。','区分回忆与迁移。','考纲要求的行为决定适合的练习形式。'),
    { ...unit('限时模拟卷','multi','样例考纲要求独立应用并解释依据，哪些材料能帮助复盘？','AC','从可核对性出发。','过程和依据可供复核，仅有完成标记不足。',['原始作答过程','已读标记','判定依据']), mode:'exam', minutes:5 }),
  plan('通识','从阅读摘录到观点整理','识别事实与判断，用自己的话写出证据和限制',['出处明确','论点清晰','反例意识'],
    unit('阅读辨析','single','短文写道“观察了 20 天，其中 12 天有雨。这里最适合居住。”哪项可以直接从记录核对？','A','区分计数与评价。','最适合居住依赖个人标准。',['12 天有雨','最适合居住']),
    unit('整理观点','teach','把短文改写成一个有边界、可核查的观点，并指出一项缺失的信息。','观察期内雨日超过一半，但还需要季节和更长时间的数据。','区分观察期和全年。','有限时间的样本不能直接概括全年。')),
]

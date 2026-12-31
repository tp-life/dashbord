/** 使用说明只展示静态步骤，当前章节和弹窗状态随页面释放，不写入导航偏好、同步或备份。 */
import { useContext, useState } from 'react'
import { BookOpen } from 'lucide-react'
import { Dialog } from './runtime'
import { ExtensionLimits } from './StudyExtensions'

/** 章节使用学习模块自己的站内地址，链接只打开页面，不代用户保存计划、运行程序或播放语音。 */
const lessons = {
  today: {
    label: '先试 5 分钟', title: '第一次学习，先回答一个小问题', action: '打开今日计划', page: 'today',
    steps: [
      '在「今日计划」点「5 分钟练习」。没有合适任务时，会给你一项自由练习，无需先建目标或配置 AI。',
      '看一眼任务，点「采纳计划」，再点「开始学习」。采纳只是把任务放进今天的清单，开始后才会计时。',
      '试着回答“我昨天学到了什么？”在笔记里写一句话，再点「完成任务」。没做完就点「保存并退出」，下次从「继续学习」接着做。',
    ],
    tip: '如果今天已经有任务，直接点「开始学习」即可。想改任务时点「调整计划」，改完记得「确认调整」。',
  },
  goals: {
    label: '定个目标', title: '把想学的内容拆成每天能做的一步', action: '用模板创建目标', page: 'goals:start',
    steps: [
      '选一个方向，例如英语。刚开始可以选「刚入门」，也可以跳过基础评估。',
      '每天先选 5 分钟，保留默认计时方式。选「使用示例模板」，查看每天要做的事和怎样才算学会。',
      '点「进入目标编辑器」，把第一步改成自己做得到的小任务，再点「确认创建」。回到今日计划，核对任务后点「采纳计划」。',
    ],
    tip: '目标是你最终想做到的事，路线是完成它的步骤。今天只做其中一小步即可。',
  },
  english: {
    label: '练英语', title: '听一句英文，记住一个词', action: '打开英语学习', page: 'english',
    steps: [
      '打开「文章取词」，保留示例文章。点「逐句精听」，选择 NeuTTS 英语音色或系统英语语音，再点「本机朗读」。',
      '在第一句下方点 cache，核对释义“缓存”，点「保存到生词本」。换成自己的文章时，记得填写出处和释义。',
      '在生词本选「听写」，听完输入原句，点「核对本次作答」再保存。想练发音可选「跟读」，勾选「单独听」只听这个词。',
    ],
    tip: '找不到 NeuTTS 时，在设置的「AI → 朗读声音 → 本机 NeuTTS」里安装并启用模型。若关闭了按需启动，请先启动模型，再回来点「重新检查」。',
  },
  lab: {
    label: '写代码', title: '用两组数字验证第一个程序', action: '打开编程实验室', page: 'lab',
    steps: [
      '先用默认的 Go 示例「整数相加」。找到 a + b，试着预测输入 2 3 时会输出什么。',
      '点「运行全部用例」。每个用例都是一组输入和预期答案，2 3 应得到 5，-7 4 应得到 -3。试着把 + 改成 -，看看哪组没通过，再改回来。',
      '点「保存版本」保留代码和用例。换语言会替换所有文件，请先保存。下次从顶部下拉框打开已保存的实验。',
    ],
    tip: '运行按钮为灰色时，查看「本机运行环境」里的原因。环境准备好后点「刷新运行环境」。暂时不能运行也可以编辑、格式化和保存。',
  },
  cards: {
    label: '记忆和复习', title: '把容易忘的内容做成一张问答卡', action: '打开知识卡片', page: 'cards',
    steps: [
      '点「新建卡片」，先用默认牌组。正面写“cache 是什么意思？”，背面写“缓存，用来临时存放常用数据”。',
      '状态保持「学习中」，点「保存」。到「复习队列」查看到期的卡片，先自己回答，再点「显示答案」。',
      '按实际记忆情况评分，系统会安排下一次复习。刚评错可以按 Z 撤销。',
    ],
    tip: '复习队列只显示本次可复习的内容。队列为空时，去「知识卡片」找原卡，在「学习日历」查看后续安排。',
  },
  materials: {
    label: '整理资料', title: '给正在看的资料留一个入口', action: '打开学习资料', page: 'materials',
    steps: [
      '在「学习资料」点「登记资料」，选来源和类型，填一个容易搜索的标题，例如“英语听力第 1 课”。',
      '按提示填入链接或原件位置。有目标时可以关联到目标或某一步，最后点「保存资料」。',
      '下次在资料库找到这条记录，按保存的位置继续。把需要反复记忆的内容单独做成知识卡片。',
    ],
    tip: '登记来源不会自动复制原件。换设备后打不开时，先检查原件是否还在、当前设备是否有访问权限。',
  },
}

type Topic = keyof typeof lessons

/** StudyGuide 接收当前入口 current（string），返回使用说明按钮和按主题切换的弹窗。
 * 不可用的专业入口随本机开关隐藏。查看和关闭说明都保留原页面草稿，未识别的入口默认展示短练，无外部请求。
 */
export function StudyGuide({ current }: { current: string }) {
  const disabled = useContext(ExtensionLimits)
  const [topic, select] = useState<Topic>()
  const topics = (Object.keys(lessons) as Topic[]).filter(key => !disabled[key])
  const initial = topics.find(key => key === current) ?? (current === 'review' ? 'cards' : 'today')
  const lesson = lessons[topic && !disabled[topic] ? topic : 'today']
  /** close 无参数，清除临时章节并关闭说明，无返回值或异常。 */
  function close() { select(undefined) }

  return <>
    <button type="button" className="ui-btn" onClick={() => select(initial)}>
      <BookOpen aria-hidden="true" size={15} />学习使用方法
    </button>
    <Dialog title="学习使用方法" open={!!topic} onClose={close}>
      <div className="space-y-4 text-sm leading-6">
        <div role="group" aria-label="选择学习主题" className="flex flex-wrap gap-2">
          {topics.map(key => <button type="button" key={key} aria-pressed={lessons[key] === lesson}
            className={'ui-btn ui-btn-sm ' + (lessons[key] === lesson ? 'ui-btn-primary' : '')}
            onClick={() => select(key)}>{lessons[key].label}</button>)}
        </div>
        <section aria-live="polite" className="space-y-3">
          <h3 className="text-base font-semibold text-ink">{lesson.title}</h3>
          <ol className="list-decimal space-y-2 pl-5 marker:font-semibold marker:text-primary">
            {lesson.steps.map(step => <li key={step} className="pl-1">{step}</li>)}
          </ol>
          <p className="rounded-lg bg-surface-subtle px-3 py-2 text-muted">{lesson.tip}</p>
          {current === lesson.page ? <button type="button" className="ui-btn ui-btn-primary" onClick={close}>回到当前页试一试</button> :
            <a className="ui-btn ui-btn-primary" href={'#practice/' + lesson.page} onClick={close}>{lesson.action}</a>}
        </section>
        <details className="border-t border-hairline pt-3">
          <summary className="cursor-pointer font-medium">其他学习入口怎么选？</summary>
          <div className="mt-2 space-y-2 text-muted">
            <p>想做题，先去「题库」选一题。「题单」把多道题放在一起，「错题本」用来找做错的题再练。</p>
            <p>不知道从哪学，可以先做「学习诊断」。围绕一个薄弱点反复练用「专项训练」，想限时检验再用「模拟考试」。</p>
            <p>想回顾进度，去「学习报告」看一次学习的总结，去「知识点掌握度」看哪些内容还需要练。完成任务只记录进度。</p>
            <p>「学习资料」用来找到原文和上次读到的位置。「学习内容库」用来收藏和重学，重新学习时会单独记录进度。「知识图谱」可以查一个知识点关联的目标和前置知识。</p>
            {!disabled.subjects && <p>想反复练同一组题，在「学科模板」选一个学科。每次开始都会建立独立目标，适合对比两次练习。</p>}
            {!disabled.research && <p>想读懂一段程序，先在「源码研究」点「新建研究任务」，填入 Redis SET 示例。沿着调用顺序看一遍，再合上源码试着复述。</p>}
            {!disabled.workshop && <p>会写小程序后，可在「项目实战」从教程开始，按阶段实现一个缓存服务。</p>}
            <p>准备面试可以去「模拟面试」做一轮问答，结束后看复盘。想让「私人导师」帮忙，先选用途，检查将发送的内容后再确认。「导师记忆」可以留空。</p>
            {!disabled.share && <p>想把整理好的内容给朋友，在「学习分享包」选取内容并导出文件。对方先预检文件，再决定导入哪些内容。</p>}
          </div>
        </details>
        <details className="border-t border-hairline pt-3">
          <summary className="cursor-pointer font-medium">怎样精简页面或找回隐藏入口？</summary>
          <div className="mt-2 space-y-2 text-muted">
            <p>找不到入口时，在学习侧栏搜索，手机先点「更多」。点搜索框旁的「整理导航」可置顶或隐藏入口，记得「保存导航」。</p>
            <p>在「今日学习」点「整理布局」可隐藏不常用的内容。也可以在学习设置把「今日页信息密度」改成「简洁」。</p>
          </div>
        </details>
      </div>
    </Dialog>
  </>
}

/** 内容库视图模型仅描述学习模块内部的版本和复述。所有派生状态都可从不可变记录重建，不写浏览器持久缓存。 */
export const libraryKinds = {
  route: '路线', course: '课程', question: '经典题', solution: '解题模板', interview: '面试回答',
  design: '系统设计案例', research: '源码研究报告', project: '项目模板', deck: '卡组', custom: '自定义方案',
}
export type Kind = keyof typeof libraryKinds
export type Content = { kind: Kind; title: string; summary?: string; units: {prompt:string;reference:string}[] }
export type Edition = { id:string; at:number; root:string; seq:number; parent?:string; action:'save'; kind:Kind; content:Content; tags?:string[]; favorite?:boolean; archived?:boolean }
export type Start = { id:string; at:number; parent:string; action:'start'; size:number }
export type Recall = { id:string; at:number; parent:string; action:'recall'; position?:number; answer:string; grade:number }
export type Shelf = { scope:string; sync:boolean; backup:boolean; records:(Edition|Start|Recall)[] }
export type Draft = { content:Content; parent?:string; favorite?:boolean; tags?:string[] }
export type Perform = (command:object,done:(id:string)=>void)=>Promise<void>
export type Preview = <T>(op:'source'|'preview'|'export'|'download', body:object|string, done:(result:T)=>void)=>Promise<void>
export const grades = ['','需要重学','部分记得','基本掌握','可独立讲解']

/** privacy 接收分类与当前工作区权限，返回本次保存提示。面试和系统设计均沿用面试开关，其他内容走普通学习同步。 */
export function privacy(kind:Kind,shelf:Shelf) {
  if (kind==='interview'||kind==='design') return '此内容及复述按面试授权保存。当前设备的面试同步已'+(shelf.sync?'开启':'关闭')+'，备份已'+(shelf.backup?'开启':'关闭')+'。'
  return '正文和复述随学习数据同步、备份。面试与系统设计请使用专用分类，避免放入私人原文。'
}

/** newest 接收两条带时间与操作号的记录，返回稳定的降序比较结果。同秒并发保留两份，绝不按时间覆盖另一端。 */
export function newest(a:{id:string;at:number},b:{id:string;at:number}) {
  return b.at-a.at || b.id.localeCompare(a.id)
}

/** createContent 接收分类，返回可独立编辑的空白草案。问题引导与参考材料分开，未输入任何示例答案。 */
export function createContent(kind:Kind):Content {
  const prompts:Record<Kind,string>={
    route:'这个阶段的目标、先修条件与验收方法是什么？', course:'不看资料，讲解本节核心概念与应用。',
    solution:'适用条件、求解步骤、复杂度和反例是什么？', interview:'请描述一次具体经历、你的行动和结果。',
    design:'说明需求、容量约束、主要取舍和故障预案。', research:'复述关键调用路径和支撑结论的证据。',
    project:'列出交付目标、实现步骤与验收标准。', question:'', deck:'', custom:'',
  }
  return {kind,title:'',units:[{prompt:prompts[kind],reference:''}]}
}

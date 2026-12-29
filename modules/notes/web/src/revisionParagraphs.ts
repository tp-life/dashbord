/** 历史逐段恢复只改动所选正文片段。保留原始缩进、空行与换行符，避免误改未勾选的 Markdown。 */
import { computeLineDiff } from './runtime'

export type ParagraphPair = {historical:string; current:string}

/** 按空行拆分 text（Markdown 字符串），返回带原分隔符的段落数组。空正文为零段，围栏代码内的空行属于代码。 */
function paragraphs(text:string):string[] {
  const result:string[]=[]
  let fence='', chunk='', split=false
  for (const line of text.match(/[^\n]*\n|[^\n]+$/g) ?? []) {
    if (split && line.trim()) {
      result.push(chunk)
      chunk=''
      split=false
    }
    chunk+=line
    const marker = /^ {0,3}(`{3,}|~{3,})/.exec(line)?.[1] ?? ''
    if (!fence && marker) fence=marker
    else if (fence && marker.startsWith(fence) && line.trim()===marker) fence=''
    if (!fence && !line.trim()) split=true
  }
  if (chunk) result.push(chunk)
  return result
}

/** 比对 historical、current（历史和当前 Markdown），返回顺序对齐的段落对。插入和删除以空串表示，无匹配时按区间顺序配对。 */
export function revisionParagraphs(historical:string,current:string):ParagraphPair[] {
  // 字符串转义后每一段仅占差异算法的一行，借助相同段锚定边界，避免插入一段影响后面的所有选择。
  const before=paragraphs(historical).map(part=>JSON.stringify(part)).join('\n')
  const after=paragraphs(current).map(part=>JSON.stringify(part)).join('\n')
  const out:ParagraphPair[]=[]
  const deleted:string[]=[],added:string[]=[]
  /** 将两个相邻变化区按顺序配对。无参数，无返回值，缺失侧以空串表示。 */
  function flush() {
    for (let i=0;i<Math.max(deleted.length,added.length);i++) out.push({historical:deleted[i]??'',current:added[i]??''})
    deleted.length=added.length=0
  }
  for (const line of computeLineDiff(before,after)) {
    if (!line.text) continue
    const part=JSON.parse(line.text) as string
    if (line.kind==='same') {
      flush()
      out.push({historical:part,current:part})
    } else if (line.kind==='add') added.push(part)
    else deleted.push(part)
  }
  flush()
  return out
}

/** 从 pairs（段落对列表）中选择 picked（索引集合）指定的历史段，返回完整预览字符串。补足新相邻段落间缺失的换行。 */
export function assembleRevision(pairs:ParagraphPair[],picked:Set<number>):string {
  let result=''
  pairs.forEach((pair,index)=>{
    const next=picked.has(index)?pair.historical:pair.current
    if (!next) return
    if (result && !/\n[ \t]*\r?\n$/.test(result)) result+=result.endsWith('\n')?'\n':'\n\n'
    result+=next
  })
  return result
}

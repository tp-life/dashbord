import { restoreElements } from '@excalidraw/excalidraw'
import type { LibraryItem } from '@excalidraw/excalidraw/types'
import { convertSkeletons } from '../convert'
import { ARCH_BASICS, FLOW_BASICS, UML_BASICS, type BasicShape } from './basics'

export type LibraryCategory = 'arch' | 'uml' | 'flow'

export interface DiagramLibrary {
  id: string
  title: string
  category: LibraryCategory
  /** Community library this comes from (MIT, see community/README.md); missing for our own shapes. */
  author?: string
  load: () => Promise<DiagramLibraryItem[]>
}

export interface DiagramLibraryItem {
  id: string
  name: string
  keywords: string
  elements: LibraryItem['elements']
}

export const LIBRARY_CATEGORIES: { id: LibraryCategory; label: string }[] = [
  { id: 'arch', label: '架构图' },
  { id: 'uml', label: 'UML' },
  { id: 'flow', label: '流程图' },
]

/** Compact community file: names plus elements without the fields Excalidraw restores by itself. */
interface CommunityFile {
  items: { name: string; keywords?: string; elements: unknown[] }[]
}

function basics(shapes: BasicShape[]): DiagramLibrary['load'] {
  return async () => {
    const converted = await convertSkeletons(shapes.map((s) => s.elements))
    return shapes.map((s, i) => ({
      id: s.id,
      name: s.name,
      keywords: s.keywords || '',
      elements: converted[i] as unknown as LibraryItem['elements'],
    }))
  }
}

function community(id: string, load: () => Promise<{ default: unknown }>): DiagramLibrary['load'] {
  return async () => {
    return ((await load()).default as CommunityFile).items.map((it, i) => ({
      id: `${id}-${i}`,
      name: it.name,
      keywords: it.keywords || '',
      elements: restoreElements(it.elements as any, null, { repairBindings: true }) as unknown as LibraryItem['elements'],
    }))
  }
}

/** Built-in libraries, bundled with the app (no network). Each is its own chunk, loaded when opened. */
export const DIAGRAM_LIBRARIES: DiagramLibrary[] = [
  { id: 'arch-basic', title: '架构常用', category: 'arch', load: basics(ARCH_BASICS) },
  { id: 'system-design', title: '系统设计组件', category: 'arch', author: 'rohanp', load: community('system-design', () => import('./community/system-design.json')) },
  { id: 'arch-components', title: '架构图组件', category: 'arch', author: 'anna-pastushko', load: community('arch-components', () => import('./community/arch-components.json')) },
  { id: 'c4', title: 'C4 模型', category: 'arch', author: 'dmitry-burnyshev', load: community('c4', () => import('./community/c4.json')) },
  { id: 'it-icons', title: 'IT 图标', category: 'arch', author: 'mateuszbaransanok', load: community('it-icons', () => import('./community/it-icons.json')) },
  { id: 'software-logos', title: '软件标志', category: 'arch', author: 'drwnio', load: community('software-logos', () => import('./community/software-logos.json')) },
  { id: 'kubernetes', title: 'Kubernetes', category: 'arch', author: 'boemska-nik', load: community('kubernetes', () => import('./community/kubernetes.json')) },
  { id: 'aws', title: 'AWS', category: 'arch', author: 'childishgirl', load: community('aws', () => import('./community/aws.json')) },

  { id: 'uml-basic', title: 'UML 常用', category: 'uml', load: basics(UML_BASICS) },
  { id: 'uml-er', title: 'UML 与 ER 图形', category: 'uml', author: 'BjoernKW', load: community('uml-er', () => import('./community/uml-er.json')) },
  { id: 'uml-activity', title: '活动图', category: 'uml', author: 'papacrispy', load: community('uml-activity', () => import('./community/uml-activity.json')) },
  { id: 'uml-component', title: '组件图', category: 'uml', author: 'jordangeurtsen', load: community('uml-component', () => import('./community/uml-component.json')) },
  { id: 'uml-deployment', title: '部署图', category: 'uml', author: 'jordangeurtsen', load: community('uml-deployment', () => import('./community/uml-deployment.json')) },

  { id: 'flow-basic', title: '流程图常用', category: 'flow', load: basics(FLOW_BASICS) },
  { id: 'flow-symbols', title: '标准流程符号', category: 'flow', author: 'finfin', load: community('flow-symbols', () => import('./community/flow-symbols.json')) },
  { id: 'flow-decision', title: '条件分支', category: 'flow', author: 'aretecode', load: community('flow-decision', () => import('./community/flow-decision.json')) },
  { id: 'bpmn', title: 'BPMN', category: 'flow', author: 'fraoustin', load: community('bpmn', () => import('./community/bpmn.json')) },
  { id: 'data-flow', title: '数据流图', category: 'flow', author: 'wmartzh', load: community('data-flow', () => import('./community/data-flow.json')) },
]

const loaded = new Map<string, Promise<DiagramLibraryItem[]>>()

export function loadLibrary(lib: DiagramLibrary): Promise<DiagramLibraryItem[]> {
  let p = loaded.get(lib.id)
  if (!p) {
    p = lib.load()
    p.catch(() => loaded.delete(lib.id))
    loaded.set(lib.id, p)
  }
  return p
}

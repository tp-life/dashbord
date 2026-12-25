/** `excalidraw` is the editor; `x6` boards come from the previous editor and are converted on the next edit. */
export type DiagramKind = 'excalidraw' | 'x6'

export type PaletteKey = 'blue' | 'green' | 'teal' | 'amber' | 'rose' | 'purple' | 'slate' | 'neutral'

export type DiagramNodeKind =
  | 'flow-start'
  | 'flow-process'
  | 'flow-decision'
  | 'flow-io'
  | 'flow-doc'
  | 'flow-note'
  | 'arch-node'
  | 'group-box'
  | 'swimlane'
  | 'er-table'
  | 'uml-class'
  | 'image-node'

export interface ErField {
  name: string
  type?: string
  pk?: boolean
  fk?: boolean
}

/** Scene JSON written by the previous (AntV X6) editor. */
export interface LegacyX6Scene {
  direction?: 'LR' | 'TB'
  cells?: Record<string, any>[]
}

/** What a new board starts from: an IR to lay out (AI, templates, Mermaid flowchart/class/ER) or Mermaid
 *  source that Excalidraw's own converter handles (sequence diagrams). */
export interface DiagramSeed {
  ir?: DiagramIR
  mermaid?: string
}

export interface NoteDiagramDTO {
  id: string
  note_id: string
  title: string
  kind: DiagramKind
  scene?: string
  preview_svg: string
  width: number
  height: number
  locked: boolean
  created_at: string
  updated_at: string
}

export interface DiagramUpsertInput {
  note_id?: string
  title: string
  kind?: DiagramKind
  scene: string
  preview_svg: string
  width: number
  height: number
  expected_updated_at?: string
}

/** Structured intermediate representation emitted by AI or Mermaid converter, laid out by Dagre onto the canvas. */
export interface DiagramIRGroup {
  id: string
  label: string
  kind?: 'group-box' | 'swimlane'
  palette?: PaletteKey
  dashed?: boolean
}

export interface DiagramIRNode {
  id: string
  label: string
  subtitle?: string
  kind?: DiagramNodeKind
  icon?: string
  palette?: PaletteKey
  groupId?: string
  fields?: ErField[]
  /** Compartments of a uml-class: attributes, then methods. */
  members?: string[][]
}

/** Excalidraw arrowheads the IR uses. */
export type EdgeHead = 'arrow' | 'triangle_outline' | 'diamond' | 'diamond_outline'

export interface DiagramIREdge {
  source: string
  target: string
  label?: string
  dashed?: boolean
  /** Ends of UML relations; a plain arrow to the target when both are missing. */
  heads?: [EdgeHead | null, EdgeHead | null]
}

export interface DiagramIR {
  title?: string
  direction?: 'LR' | 'TB'
  groups?: DiagramIRGroup[]
  nodes: DiagramIRNode[]
  edges: DiagramIREdge[]
}

export interface AiDiagramGenerateInput {
  prompt: string
  context_text?: string
  target: 'excalidraw' | 'mermaid'
  diagram_type?: 'auto' | 'flowchart' | 'architecture' | 'swimlane' | 'er' | 'sequence'
  current_source?: string
  note_id?: string
}

export interface AiDiagramGenerateResult {
  title: string
  target: 'excalidraw' | 'mermaid'
  diagram_type: string
  ir?: DiagramIR
  mermaid?: string
  model?: string
}

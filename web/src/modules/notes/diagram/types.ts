export type DiagramKind = 'x6'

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
  | 'image-node'

export interface ErField {
  name: string
  type?: string
  pk?: boolean
  fk?: boolean
}

export interface DiagramNodeData {
  kind: DiagramNodeKind
  label: string
  subtitle?: string
  icon?: string
  palette?: PaletteKey
  fontSize?: number
  dashed?: boolean
  fields?: ErField[]
  imageUrl?: string
}

export interface DiagramEdgeData {
  label?: string
  dashed?: boolean
  lineType?: 'manhattan' | 'straight' | 'smooth'
  arrow?: 'end' | 'both' | 'none'
  color?: string
}

export interface DiagramScene {
  schemaVersion: number
  theme?: 'feishu'
  direction?: 'LR' | 'TB'
  cells: Record<string, any>[]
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
  scene: DiagramScene | string
  preview_svg: string
  width: number
  height: number
  expected_updated_at?: string
}

/** Structured intermediate representation emitted by AI or Mermaid converter, laid out by Dagre into X6. */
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
}

export interface DiagramIREdge {
  source: string
  target: string
  label?: string
  dashed?: boolean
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
  target: 'x6' | 'mermaid'
  diagram_type?: 'auto' | 'flowchart' | 'architecture' | 'swimlane' | 'er' | 'sequence'
  current_source?: string
  note_id?: string
}

export interface AiDiagramGenerateResult {
  title: string
  target: 'x6' | 'mermaid'
  diagram_type: string
  ir?: DiagramIR
  mermaid?: string
  model?: string
}

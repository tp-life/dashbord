import type { Commit } from './api'

/** Lane layout of one log row: which lane its dot sits in and which lane lines pass through it. */
export interface GraphRow {
  lane: number
  /** Lanes active above the dot (incoming lines). */
  above: (string | null)[]
  /** Lanes active below the dot (outgoing lines, after this commit's parents were assigned). */
  below: (string | null)[]
  /** Lanes (below) this commit's parents occupy; [0] is the first parent. */
  parentLanes: number[]
  /** No child of this commit was loaded above it (no incoming line on its own lane). */
  fresh: boolean
}

/**
 * Assigns lanes in log order (newest first). Each lane waits for a commit SHA; a commit takes the
 * first lane expecting it (merging the others into it) or a new lane, then hands its lane to its first
 * parent and opens / reuses lanes for the remaining parents. Rows are only consistent with each other
 * for the commits loaded so far — enough for a readable picture of recent history.
 */
export function layoutGraph(commits: Commit[]): GraphRow[] {
  let lanes: (string | null)[] = []
  const rows: GraphRow[] = []
  for (const c of commits) {
    let lane = lanes.indexOf(c.sha)
    const fresh = lane < 0
    if (fresh) {
      lane = lanes.indexOf(null)
      if (lane < 0) lane = lanes.length
      lanes[lane] = c.sha
    }
    const above = lanes.slice()
    // Other lanes waiting for this commit end here (branches merging into it).
    for (let i = 0; i < lanes.length; i++) if (i !== lane && lanes[i] === c.sha) lanes[i] = null
    const parentLanes: number[] = []
    c.parents.forEach((p, idx) => {
      if (idx === 0) {
        lanes[lane] = p
        parentLanes.push(lane)
        return
      }
      let pl = lanes.indexOf(p)
      if (pl < 0) {
        pl = lanes.indexOf(null)
        if (pl < 0) pl = lanes.length
        lanes[pl] = p
      }
      parentLanes.push(pl)
    })
    if (c.parents.length === 0) lanes[lane] = null
    while (lanes.length && lanes[lanes.length - 1] === null) lanes.pop()
    rows.push({ lane, above, below: lanes.slice(), parentLanes, fresh })
    lanes = lanes.slice()
  }
  return rows
}

export const GRAPH_COLORS = ['#3b82f6', '#10b981', '#f59e0b', '#ef4444', '#8b5cf6', '#06b6d4', '#ec4899', '#84cc16']

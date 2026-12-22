import { lazy } from 'react'
import { configurePracticeIntegrations } from '@workbench-modules/practice/runtime'
import { codelabApi } from '@workbench-modules/codelab/api'
import { loadCodelabHighlighting } from '../codelabHost'

/*
 * Practice's cross-module integrations in the flagship (contract v2): the 源码 (codelab) views.
 * Shell services come from @workbench/shell directly.
 */

const ReposOverview = lazy(() => import('@workbench-modules/codelab/ReposOverview').then((m) => ({ default: m.ReposOverview })))
const RecommendedView = lazy(() => import('@workbench-modules/codelab/RecommendedView').then((m) => ({ default: m.RecommendedView })))
const RepoReader = lazy(() =>
  Promise.all([import('@workbench-modules/codelab/RepoReader'), loadCodelabHighlighting()]).then(([m]) => ({ default: m.RepoReader })),
)

configurePracticeIntegrations({
  codelabApi: codelabApi as any,
  ReposOverview,
  RecommendedView,
  RepoReader,
})

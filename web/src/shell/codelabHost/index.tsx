import { configureCodelabIntegrations } from '@workbench-modules/codelab/runtime'
import { GenerateCardsModal } from '../../components/GenerateCardsModal'

/*
 * 源码's integrations in the flagship (contract v2): practice cards, and code highlighting
 * (highlight.js) handed over while the repo reader's chunk loads (see practiceHost), not with the
 * entry chunk. Shell services come from @workbench/shell directly.
 */

/** Awaited before the repo reader's code loads, the only place that highlights through the runtime. */
export function loadCodelabHighlighting(): Promise<void> {
  return import('../../components/highlightLines').then(({ highlightLines, languageOfPath }) =>
    configureCodelabIntegrations({ highlightLines: highlightLines as any, languageOfPath }),
  )
}

configureCodelabIntegrations({ GenerateCardsModal })

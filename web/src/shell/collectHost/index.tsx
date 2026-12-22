import { configureCollectIntegrations } from '@workbench-modules/collect/runtime'
import { GenerateCardsModal } from '../../components/GenerateCardsModal'
import { SELECTION_PROMPTS, useSelectionToolbar } from '@workbench-modules/rss/selection'
import { openArticle, rssApi, videoApi } from '@workbench-modules/rss/api'
import { EXTENSION_SCOPES, extensionScopeLabel } from '../../ui/apiTokens'
import { lazyComponent } from '../../ui/lazyComponent'

/*
 * Collect's cross-module integrations in the flagship (contract v2): shell services come from
 * @workbench/shell directly; this wires assets, practice, the reader, books and the extension scopes.
 */

const SaveFromCollectModal = lazyComponent(() => import('@workbench-modules/assets/SaveFromCollectModal').then((m) => m.SaveFromCollectModal))
const CompanionPanel = lazyComponent(() => import('@workbench-modules/rss/Companion').then((m) => m.CompanionPanel))

configureCollectIntegrations({
  SaveFromCollectModal: SaveFromCollectModal as any,
  GenerateCardsModal,
  CompanionPanel,
  SELECTION_PROMPTS,
  useSelectionToolbar: useSelectionToolbar as any,
  openArticle,
  booksFromCollect: async (itemId: string) => {
    const { booksApi } = await import('@workbench-modules/rss/books/api')
    return booksApi.fromCollect(itemId)
  },
  videoApi,
  rssApi,
  EXTENSION_SCOPES,
  extensionScopeLabel,
})

import { configureRSSIntegrations } from '@workbench-modules/rss/runtime'
import { EpisodePlayerCard } from '../../components/AudioDock'
import { GenerateCardsModal } from '../../components/GenerateCardsModal'
import { CollectButton, CollectedMark } from '@workbench-modules/collect/Button'
import { excerptPlain, TagChip, useCollectTags } from '@workbench-modules/collect/tags'
import { collectApi, collectLookup, hostOf, itemTitle, openCollectItem, resolveRSSArticle } from '@workbench-modules/collect/api'
import { useViewLater } from '../later'

/*
 * The reader's cross-module integrations in the flagship (contract v2): shell services come from
 * @workbench/shell directly; this wires collect, practice, the audio dock, 稍后看 and foliate-js.
 */
configureRSSIntegrations({
  collectApi: collectApi as any,
  collectLookup,
  openCollectItem,
  resolveRSSArticle,
  hostOf,
  itemTitle,
  excerptPlain,
  useCollectTags,
  CollectButton,
  CollectedMark,
  TagChip,
  GenerateCardsModal,
  EpisodePlayerCard,
  useViewLater,
  loadFoliate: async () => {
    await import('../../vendor/foliate-js/view.js')
    const { makeBook } = await import('../../vendor/foliate-js/view.js')
    const { Overlayer } = await import('../../vendor/foliate-js/overlayer.js')
    return { makeBook, Overlayer }
  },
})

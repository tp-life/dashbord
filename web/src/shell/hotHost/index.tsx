import { configureHotIntegrations } from '@workbench-modules/hot/integrations'
import { GenerateCardsModal } from '../../components/GenerateCardsModal'
import { Markdown } from '../../components/Markdown'
import { CollectButton } from '@workbench-modules/collect/Button'

// Hot's cross-module integrations in the flagship (contract v2): shell services come from @workbench/shell.
configureHotIntegrations({
  Markdown,
  CollectButton,
  GenerateCardsModal,
})

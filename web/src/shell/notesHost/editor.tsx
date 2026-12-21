// Editor-only notes integrations: TipTap blocks, pickers and block cards. Loaded together with the note page or
// the editor (see loadEditorIntegrations in ./index.tsx), so TipTap stays out of the entry chunk.
import type { NotesHostIntegrations } from '@workbench-modules/notes/integrations'
import { AssetPickerModal } from '@workbench-modules/assets/AssetPickerModal'
import { WarningEditorModal } from '@workbench-modules/warnings/WarningsUI'
import { GenerateCardsModal } from '../../components/GenerateCardsModal'
import { ArticlePickerPanel } from './articleRef'
import { CollectBlock, CollectBlockCard, CollectPickerPanel } from './collectRef'
import { MarketBlock, MarketCard, MarketPickerPanel } from './marketRef'
import { PluginBlock, PluginChip, PluginRefPicker, pluginSlashItems } from './pluginRef'
import { WarningBlock, WarningBlockCard } from './warningRef'

export const editorIntegrations: Partial<NotesHostIntegrations> = {
  extraExtensions: () => [MarketBlock, PluginBlock, PluginChip, WarningBlock, CollectBlock],
  pluginSlashItems,
  ArticlePickerPanel,
  MarketPickerPanel,
  CollectPickerPanel,
  PluginRefPicker,
  AssetPickerModal,
  WarningEditorModal,
  WarningBlockCard,
  CollectBlockCard,
  MarketCard,
  GenerateCardsModal,
}

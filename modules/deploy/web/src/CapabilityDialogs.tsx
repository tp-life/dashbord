import { useShell } from './runtime'
import { FolderPickerModal } from './components/FolderPickerModal'
import { ServiceEditorModal } from './components/ServiceEditor'

/* The dialogs behind deploy's capabilities (setup.tsx), loaded on first call. */

export function PickPathDialog({ initialPath, allowFile, title, onPick, onClose }: { initialPath?: string; allowFile?: boolean; title?: string; onPick: (path: string) => void; onClose: () => void }) {
  return <FolderPickerModal open initialPath={initialPath} allowFile={allowFile} title={title} onClose={onClose} onSelect={onPick} />
}

export function CreateServiceDialog({ onCreated, onClose }: { onCreated: (projectId: string) => void; onClose: () => void }) {
  const { notify } = useShell()
  return <ServiceEditorModal mode="create" onClose={onClose} onSaved={(p) => onCreated(p.id)} onNotify={notify} />
}

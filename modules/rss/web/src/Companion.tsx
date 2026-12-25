import { useState } from 'react'
import { AICompanionPanel, type AICompanionPanelProps } from '@workbench/shell/reading'
import { useCapabilityAvailable } from '@workbench/shell'
import { QuoteToNoteDialog } from './NoteTarget'
import { getRSSContext } from './runtime'

/*
 * The reader's AI companion: the kernel's AICompanionPanel on an article's chat (and its kept
 * conversation) by default, or on the chat a book chapter passes; answers are saved to a note
 * through 笔记 (notes.pick_and_append.v1) when it is there.
 */
export function CompanionPanel({
  articleId,
  chatURL,
  logURL = chatURL ? undefined : `/api/rss/articles/${articleId}/chat-log`,
  ...rest
}: Omit<AICompanionPanelProps, 'chatURL' | 'onSaveNote'> & { chatURL?: string }) {
  const notesOn = useCapabilityAvailable('notes.pick_and_append.v1', getRSSContext() || undefined)
  const [note, setNote] = useState<{ markdown: string; title: string } | null>(null)
  return (
    <>
      <AICompanionPanel
        {...rest}
        articleId={articleId}
        chatURL={chatURL || `/api/rss/articles/${articleId}/chat`}
        logURL={logURL}
        onSaveNote={notesOn ? (markdown, title) => setNote({ markdown, title }) : undefined}
      />
      {note && <QuoteToNoteDialog markdown={note.markdown} newTitle={note.title} title="存为笔记" description="问答会加到笔记末尾，并附上出处。" onClose={() => setNote(null)} />}
    </>
  )
}

export { SELECTION_PROMPTS, useSelectionToolbar, type SelectionAction } from '@workbench/ui'

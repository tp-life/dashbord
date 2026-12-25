// The lowlight instance, language list and highlighter live in @workbench/ui/markdown (one instance for the editor,
// the preview and other modules); re-exported for notes' own code.
export { CODE_LANGUAGES, highlightCode, lowlight } from '@workbench/ui/markdown'

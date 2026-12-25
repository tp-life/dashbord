import { configureShellComponents } from '@workbench/shell'
import { lazyComponent } from '@workbench/ui'
import { Markdown } from '../components/Markdown'
import { ModuleDisabled } from '../components/ModuleDisabled'
import { chooseDirectory, PathPickButton } from '../ui/PathPickButton'

/*
 * The flagship's components behind the kernel seam (contract v2): module pages import these from
 * @workbench/shell and get the flagship's implementations. Layout, module nav, footer settings,
 * module labels and slot hosts are the kernel's own.
 */
// The editor and highlight.js load on demand, not with the entry chunk.
const CodeEditor = lazyComponent(() => import('../components/CodeEditor').then((m) => m.CodeEditor))

configureShellComponents({ PathPickButton, chooseDirectory, ModuleDisabled, Markdown, CodeEditor })

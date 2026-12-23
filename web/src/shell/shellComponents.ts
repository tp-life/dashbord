import { configureShellComponents } from '@workbench/shell'
import { SlotActionBar, SlotCardHost } from '../components/SlotHost'
import { Markdown } from '../components/Markdown'
import { ModuleDisabled } from '../components/ModuleDisabled'
import { lazyComponent } from '../ui/lazyComponent'
import { chooseDirectory, PathPickButton } from '../ui/PathPickButton'
import { AlertsBar } from '../workbench/HomeModule'

/*
 * The flagship's shell components behind the kernel seam (contract v2, docs/plans/shell-convergence.md
 * C4): flagship implementations of components module pages import from @workbench/shell. The page
 * layout, module nav, footer settings and module labels are the kernel's own since C5.
 */
// The editor and highlight.js load on demand, not with the entry chunk.
const CodeEditor = lazyComponent(() => import('../components/CodeEditor').then((m) => m.CodeEditor))

configureShellComponents({ SlotActionBar, SlotCardHost, PathPickButton, chooseDirectory, ModuleDisabled, Markdown, CodeEditor, AlertsBar })

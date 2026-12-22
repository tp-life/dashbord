import { configureShellComponents } from '@workbench/shell'
import { SlotActionBar, SlotCardHost } from '../components/SlotHost'
import { Markdown } from '../components/Markdown'
import { ModuleDisabled } from '../components/ModuleDisabled'
import { lazyComponent } from '../ui/lazyComponent'
import { PathPickButton } from '../ui/PathPickButton'
import { ModuleFooterSettings, ShellLayout, SidebarNav } from './Layout'

/*
 * The flagship's shell components behind the kernel seam (contract v2, docs/plans/shell-convergence.md
 * C4): module pages import ShellLayout & co. from @workbench/shell and render into the flagship's
 * chrome (portals into the rail / module panel / topbar). Imported by main.tsx right after
 * hostConfig; they become kernel components in C5.
 */
// The editor and highlight.js load on demand, not with the entry chunk.
const CodeEditor = lazyComponent(() => import('../components/CodeEditor').then((m) => m.CodeEditor))

configureShellComponents({ ShellLayout, SidebarNav, ModuleFooterSettings, SlotActionBar, SlotCardHost, PathPickButton, ModuleDisabled, Markdown, CodeEditor })

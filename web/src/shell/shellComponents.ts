import { configureShellComponents } from '@workbench/shell'
import { SlotActionBar, SlotCardHost } from '../components/SlotHost'
import { PathPickButton } from '../ui/PathPickButton'
import { ModuleFooterSettings, ShellLayout, SidebarNav } from './Layout'

/*
 * The flagship's shell components behind the kernel seam (contract v2, docs/plans/shell-convergence.md
 * C4): module pages import ShellLayout & co. from @workbench/shell and render into the flagship's
 * chrome (portals into the rail / module panel / topbar). Imported by main.tsx right after
 * hostConfig; they become kernel components in C5.
 */
configureShellComponents({ ShellLayout, SidebarNav, ModuleFooterSettings, SlotActionBar, SlotCardHost, PathPickButton })

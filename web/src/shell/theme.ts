import {
  applyThemeToDom,
  getSystemTheme,
  resolveTheme,
  useThemeController as useKernelThemeController,
  type ResolvedTheme,
  type ThemePreference,
} from '@workbench/shell'

export { applyThemeToDom, getSystemTheme, resolveTheme, type ResolvedTheme, type ThemePreference }

const STORAGE_KEY = 'dashbord_theme'

export function useThemeController() {
  return useKernelThemeController(STORAGE_KEY)
}

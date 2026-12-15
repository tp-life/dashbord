/**
 * Dashbord frontend plugin entrypoint for Qiaomu Cover Design.
 *
 * Registers:
 * - Full-page Cover Studio (contributes.page)
 * - Right Dock Cover Studio / Companion (contributes.right_dock)
 * - Command palette shortcuts (⌘K)
 * - Built-in Dashbord AI assistant bridge (ctx.ai.complete)
 * - Browser export toast (re-download / copy image / save summary to Dashbord Notes)
 */

import type { DashbordPluginContext } from '../../../../sdk/dashbord-plugin-sdk';
import { Notice } from '../harness-ui';
import {
  createDashbordApi,
  pickBrowserDirectory,
  triggerBrowserDownload,
  type ExportNotificationPayload,
  type PluginRuntimeSettings,
} from './dashbord-api';
import { createDashbordAssistant } from './dashbord-assistant';
import { CoverSlotManager } from './slot-manager';

const DEFAULT_SETTINGS: PluginRuntimeSettings = {
  auto_download_export: true,
  use_host_ai: true,
  language: 'auto',
};

let activeCleanup: (() => void) | null = null;

function resolveLanguage(pref: PluginRuntimeSettings['language']): 'zh' | 'en' {
  if (pref === 'zh' || pref === 'en') return pref;
  const navLang = String(typeof navigator !== 'undefined' ? navigator.language : 'zh').toLowerCase();
  return navLang.startsWith('en') ? 'en' : 'zh';
}

function showExportNotice(
  payload: ExportNotificationPayload,
  ctx: DashbordPluginContext,
  zh: boolean,
): void {
  const box = document.createElement('div');
  box.className = 'qcover-db-export-notice';

  const title = document.createElement('strong');
  title.textContent = zh ? '封面已导出' : 'Cover exported';
  box.append(title);

  const info = document.createElement('div');
  info.className = 'qcover-db-export-path';
  const sizeKB = Math.max(1, Math.round(payload.bytes.byteLength / 1024));
  info.textContent = `${payload.filename} (${sizeKB} KB)`;
  box.append(info);

  const actions = document.createElement('div');
  actions.className = 'qcover-db-export-actions';

  const dlBtn = document.createElement('button');
  dlBtn.type = 'button';
  dlBtn.className = 'qcover-db-export-btn';
  dlBtn.textContent = zh ? '下载图片' : 'Download';
  dlBtn.onclick = () => triggerBrowserDownload(payload.filename, payload.bytes, payload.mime);
  actions.append(dlBtn);

  if (typeof navigator !== 'undefined' && navigator.clipboard && typeof (globalThis as any).ClipboardItem === 'function') {
    const copyBtn = document.createElement('button');
    copyBtn.type = 'button';
    copyBtn.className = 'qcover-db-export-btn';
    copyBtn.textContent = zh ? '复制图片' : 'Copy image';
    copyBtn.onclick = async () => {
      try {
        const copy = new Uint8Array(payload.bytes.byteLength);
        copy.set(payload.bytes);
        const blob = new Blob([copy.buffer], { type: payload.mime });
        const ClipboardItemCtor = (globalThis as any).ClipboardItem;
        await navigator.clipboard.write([new ClipboardItemCtor({ [payload.mime]: blob })]);
        new Notice(zh ? '已复制封面图片到剪贴板' : 'Copied cover image to clipboard');
      } catch (err: any) {
        new Notice(zh ? `复制失败：${err?.message || '浏览器不支持该格式'}` : `Copy failed: ${err?.message || 'unsupported'}`);
      }
    };
    actions.append(copyBtn);
  }

  const noteBtn = document.createElement('button');
  noteBtn.type = 'button';
  noteBtn.className = 'qcover-db-export-btn';
  noteBtn.textContent = zh ? '新建封面笔记' : 'Save note';
  noteBtn.onclick = async () => {
    try {
      const stem = payload.filename.replace(/\.[^.]+$/, '');
      const now = new Date().toISOString().slice(0, 16).replace('T', ' ');
      await ctx.notes.create({
        title: zh ? `封面记录 · ${stem}` : `Cover · ${stem}`,
        markdown: `# ${stem}\n\n- 导出文件：\`${payload.filename}\`\n- 大小：${sizeKB} KB\n- 时间：${now}\n`,
      });
      new Notice(zh ? '已在 Dashbord 笔记中创建记录' : 'Created a note in Dashbord');
    } catch (err: any) {
      new Notice(zh ? `创建笔记失败：${err?.message || '未授予 notes:write 权限'}` : `Failed to create note: ${err?.message || ''}`);
    }
  };
  actions.append(noteBtn);

  box.append(actions);
  new Notice(box, 12000);

  void ctx
    .notify({
      severity: 'ok',
      title: zh ? '封面已导出' : 'Cover exported',
      detail: `${payload.filename} (${sizeKB} KB)`,
    })
    .catch(() => undefined);
}

export async function activate(ctx: DashbordPluginContext): Promise<() => void> {
  let settings: PluginRuntimeSettings = { ...DEFAULT_SETTINGS };
  try {
    const loaded = await ctx.getSettings<Partial<PluginRuntimeSettings>>();
    settings = {
      auto_download_export: loaded?.auto_download_export ?? DEFAULT_SETTINGS.auto_download_export,
      use_host_ai: loaded?.use_host_ai ?? DEFAULT_SETTINGS.use_host_ai,
      language:
        loaded?.language === 'zh' || loaded?.language === 'en' || loaded?.language === 'auto'
          ? loaded.language
          : 'auto',
    };
  } catch {
    settings = { ...DEFAULT_SETTINGS };
  }

  const getLang = () => resolveLanguage(settings.language);
  const isZh = () => getLang() === 'zh';

  const api = createDashbordApi({
    ctx,
    getPluginSettings: () => settings,
    onExported: (payload) => showExportNotice(payload, ctx, isZh()),
  });

  let assistantDisposer: (() => void) | null = null;
  let coverPluginRef: any = null;

  const manager = new CoverSlotManager({
    api,
    getLanguage: getLang,
    pickDirectory: pickBrowserDirectory,
    onOpenFullPage: () => ctx.navigate({ module: ctx.pluginId }),
    onPluginReady: (plugin) => {
      coverPluginRef = plugin;
      assistantDisposer?.();
      assistantDisposer = null;
      if (settings.use_host_ai) {
        const provider = createDashbordAssistant(
          ctx,
          () => Boolean(plugin?.ai?.imageReady?.()),
          isZh,
        );
        if (provider && typeof plugin?.registerAssistant === 'function') {
          assistantDisposer = plugin.registerAssistant(provider);
        }
      }
    },
  });

  manager.applyTheme(ctx.getTheme());
  const offTheme = ctx.onThemeChange((theme) => manager.applyTheme(theme));

  const offStorage = ctx.storage.onChange(() => {
    api.invalidateCache();
    void coverPluginRef?.app?.refresh?.().catch(() => undefined);
  });

  ctx.registerPage(({ container, theme }) => {
    manager.applyTheme(theme);
    return manager.attachPage(container);
  });

  ctx.registerRightDock(({ container, theme, data }) => {
    manager.applyTheme(theme);
    return manager.attachDock(container, data);
  });

  ctx.registerCommands([
    {
      id: 'open-studio',
      title: isZh() ? '打开乔木封面设计' : 'Open Qiaomu Cover Design',
      sub: isZh() ? '46 套封面模板与自由画布工作室' : '46 cover templates & canvas studio',
      run: () => ctx.navigate({ module: ctx.pluginId }),
    },
    {
      id: 'new-cover',
      title: isZh() ? '新建封面设计' : 'New cover design',
      sub: isZh() ? '选择模板与平台比例创建新封面' : 'Create a new cover from templates',
      run: () => manager.dispatchCommand('new-cover'),
    },
    {
      id: 'open-existing',
      title: isZh() ? '打开已有封面工程' : 'Open existing cover project',
      run: () => manager.dispatchCommand('open-existing'),
    },
    {
      id: 'quick-export',
      title: isZh() ? '快速导出当前封面' : 'Quick export active cover',
      run: () => manager.dispatchCommand('export-active'),
    },
    {
      id: 'open-gallery',
      title: isZh() ? '打开封面图库与生图任务' : 'Open cover image library',
      run: () => manager.dispatchCommand('image-library'),
    },
  ]);

  const cleanup = () => {
    offTheme();
    offStorage();
    assistantDisposer?.();
    assistantDisposer = null;
    coverPluginRef = null;
    void manager.dispose();
  };

  activeCleanup = cleanup;
  return cleanup;
}

export function deactivate(): void {
  activeCleanup?.();
  activeCleanup = null;
}

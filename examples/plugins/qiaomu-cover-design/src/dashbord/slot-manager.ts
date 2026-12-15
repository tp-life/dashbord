/**
 * Coordinates a single shared Qiaomu Cover Design runtime across two Dashbord UI slots:
 * - Full-page workspace (contributes.page)
 * - Right auxiliary dock (contributes.right_dock)
 *
 * Because Dashbord keeps both page (moving it between the main area and #plugin-parking)
 * and right_dock mounted simultaneously, hosting a single CoverRuntime and moving its
 * mount element cleanly between visible slots guarantees zero state loss and prevents two
 * instances from competing on storage.
 */

import { createNativeRuntime } from '../native-runtime';

export interface ActionsBus {
  changed(): void;
  subscribe(fn: (action: unknown) => void | Promise<void>): () => void;
  send(action: unknown): void;
}

export function createActionsBus(): ActionsBus {
  let pending: unknown = null;
  let handler: ((action: unknown) => void | Promise<void>) | null = null;
  return {
    changed() {},
    subscribe(fn) {
      handler = fn;
      if (pending !== null) {
        const next = pending;
        pending = null;
        queueMicrotask(() => void fn(next));
      }
      return () => {
        if (handler === fn) handler = null;
      };
    },
    send(action) {
      if (handler) void handler(action);
      else pending = action;
    },
  };
}

export interface SlotManagerOptions {
  api: any;
  getLanguage: () => string;
  pickDirectory?: () => Promise<string | null>;
  onOpenFullPage: () => void;
  onPluginReady?: (plugin: any) => void;
}

function fillContainer(container: HTMLElement): void {
  container.style.height = '100%';
  container.style.width = '100%';
  container.style.minHeight = '0';
  container.style.minWidth = '0';
  container.style.display = 'flex';
  container.style.flexDirection = 'column';
}

export class CoverSlotManager {
  readonly actions = createActionsBus();
  private runtime: ReturnType<typeof createNativeRuntime>;
  private hostEl: HTMLDivElement;
  private mountEl: HTMLDivElement;
  private pageContainer: HTMLElement | null = null;
  private dockContainer: HTMLElement | null = null;
  private dockCollapsed = true;
  private activeSlot: 'page' | 'dock' | null = null;
  private dockCard: HTMLDivElement | null = null;
  private mountedOnce = false;
  private disposed = false;
  private errorMessage = '';
  private pageObserver: ResizeObserver | null = null;
  private intersectionObserver: IntersectionObserver | null = null;
  private parkingObserver: MutationObserver | null = null;
  private hashListener: (() => void) | null = null;
  private opts: SlotManagerOptions;

  constructor(opts: SlotManagerOptions) {
    this.opts = opts;
    this.runtime = createNativeRuntime(this.actions, opts.pickDirectory, opts.onPluginReady);
    this.hostEl = document.createElement('div');
    this.hostEl.className = 'qcover-dsh-host qcover-dsh-surface';
    this.hostEl.dataset.plugin = 'qiaomu-cover-design';

    this.mountEl = document.createElement('div');
    this.mountEl.className = 'qcover-dsh-mount';
    this.hostEl.appendChild(this.mountEl);

    this.hashListener = () => {
      this.reconcile();
      requestAnimationFrame(() => this.reconcile());
    };
    window.addEventListener('hashchange', this.hashListener);
  }

  applyTheme(theme: 'light' | 'dark'): void {
    const dark = theme === 'dark';
    for (const el of document.querySelectorAll('.qcover-dsh-surface')) {
      el.classList.toggle('theme-dark', dark);
      el.classList.toggle('theme-light', !dark);
    }
    this.hostEl.classList.toggle('theme-dark', dark);
    this.hostEl.classList.toggle('theme-light', !dark);
  }

  private isPageVisible(): boolean {
    if (!this.pageContainer || !this.pageContainer.isConnected) return false;
    if (this.pageContainer.closest('#plugin-parking, [hidden]')) return false;
    return true;
  }

  private isDockVisible(): boolean {
    if (!this.dockContainer || !this.dockContainer.isConnected) return false;
    if (this.dockCollapsed) return false;
    if (this.dockContainer.closest('[hidden]')) return false;
    return true;
  }

  private watchParking(): void {
    if (this.parkingObserver) return;
    const parkingEl = document.getElementById('plugin-parking');
    if (!parkingEl) return;
    this.parkingObserver = new MutationObserver(() => {
      this.reconcile();
      requestAnimationFrame(() => this.reconcile());
    });
    this.parkingObserver.observe(parkingEl, { childList: true });
  }

  private renderDockCompanion(): void {
    if (!this.dockContainer) return;
    if (!this.dockCard) {
      const zh = this.opts.getLanguage().startsWith('zh');
      const card = document.createElement('div');
      card.className = 'qcover-dsh-surface qcover-db-dock-card';

      const header = document.createElement('div');
      header.className = 'qcover-db-dock-header';
      const title = document.createElement('h3');
      title.className = 'qcover-db-dock-title';
      title.textContent = zh ? '封面工作室已在主页面打开' : 'Cover Studio is open in the main page';
      const sub = document.createElement('p');
      sub.className = 'qcover-db-dock-sub';
      sub.textContent = zh
        ? '当前正在全页编辑封面。切换到其他模块（如笔记、日程）时，画布会自动迁移到此右侧面板继续编辑。'
        : 'Editing in full-page mode. Switch to another module (such as Notes) and the canvas will move here automatically.';
      header.append(title, sub);

      const actions = document.createElement('div');
      actions.className = 'qcover-db-dock-actions';

      const makeBtn = (label: string, primary: boolean, onClick: () => void) => {
        const btn = document.createElement('button');
        btn.type = 'button';
        btn.className = primary ? 'qcover-db-dock-btn is-primary' : 'qcover-db-dock-btn';
        btn.textContent = label;
        btn.onclick = onClick;
        return btn;
      };

      actions.append(
        makeBtn(zh ? '新建封面' : 'New cover', true, () => this.actions.send('new-cover')),
        makeBtn(zh ? '快速导出当前封面' : 'Quick export', false, () => this.actions.send('export-active')),
        makeBtn(zh ? '打开工程或笔记' : 'Open project', false, () => this.actions.send('files')),
        makeBtn(zh ? '打开素材与生图图库' : 'Open gallery', false, () => this.actions.send('image-library')),
        makeBtn(zh ? '封面设计设置' : 'Settings', false, () => this.actions.send('settings')),
      );

      card.append(header, actions);
      this.dockCard = card;
    }
    if (this.dockCard.parentElement !== this.dockContainer) {
      this.dockContainer.replaceChildren(this.dockCard);
    }
  }

  private ensureRuntimeMounted(): void {
    if (this.mountedOnce || this.disposed) return;
    this.mountedOnce = true;

    const loading = document.createElement('div');
    loading.className = 'qcover-db-loading';
    loading.textContent = this.opts.getLanguage().startsWith('zh')
      ? '正在加载乔木封面设计工作室…'
      : 'Loading Qiaomu Cover Design Studio…';
    this.mountEl.replaceChildren(loading);

    void this.runtime
      .mount(this.mountEl, this.opts.api, this.opts.getLanguage())
      .then(() => {
        loading.remove();
        window.dispatchEvent(new Event('resize'));
        requestAnimationFrame(() => window.dispatchEvent(new Event('resize')));
      })
      .catch((err: any) => {
        this.mountedOnce = false;
        this.errorMessage = err?.message || String(err);
        console.error('[qiaomu-cover-design] mount failed:', err);
        const box = document.createElement('div');
        box.className = 'qcover-db-error';
        box.setAttribute('role', 'alert');
        box.textContent = this.errorMessage;
        this.mountEl.replaceChildren(box);
      });
  }

  reconcile(): void {
    if (this.disposed) return;
    this.watchParking();
    const pageVis = this.isPageVisible();
    const dockVis = this.isDockVisible();

    let target: 'page' | 'dock' | null = null;
    if (pageVis) target = 'page';
    else if (dockVis) target = 'dock';

    if (target === 'page' && this.pageContainer) {
      const moved = this.hostEl.parentElement !== this.pageContainer;
      if (moved) {
        this.pageContainer.replaceChildren(this.hostEl);
      }
      this.activeSlot = 'page';
      this.ensureRuntimeMounted();
      if (this.dockContainer && !this.dockCollapsed) {
        this.renderDockCompanion();
      }
      if (moved) {
        requestAnimationFrame(() => window.dispatchEvent(new Event('resize')));
      }
      return;
    }

    if (target === 'dock' && this.dockContainer) {
      const moved = this.hostEl.parentElement !== this.dockContainer;
      if (moved) {
        this.dockContainer.replaceChildren(this.hostEl);
      }
      this.activeSlot = 'dock';
      this.ensureRuntimeMounted();
      if (moved) {
        requestAnimationFrame(() => window.dispatchEvent(new Event('resize')));
      }
      return;
    }

    this.activeSlot = null;
  }

  attachPage(container: HTMLElement): () => void {
    fillContainer(container);
    const slot = document.createElement('div');
    slot.className = 'qcover-db-slot';
    container.replaceChildren(slot);
    this.pageContainer = slot;

    this.pageObserver?.disconnect();
    if (typeof ResizeObserver !== 'undefined') {
      this.pageObserver = new ResizeObserver(() => this.reconcile());
      this.pageObserver.observe(slot);
    }

    this.intersectionObserver?.disconnect();
    if (typeof IntersectionObserver !== 'undefined') {
      this.intersectionObserver = new IntersectionObserver(() => this.reconcile());
      this.intersectionObserver.observe(slot);
    }

    this.watchParking();
    this.reconcile();
    queueMicrotask(() => this.reconcile());
    requestAnimationFrame(() => this.reconcile());

    return () => {
      this.pageObserver?.disconnect();
      this.pageObserver = null;
      this.intersectionObserver?.disconnect();
      this.intersectionObserver = null;
      if (this.pageContainer === slot) {
        if (this.hostEl.parentElement === slot) {
          this.hostEl.remove();
        }
        this.pageContainer = null;
        this.reconcile();
      }
    };
  }

  attachDock(container: HTMLElement, data?: { width: number; collapsed: boolean }): () => void {
    fillContainer(container);
    const slot = document.createElement('div');
    slot.className = 'qcover-db-slot';
    container.replaceChildren(slot);
    this.dockContainer = slot;
    this.dockCollapsed = Boolean(data?.collapsed);

    const onDataChange = (ev: Event) => {
      const detail = (ev as CustomEvent<{ width: number; collapsed: boolean }>).detail || data;
      this.dockCollapsed = Boolean(detail?.collapsed);
      this.reconcile();
      if (!this.dockCollapsed) {
        requestAnimationFrame(() => window.dispatchEvent(new Event('resize')));
      }
    };
    container.addEventListener('db-data-change', onDataChange);

    this.reconcile();
    queueMicrotask(() => this.reconcile());
    requestAnimationFrame(() => this.reconcile());

    return () => {
      container.removeEventListener('db-data-change', onDataChange);
      if (this.dockContainer === slot) {
        if (this.hostEl.parentElement === slot) {
          this.hostEl.remove();
        }
        this.dockContainer = null;
        this.reconcile();
      }
    };
  }

  dispatchCommand(action: unknown, navigateIfHidden = true): void {
    if (navigateIfHidden && !this.activeSlot) {
      this.opts.onOpenFullPage();
    }
    this.actions.send(action);
  }

  async dispose(): Promise<void> {
    this.disposed = true;
    if (this.hashListener) {
      window.removeEventListener('hashchange', this.hashListener);
      this.hashListener = null;
    }
    this.pageObserver?.disconnect();
    this.pageObserver = null;
    this.intersectionObserver?.disconnect();
    this.intersectionObserver = null;
    this.parkingObserver?.disconnect();
    this.parkingObserver = null;
    this.hostEl.remove();
    this.dockCard?.remove();
    this.dockCard = null;
    await this.runtime.dispose();
  }
}

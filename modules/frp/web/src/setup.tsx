import type { CleanupFn, WorkbenchModuleContext } from '@workbench/sdk'
import type { FrpFrontendCapabilities as Caps } from './contract'

/*
 * frp's frontend registration: 本机服务 exposes a port through frp.quick_expose.v1, and frp reaches
 * 项目 · 机器 through deploy.open_hosts.v1 (see runtime.openDeployHost).
 */

let frpCtx: WorkbenchModuleContext | null = null

/** frp's module context (null outside a v2 shell). */
export function getFrpContext(): WorkbenchModuleContext | null {
  return frpCtx
}

export function setupFrp(ctx: WorkbenchModuleContext): CleanupFn {
  frpCtx = ctx
  const off = ctx.capabilities.provide<Caps['frp.quick_expose.v1']['req'], Caps['frp.quick_expose.v1']['res']>(
    'frp.quick_expose.v1',
    ({ name, local_port, local_ip, host_id }) =>
      new Promise((resolve) => {
        let exposed = false
        void import('./QuickExposeModal').then(({ QuickExposeModal }) =>
          ctx.ui.openModal({
            title: '暴露到公网',
            chromeless: true,
            onClose: () => resolve({ exposed }),
            render: ({ close }) => (
              <QuickExposeModal
                open
                defaultName={name}
                localPort={local_port}
                localIP={local_ip}
                hostId={host_id}
                onClose={close}
                onExposed={() => {
                  exposed = true
                }}
              />
            ),
          }),
        )
      }),
  )
  return () => {
    off()
    frpCtx = null
  }
}

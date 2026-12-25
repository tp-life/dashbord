/*
 * frp's frontend contract: capabilities other modules (本机服务) call instead of importing frp's code.
 * Types only (`import type … from '@workbench-modules/frp/contract'`); `.v1` only gains optional fields.
 */

export interface FrpFrontendCapabilities {
  /**
   * Opens the 暴露到公网 dialog for a local port (frp tunnel through one of the user's frps); resolves
   * when it closes, with exposed=true when a tunnel was created.
   */
  'frp.quick_expose.v1': {
    req: { name?: string; local_port?: number; local_ip?: string; host_id?: string }
    res: { exposed: boolean }
  }
}

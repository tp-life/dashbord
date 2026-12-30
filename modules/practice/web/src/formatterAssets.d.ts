/** 打包器只返回静态资源地址。这里限定到本模块使用的 Ruff 二进制，避免放宽其他导入的类型检查。 */
declare module '@astral-sh/ruff-wasm-web/ruff_wasm_bg.wasm?url' {
  const url: string
  export default url
}

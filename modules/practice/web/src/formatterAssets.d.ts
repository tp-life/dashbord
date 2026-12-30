/** 打包器只返回静态资源地址。这里限定到本模块使用的格式化器二进制，避免放宽其他导入的类型检查。 */
declare module '@astral-sh/ruff-wasm-web/ruff_wasm_bg.wasm?url' {
  const url: string
  export default url
}

/** 各工具只读取工作台构建产物中的静态模块。显式限定允许的资源，避免引入依赖 Node 文件系统的入口。 */
declare module '@dprint/rustfmt/plugin.wasm?url' {
  const url: string
  export default url
}
declare module '@wasm-fmt/shfmt/shfmt.wasm?url' {
  const url: string
  export default url
}
declare module '@wasm-fmt/sql_fmt/sql_fmt_bg.wasm?url' {
  const url: string
  export default url
}
declare module '@wasm-fmt/clang-format/clang-format.wasm?url' {
  const url: string
  export default url
}

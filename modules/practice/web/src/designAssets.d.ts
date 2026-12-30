// 使用宿主已安装的 Mermaid 静态文件。构建器仅将其转换为本地资源地址，主页面不执行脚本。
declare module 'mermaid/dist/mermaid.min.js?url' {
  const url: string
  export default url
}

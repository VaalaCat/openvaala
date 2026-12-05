// 常见别名和文件扩展名对应的语言名，调用方可以直接传扩展名
const languageAliases: Record<string, string> = {
  ".bashrc": "shellscript",
  ".zshrc": "shellscript",
  containerfile: "docker",
  gnumakefile: "make",
  "c++": "cpp",
  "c#": "csharp",
  protobuf: "proto",
  python3: "python",
  node: "javascript",
  pyi: "python",
  bash: "shellscript",
  cc: "cpp",
  cjs: "javascript",
  cs: "csharp",
  cts: "typescript",
  cxx: "cpp",
  dockerfile: "docker",
  golang: "go",
  h: "c",
  hh: "cpp",
  hpp: "cpp",
  htm: "html",
  js: "javascript",
  kt: "kotlin",
  kts: "kotlin",
  makefile: "make",
  md: "markdown",
  mjs: "javascript",
  mts: "typescript",
  patch: "diff",
  properties: "ini",
  ps1: "powershell",
  py: "python",
  rb: "ruby",
  rs: "rust",
  sh: "shellscript",
  shell: "shellscript",
  svg: "xml",
  ts: "typescript",
  yml: "yaml",
  zsh: "shellscript",
}

// 围栏语言和文件名统一转成同一语言标识；不在别名表里的保留原名。
export function getFenceLanguage(hint: string): string {
  const id = hint.trim().toLowerCase()
  return Object.hasOwn(languageAliases, id) ? languageAliases[id] : id
}
export function getFileLanguage(path: string): string {
  const name = path.split(/[\\/]/).at(-1) ?? ""
  const dot = name.lastIndexOf(".")
  return getFenceLanguage(dot > 0 ? name.slice(dot + 1) : name)
}
